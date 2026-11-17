import assert from "node:assert/strict";
import { mkdir, mkdtemp } from "node:fs/promises";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

import { SessionManager } from "@earendil-works/pi-coding-agent";

const artifactsDirectory = fileURLToPath(
  new URL("../../../artifacts/", import.meta.url),
);
await mkdir(artifactsDirectory, { recursive: true });

const sessionDirectory = await mkdtemp(
  join(artifactsDirectory, "session-smoke-"),
);

// Synthetic messages exercise session storage without making a model request.
const manager = SessionManager.create(process.cwd(), sessionDirectory);

const checkpointLeaf = manager.appendMessage({
  role: "user",
  content: "Checkpoint boundary: workspace contains version-1.",
  timestamp: Date.now(),
});

const originalSessionId = manager.getSessionId();
const originalFile = manager.getSessionFile();
assert.ok(originalFile, "Session has no persistent file");

const laterLeaf = manager.appendMessage({
  role: "user",
  content: "Later observation: workspace now contains version-2.",
  timestamp: Date.now(),
});

// Reopen from disk to prove persistence beyond one manager instance.
const reopened = SessionManager.open(originalFile);
assert.equal(reopened.getSessionId(), originalSessionId);
assert.equal(reopened.getLeafId(), laterLeaf);

// This operation changes 'reopened' to the newly branched session.
const branchFile = reopened.createBranchedSession(checkpointLeaf);
assert.ok(branchFile, "Branch was not persisted");
assert.notEqual(branchFile, originalFile);

const branch = SessionManager.open(branchFile);
assert.notEqual(branch.getSessionId(), originalSessionId);
assert.equal(branch.getLeafId(), checkpointLeaf);
assert.ok(branch.getEntry(checkpointLeaf));
assert.equal(branch.getEntry(laterLeaf), undefined);

// The original conversation must retain its later history.
const originalAgain = SessionManager.open(originalFile);
assert.equal(originalAgain.getLeafId(), laterLeaf);
assert.ok(originalAgain.getEntry(laterLeaf));

console.log("PASS: conversation survives reopening");
console.log("PASS: branch excludes post-checkpoint observations");
console.log("PASS: original conversation remains unchanged");
console.log("Session artifacts:", sessionDirectory);
