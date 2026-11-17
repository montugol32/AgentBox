import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import type { AgentCheckpoint } from "./agent-checkpoint.js";
import { restoreAgentCheckpoint } from "./agent-restore.js";
import { AgentBoxClient } from "./agentbox-client.js";
import { verifyWorkspaceCandidate, type CandidateVerification } from "./candidate-verifier.js";

export interface ScriptedCandidate {
  name: string;
  content: string;
}

export interface EvaluatedCandidate {
  name: string;
  checkpoint: AgentCheckpoint;
  verification: CandidateVerification;
}

export interface CandidateExperiment {
  baselineCheckpointId: string;
  selectionPolicy: "first-passing-in-input-order";
  candidates: EvaluatedCandidate[];
  selectedCandidate: string | null;
  selectedCheckpoint: AgentCheckpoint | null;
  cleanupCompleted: true;
}

// Scripted candidates exercise orchestration without making model requests.
// Every candidate is evaluated against the same fixed version-3 verifier.
export async function runCandidateExperiment(
  client: AgentBoxClient,
  baseline: AgentCheckpoint,
  candidates: readonly ScriptedCandidate[],
): Promise<CandidateExperiment> {
  if (candidates.length === 0 ||
      candidates.some((candidate) => !candidate.name.trim()) ||
      new Set(candidates.map((candidate) => candidate.name)).size !== candidates.length) {
    throw new Error("Candidates must have unique, nonempty names");
  }

  const originalTranscript = await readFile(baseline.sessionFile);
  const sandboxIds: string[] = [];
  const evaluated: EvaluatedCandidate[] = [];
  const failures: unknown[] = [];

  try {
    for (const candidate of candidates) {
      const branch = await restoreAgentCheckpoint(client, baseline);
      sandboxIds.push(branch.sandboxId);
      console.log(`Candidate ${candidate.name} sandbox:`, branch.sandboxId);

      const write = await client.execute(branch.sandboxId, [
        "sh", "-c", `printf '%s\\n' "$1" > /workspace/demo.txt`,
        "candidate-write", candidate.content,
      ]);
      assert.equal(write.exit_code, 0, write.stderr);

      // Record the scripted action in this branch's own conversation.
      const leafId = branch.sessionManager.appendMessage({
        role: "user",
        content: `Orchestrator wrote scripted candidate ${candidate.name}: ${JSON.stringify(candidate.content)} plus newline to /workspace/demo.txt; command exit code was 0.`,
        timestamp: Date.now(),
      });
      const sessionFile = branch.sessionManager.getSessionFile();
      assert.ok(sessionFile);
      const workspaceCheckpointId = await client.checkpoint(branch.sandboxId);
      const checkpoint: AgentCheckpoint = {
        schemaVersion: 1,
        workspaceCheckpointId,
        sourceSandboxId: branch.sandboxId,
        sessionId: branch.sessionManager.getSessionId(),
        sessionFile,
        leafId,
        createdAt: new Date().toISOString(),
      };

      // A newly restored verification sandbox checks saved bytes, not the
      // candidate's writable container or its explanation.
      const verification = await verifyWorkspaceCandidate(client, workspaceCheckpointId);
      evaluated.push({ name: candidate.name, checkpoint, verification });
      console.log(`Candidate ${candidate.name}:`, verification.passed ? "PASS" : "REJECTED");
    }
    assert.deepEqual(await readFile(baseline.sessionFile), originalTranscript);
  } catch (error) {
    failures.push(error);
  } finally {
    const results = await Promise.allSettled(sandboxIds.map(async (id) => {
      await client.remove(id);
      console.log("Removed candidate sandbox:", id);
    }));
    for (const result of results) {
      if (result.status === "rejected") failures.push(result.reason);
    }
  }

  // Infrastructure and cleanup failures must never produce a selection.
  if (failures.length > 0) {
    throw new AggregateError(failures, "Candidate experiment failed");
  }
  const selected = evaluated.find((candidate) => candidate.verification.passed);
  return {
    baselineCheckpointId: baseline.workspaceCheckpointId,
    selectionPolicy: "first-passing-in-input-order",
    candidates: evaluated,
    selectedCandidate: selected?.name ?? null,
    selectedCheckpoint: selected?.checkpoint ?? null,
    cleanupCompleted: true,
  };
}
