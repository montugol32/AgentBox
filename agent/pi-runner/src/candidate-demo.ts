import assert from "node:assert/strict";
import { mkdir, mkdtemp, rename, writeFile } from "node:fs/promises";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { AgentBoxClient } from "./agentbox-client.js";
import { runCandidateExperiment } from "./candidate-experiment.js";
import { loadAgentCheckpoint } from "./checkpoint-reference.js";

const args = process.argv.slice(2);
if (args.length !== 1 || !args[0]?.trim()) {
  throw new Error("Usage: candidate-demo.ts <checkpoint.json>");
}
const baselineReferencePath = resolve(args[0]);
const baseline = await loadAgentCheckpoint(baselineReferencePath);
const result = await runCandidateExperiment(new AgentBoxClient(), baseline, [
  { name: "A", content: "version-2" },
  { name: "B", content: "version-3" },
]);

assert.deepEqual(result.candidates.map((candidate) => candidate.verification.passed), [false, true]);
assert.equal(result.selectedCandidate, "B");
assert.ok(result.selectedCheckpoint);

const artifacts = fileURLToPath(new URL("../../../artifacts/", import.meta.url));
await mkdir(artifacts, { recursive: true });
const directory = await mkdtemp(join(artifacts, "candidate-experiment-"));
for (const [index, candidate] of result.candidates.entries()) {
  await writeFile(join(directory, `candidate-${index + 1}.json`),
    JSON.stringify(candidate.checkpoint, null, 2) + "\n", { flag: "wx", mode: 0o600 });
}
const selectedReference = join(directory, "selected-checkpoint.json");
await writeFile(selectedReference, JSON.stringify(result.selectedCheckpoint, null, 2) + "\n",
  { flag: "wx", mode: 0o600 });

const reportPath = join(directory, "report.json");
const temporaryPath = join(directory, ".report.json.tmp");
await writeFile(temporaryPath, JSON.stringify({
  schemaVersion: 1,
  completedAt: new Date().toISOString(),
  candidateSource: "scripted",
  baselineReferencePath,
  checkedFile: "/workspace/demo.txt",
  expectedStdout: "version-3\n",
  selectedReference,
  ...result,
}, null, 2) + "\n", { flag: "wx", mode: 0o600 });
await rename(temporaryPath, reportPath);

console.log("PASS: rejected candidate A; selected independently verified candidate B");
console.log("Report:", reportPath);
console.log("Selected checkpoint:", selectedReference);
