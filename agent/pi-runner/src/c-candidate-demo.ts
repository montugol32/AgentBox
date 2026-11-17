import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { mkdir, mkdtemp, rename, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { SessionManager } from "@earendil-works/pi-coding-agent";

import type { AgentCheckpoint } from "./agent-checkpoint.js";
import { AgentBoxClient } from "./agentbox-client.js";
import { runCRepairExperiment } from "./c-candidate-experiment.js";
import { verifyCCandidate } from "./c-candidate-verifier.js";
import {
  BROKEN_SOURCE, WRONG_CANDIDATE, CORRECT_CANDIDATE, TRUSTED_VERIFIER,
} from "./c-repair-fixture.js";

if (process.argv.length !== 2) throw new Error("Usage: c-candidate-demo.ts");

const artifacts = fileURLToPath(new URL("../../../artifacts/", import.meta.url));
await mkdir(artifacts, { recursive: true });
const directory = await mkdtemp(join(artifacts, "c-repair-experiment-"));
console.log("C repair artifacts:", directory);
const manager = SessionManager.create(directory, join(directory, "sessions"));
const client = new AgentBoxClient();
const baselineSandbox = await client.create();
console.log("Broken baseline sandbox:", baselineSandbox);
let baseline: AgentCheckpoint | undefined;
const failures: unknown[] = [];

try {
  const write = await client.execute(baselineSandbox, [
    "sh", "-c", `printf '%s' "$1" > /workspace/add.c`, "write-baseline", BROKEN_SOURCE,
  ]);
  assert.equal(write.exit_code, 0, write.stderr);
  const leafId = manager.appendMessage({
    role: "user",
    content: "Repair /workspace/add.c so add(a, b) returns a + b whenever the sum fits in int. The initial implementation subtracts.",
    timestamp: Date.now(),
  });
  const sessionFile = manager.getSessionFile();
  assert.ok(sessionFile);
  baseline = {
    schemaVersion: 1,
    workspaceCheckpointId: await client.checkpoint(baselineSandbox),
    sourceSandboxId: baselineSandbox,
    sessionId: manager.getSessionId(), sessionFile, leafId,
    createdAt: new Date().toISOString(),
  };
} catch (error) {
  failures.push(error);
} finally {
  try {
    await client.remove(baselineSandbox);
    console.log("Broken baseline sandbox removed");
  } catch (error) {
    failures.push(error);
  }
}
if (failures.length > 0) throw new AggregateError(failures, "C baseline preparation failed");
assert.ok(baseline);

await writeFile(join(directory, "baseline-checkpoint.json"), JSON.stringify(baseline, null, 2) + "\n",
  { flag: "wx", mode: 0o600 });
await writeFile(join(directory, "before.c"), BROKEN_SOURCE, { flag: "wx", mode: 0o600 });
await writeFile(join(directory, "trusted-verifier.c"), TRUSTED_VERIFIER, { flag: "wx", mode: 0o600 });

const baselineVerification = await verifyCCandidate(client, baseline.workspaceCheckpointId);
assert.equal(baselineVerification.compile.exit_code, 0, "Broken baseline must compile");
assert.equal(baselineVerification.tests?.exit_code, 1, "Broken baseline must fail the trusted tests");
assert.equal(baselineVerification.passed, false);
console.log("PASS: reproduced the broken C baseline");

const result = await runCRepairExperiment(client, baseline, [
  { name: "A", source: WRONG_CANDIDATE },
  { name: "B", source: CORRECT_CANDIDATE },
]);
assert.deepEqual(result.candidates.map((candidate) => candidate.verification.passed), [false, true]);
assert.equal(result.selectedCandidate, "B");
assert.ok(result.selectedCheckpoint);

// The demo's source fixtures are newline-terminated. A full-file replacement
// hunk produces an ordinary unified patch without adding a diff dependency.
function sourcePatch(before: string, after: string): string {
  assert.ok(before.endsWith("\n") && after.endsWith("\n"));
  const oldLines = before.slice(0, -1).split("\n");
  const newLines = after.slice(0, -1).split("\n");
  return [
    "--- a/add.c", "+++ b/add.c",
    `@@ -1,${oldLines.length} +1,${newLines.length} @@`,
    ...oldLines.map((line) => `-${line}`), ...newLines.map((line) => `+${line}`), "",
  ].join("\n");
}

for (const [index, candidate] of result.candidates.entries()) {
  const prefix = join(directory, `candidate-${index + 1}`);
  await writeFile(`${prefix}.c`, candidate.source, { flag: "wx", mode: 0o600 });
  await writeFile(`${prefix}.patch`, sourcePatch(BROKEN_SOURCE, candidate.source), { flag: "wx", mode: 0o600 });
  await writeFile(`${prefix}.json`, JSON.stringify(candidate.checkpoint, null, 2) + "\n",
    { flag: "wx", mode: 0o600 });
}
const selected = result.candidates.find((candidate) => candidate.name === result.selectedCandidate);
assert.ok(selected);
const selectedReference = join(directory, "selected-checkpoint.json");
await writeFile(selectedReference, JSON.stringify(result.selectedCheckpoint, null, 2) + "\n",
  { flag: "wx", mode: 0o600 });
await writeFile(join(directory, "selected.patch"), sourcePatch(BROKEN_SOURCE, selected.source),
  { flag: "wx", mode: 0o600 });

const reportPath = join(directory, "report.json");
const temporaryPath = join(directory, ".report.json.tmp");
await writeFile(temporaryPath, JSON.stringify({
  schemaVersion: 1, completedAt: new Date().toISOString(), candidateSource: "scripted",
  task: "Repair add(a, b) for inputs whose sum fits in int",
  checkedFile: "/workspace/add.c",
  verifierSha256: createHash("sha256").update(TRUSTED_VERIFIER).digest("hex"),
  baselineVerification, selectedReference, ...result,
}, null, 2) + "\n", { flag: "wx", mode: 0o600 });
await rename(temporaryPath, reportPath);

console.log("PASS: rejected C candidate A; selected candidate B after 10 trusted tests");
console.log("Report:", reportPath);
console.log("Selected checkpoint:", selectedReference);
console.log("Selected patch:", join(directory, "selected.patch"));
