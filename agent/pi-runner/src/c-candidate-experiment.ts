import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";

import type { AgentCheckpoint } from "./agent-checkpoint.js";
import { restoreAgentCheckpoint } from "./agent-restore.js";
import { AgentBoxClient } from "./agentbox-client.js";
import { verifyCCandidate, type CVerification } from "./c-candidate-verifier.js";

export interface CSourceCandidate {
  name: string;
  source: string;
}

export interface EvaluatedCCandidate {
  name: string;
  source: string;
  checkpoint: AgentCheckpoint;
  verification: CVerification;
}

export interface CRepairExperiment {
  baselineCheckpointId: string;
  selectionPolicy: "first-passing-in-input-order";
  candidates: EvaluatedCCandidate[];
  selectedCandidate: string | null;
  selectedCheckpoint: AgentCheckpoint | null;
  cleanupCompleted: true;
}

export async function runCRepairExperiment(
  client: AgentBoxClient,
  baseline: AgentCheckpoint,
  candidates: readonly CSourceCandidate[],
): Promise<CRepairExperiment> {
  if (candidates.length === 0 || candidates.some((candidate) => !candidate.name.trim()) ||
      new Set(candidates.map((candidate) => candidate.name)).size !== candidates.length) {
    throw new Error("Candidates must have unique, nonempty names");
  }

  const originalTranscript = await readFile(baseline.sessionFile);
  const sandboxIds: string[] = [];
  const evaluated: EvaluatedCCandidate[] = [];
  const failures: unknown[] = [];

  try {
    for (const candidate of candidates) {
      const branch = await restoreAgentCheckpoint(client, baseline);
      sandboxIds.push(branch.sandboxId);
      console.log(`C candidate ${candidate.name} sandbox:`, branch.sandboxId);

      const write = await client.execute(branch.sandboxId, [
        "sh", "-c", `printf '%s' "$1" > /workspace/add.c`,
        "write-candidate", candidate.source,
      ]);
      assert.equal(write.exit_code, 0, write.stderr);

      const read = await client.execute(branch.sandboxId, ["cat", "/workspace/add.c"]);
      assert.equal(read.exit_code, 0, read.stderr);
      assert.equal(read.stdout_truncated, false, "Candidate source capture was truncated");
      assert.equal(read.stdout, candidate.source, "Candidate source differs from requested edit");

      const leafId = branch.sessionManager.appendMessage({
        role: "user",
        content: `Orchestrator installed scripted C candidate ${candidate.name} in /workspace/add.c and read back the exact source:\n${read.stdout}`,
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

      const verification = await verifyCCandidate(client, workspaceCheckpointId);
      evaluated.push({ name: candidate.name, source: read.stdout, checkpoint, verification });
      console.log(`C candidate ${candidate.name}:`, verification.passed ? "PASS" : "REJECTED");
    }
    assert.deepEqual(await readFile(baseline.sessionFile), originalTranscript);
  } catch (error) {
    failures.push(error);
  } finally {
    const results = await Promise.allSettled(sandboxIds.map(async (id) => {
      await client.remove(id);
      console.log("Removed C candidate sandbox:", id);
    }));
    for (const result of results) {
      if (result.status === "rejected") failures.push(result.reason);
    }
  }

  if (failures.length > 0) throw new AggregateError(failures, "C repair experiment failed");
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
