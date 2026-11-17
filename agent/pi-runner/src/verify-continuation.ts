import assert from "node:assert/strict";
import { mkdir, mkdtemp, writeFile } from "node:fs/promises";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

import { AgentBoxClient } from "./agentbox-client.js";
import { verifyWorkspaceCandidate } from "./candidate-verifier.js";
import { loadAgentCheckpoint } from "./checkpoint-reference.js";

const args = process.argv.slice(2);
if (args.length !== 1 || !args[0]?.trim()) {
  throw new Error("Usage: verify-continuation.ts <checkpoint.json>");
}

const referencePath = resolve(args[0]);
const checkpoint = await loadAgentCheckpoint(referencePath);
const client = new AgentBoxClient();

const verification = await verifyWorkspaceCandidate(
  client,
  checkpoint.workspaceCheckpointId,
);
assert.ok(
  verification.passed,
  `Independent verification failed: ${JSON.stringify(verification.observed)}`,
);
const observed = verification.observed;

const artifactsDirectory = fileURLToPath(
  new URL("../../../artifacts/", import.meta.url),
);
await mkdir(artifactsDirectory, { recursive: true });

const reportDirectory = await mkdtemp(
  join(artifactsDirectory, "continuation-verify-"),
);
const reportPath = join(reportDirectory, "report.json");

await writeFile(
  reportPath,
  JSON.stringify({
    schemaVersion: 1,
    verified: true,
    verifiedAt: new Date().toISOString(),
    referencePath,
    workspaceCheckpointId: checkpoint.workspaceCheckpointId,
    checkedFile: "/workspace/demo.txt",
    expectedStdout: "version-3\n",
    observed,
    cleanupCompleted: true,
  }, null, 2) + "\n",
  { flag: "wx", mode: 0o600 },
);

console.log("PASS: independent verification found version-3");
console.log("Verification report:", reportPath);
