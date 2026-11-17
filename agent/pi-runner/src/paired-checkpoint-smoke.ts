import assert from "node:assert/strict";
import { mkdir, mkdtemp, readFile, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

import {
  SessionManager,
  type AgentSession,
} from "@earendil-works/pi-coding-agent";

import { captureAgentCheckpoint } from "./agent-checkpoint.js";
import { restoreAgentCheckpoint } from "./agent-restore.js";
import { AgentBoxClient } from "./agentbox-client.js";

const client = new AgentBoxClient();
const sandboxIds: string[] = [];
const failures: unknown[] = [];

async function writeVersion(id: string, version: string): Promise<void> {
  const result = await client.execute(id, [
    "sh",
    "-c",
    `printf '%s\\n' "$1" > /workspace/demo.txt`,
    "write-version",
    version,
  ]);
  assert.equal(result.exit_code, 0, result.stderr);
}

async function expectVersion(id: string, version: string): Promise<void> {
  const result = await client.execute(id, ["cat", "/workspace/demo.txt"]);
  assert.equal(result.exit_code, 0, result.stderr);
  assert.equal(result.stdout, `${version}\n`);
}

const artifactsDirectory = fileURLToPath(
  new URL("../../../artifacts/", import.meta.url),
);
await mkdir(artifactsDirectory, { recursive: true });
const runDirectory = await mkdtemp(join(artifactsDirectory, "paired-smoke-"));
const manager = SessionManager.create(runDirectory, join(runDirectory, "sessions"));

// Test adapter: capture reads only these properties. No model-backed agent
// session is constructed and no prompts run during workspace capture.
const syntheticSession = {
  isIdle: true,
  sessionManager: manager,
} as AgentSession;

console.log("Artifacts:", runDirectory);

try {
  const originalId = await client.create();
  sandboxIds.push(originalId);
  console.log("Created:", originalId);

  await writeVersion(originalId, "version-1");
  manager.appendMessage({
    role: "user",
    content: "Observed workspace version-1.",
    timestamp: Date.now(),
  });

  const paired = await captureAgentCheckpoint(client, originalId, syntheticSession);
  await writeFile(
    join(runDirectory, "checkpoint.json"),
    JSON.stringify(paired, null, 2) + "\n",
    { flag: "wx", mode: 0o600 },
  );
  console.log("Checkpoint:", paired.workspaceCheckpointId);

  await writeVersion(originalId, "version-2");
  const laterLeaf = manager.appendMessage({
    role: "user",
    content: "Later observation: workspace version-2.",
    timestamp: Date.now(),
  });
  const originalTranscript = await readFile(paired.sessionFile);

  const restored = await restoreAgentCheckpoint(client, paired, runDirectory);
  const restoredId = restored.sandboxId;
  sandboxIds.push(restoredId);
  console.log("Restored:", restoredId);

  assert.notEqual(restoredId, originalId);
  await expectVersion(restoredId, "version-1");
  console.log("PASS: restored sandbox contains version-1");

  await writeVersion(restoredId, "restored-only");
  await expectVersion(restoredId, "restored-only");
  await expectVersion(originalId, "version-2");
  console.log("PASS: restored workspace is writable and isolated");

  const branch = restored.sessionManager;
  assert.notEqual(branch.getSessionId(), paired.sessionId);
  assert.equal(branch.getLeafId(), paired.leafId);
  assert.ok(branch.getEntry(paired.leafId));
  assert.equal(branch.getEntry(laterLeaf), undefined);

  const branchFile = branch.getSessionFile();
  assert.ok(branchFile);
  const reopenedBranch = SessionManager.open(branchFile);
  assert.equal(reopenedBranch.getLeafId(), paired.leafId);
  assert.equal(reopenedBranch.getEntry(laterLeaf), undefined);

  assert.deepEqual(await readFile(paired.sessionFile), originalTranscript);
  const originalAgain = SessionManager.open(paired.sessionFile);
  assert.equal(originalAgain.getLeafId(), laterLeaf);
  console.log("PASS: restored conversation excludes later observations");
  console.log("PASS: original conversation remains unchanged");
} catch (error) {
  failures.push(error);
} finally {
  // Attempt every removal and preserve workflow and cleanup failures.
  const results = await Promise.allSettled(
    sandboxIds.map(async (id) => {
      await client.remove(id);
      console.log("Removed:", id);
    }),
  );
  for (const result of results) {
    if (result.status === "rejected") {
      failures.push(result.reason);
    }
  }
}

if (failures.length > 0) {
  throw new AggregateError(failures, "Paired checkpoint smoke failed");
}

console.log("PASS: paired workspace and conversation restore; cleanup completed");
