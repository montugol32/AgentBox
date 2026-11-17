import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { mkdir, mkdtemp, rename, writeFile } from "node:fs/promises";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

import { AgentBoxClient } from "./agentbox-client.js";
import { verifyCCandidate, type CVerification } from "./c-candidate-verifier.js";
import { TRUSTED_VERIFIER } from "./c-repair-fixture.js";
import { loadAgentCheckpoint } from "./checkpoint-reference.js";
import { evaluateGeminiCandidates, type GeminiOutcome } from "./gemini-experiment.js";
import { createRunnerShutdown } from "./runner-shutdown.js";

const args = process.argv.slice(2);
if (args.length !== 1 || !args[0]?.trim()) {
  throw new Error("Usage: gemini-candidate-demo.ts <baseline-checkpoint.json>");
}
if (!process.env.GEMINI_API_KEY) {
  throw new Error("Set GEMINI_API_KEY before running");
}

const baselineReferencePath = resolve(args[0]);
const baseline = await loadAgentCheckpoint(baselineReferencePath);
const client = new AgentBoxClient();

const artifacts = fileURLToPath(new URL("../../../artifacts/", import.meta.url));
await mkdir(artifacts, { recursive: true });
const directory = await mkdtemp(join(artifacts, "gemini-experiment-"));
console.log("Experiment artifacts:", directory);

const outcomes: GeminiOutcome[] = [];
let baselineVerification: CVerification | undefined;

async function saveReport(details: Record<string, unknown>): Promise<void> {
  const temporary = join(directory, ".report.json.tmp");
  await writeFile(temporary, JSON.stringify({
    schemaVersion: 1,
    completedAt: new Date().toISOString(),
    candidateSource: "gemini",
    baselineReferencePath,
    baselineCheckpointId: baseline.workspaceCheckpointId,
    baselineVerification,
    verifierSha256: createHash("sha256").update(TRUSTED_VERIFIER).digest("hex"),
    selectionPolicy: "first-passing-in-input-order",
    outcomes,
    ...details,
  }, null, 2) + "\n", { mode: 0o600 });
  await rename(temporary, join(directory, "report.json"));
}

const shutdown = createRunnerShutdown();

try {
  baselineVerification = await verifyCCandidate(client, baseline.workspaceCheckpointId, shutdown.signal);
  assert.equal(baselineVerification.compile.exit_code, 0);
  assert.equal(baselineVerification.tests?.exit_code, 1);
  assert.equal(baselineVerification.passed, false);

  const { selected } = await evaluateGeminiCandidates(
    client,
    baselineReferencePath,
    directory,
    {
      signal: shutdown.signal,
      onOutcome: (outcome) => {
        outcomes.push(outcome);
      },
    },
  );
  shutdown.signal.throwIfAborted();
  if (!selected) throw new Error("No Gemini candidate passed independent verification");

  const selectedReference = join(directory, "selected-checkpoint.json");
  await writeFile(selectedReference, JSON.stringify(selected.generation.checkpoint, null, 2) + "\n",
    { flag: "wx", mode: 0o600 });
  shutdown.signal.throwIfAborted();
  await saveReport({
    status: "verified",
    selectedCandidate: selected.name,
    selectedCheckpoint: selected.generation.checkpoint,
    selectedReference,
    cleanupCompleted: true,
  });
  shutdown.signal.throwIfAborted();

  console.log("PASS: selected independently verified Gemini candidate", selected.name);
  console.log("Report:", join(directory, "report.json"));
  console.log("Selected checkpoint:", selectedReference);
} catch (error) {
  await saveReport({
    status: shutdown.signal.aborted ? "canceled" : "failed",
    selectedCandidate: null,
    selectedCheckpoint: null,
    cancellationReason: shutdown.signal.aborted ? String(shutdown.signal.reason) : undefined,
    error: error instanceof Error ? error.message : String(error),
  });
  throw error;
} finally {
  shutdown.dispose();
}
