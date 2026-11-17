import assert from "node:assert/strict";
import { mkdtemp, readFile, readdir, rm, unlink } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test, { type TestContext } from "node:test";

import { SessionManager } from "@earendil-works/pi-coding-agent";

import type { AgentCheckpoint } from "./agent-checkpoint.js";
import { restoreAgentCheckpoint } from "./agent-restore.js";
import { AgentBoxClient } from "./agentbox-client.js";

class RestoreClient extends AgentBoxClient {
  readonly calls: string[] = [];
  restoreError?: Error;

  override async restore(checkpointId: string): Promise<string> {
    this.calls.push(checkpointId);
    if (this.restoreError) {
      throw this.restoreError;
    }
    return "c".repeat(64);
  }
}

async function fixture(t: TestContext) {
  const directory = await mkdtemp(join(tmpdir(), "agentbox-restore-test-"));
  t.after(() => rm(directory, { recursive: true, force: true }));

  const manager = SessionManager.create(directory, join(directory, "sessions"));
  const leafId = manager.appendMessage({
    role: "user",
    content: "Workspace contains version-1.",
    timestamp: Date.now(),
  });

  const sessionFile = manager.getSessionFile();
  assert.ok(sessionFile);

  const checkpoint: AgentCheckpoint = {
    schemaVersion: 1,
    workspaceCheckpointId: "b".repeat(64),
    sourceSandboxId: "a".repeat(64),
    sessionId: manager.getSessionId(),
    sessionFile,
    leafId,
    createdAt: new Date().toISOString(),
  };

  const laterLeaf = manager.appendMessage({
    role: "user",
    content: "Later observation: workspace contains version-2.",
    timestamp: Date.now(),
  });

  return { directory, checkpoint, laterLeaf };
}

test("restore branches the saved conversation position", async (t) => {
  const { directory, checkpoint, laterLeaf } = await fixture(t);
  const originalBytes = await readFile(checkpoint.sessionFile);
  const client = new RestoreClient();

  const restored = await restoreAgentCheckpoint(client, checkpoint, directory);

  assert.deepEqual(client.calls, [checkpoint.workspaceCheckpointId]);
  assert.equal(restored.sandboxId, "c".repeat(64));
  assert.notEqual(restored.sandboxId, checkpoint.sourceSandboxId);

  const branch = restored.sessionManager;
  assert.notEqual(branch.getSessionId(), checkpoint.sessionId);
  assert.notEqual(branch.getSessionFile(), checkpoint.sessionFile);
  assert.equal(branch.getLeafId(), checkpoint.leafId);
  assert.ok(branch.getEntry(checkpoint.leafId));
  assert.equal(branch.getEntry(laterLeaf), undefined);
  assert.equal(branch.getCwd(), directory);

  // Verify the returned branch exists on disk.
  const branchFile = branch.getSessionFile();
  assert.ok(branchFile);
  const reopenedBranch = SessionManager.open(branchFile);
  assert.equal(reopenedBranch.getLeafId(), checkpoint.leafId);
  assert.equal(reopenedBranch.getEntry(laterLeaf), undefined);

  // Restoration must not rewrite the original conversation.
  assert.deepEqual(await readFile(checkpoint.sessionFile), originalBytes);
  const original = SessionManager.open(checkpoint.sessionFile);
  assert.equal(original.getLeafId(), laterLeaf);
});

test("missing conversation position prevents sandbox allocation", async (t) => {
  const { directory, checkpoint } = await fixture(t);
  const originalBytes = await readFile(checkpoint.sessionFile);
  const client = new RestoreClient();

  await assert.rejects(
    restoreAgentCheckpoint(
      client,
      { ...checkpoint, leafId: "missing-entry" },
      directory,
    ),
    /Checkpoint conversation position is missing/,
  );

  assert.deepEqual(client.calls, []);
  assert.deepEqual(await readFile(checkpoint.sessionFile), originalBytes);
});

test("missing transcript prevents sandbox allocation", async (t) => {
  const { directory, checkpoint } = await fixture(t);
  await unlink(checkpoint.sessionFile);
  const client = new RestoreClient();

  await assert.rejects(
    restoreAgentCheckpoint(client, checkpoint, directory),
    { code: "ENOENT" },
  );

  assert.deepEqual(client.calls, []);
});

test("mismatched session ID prevents sandbox allocation", async (t) => {
  const { directory, checkpoint } = await fixture(t);
  const originalBytes = await readFile(checkpoint.sessionFile);
  const client = new RestoreClient();

  await assert.rejects(
    restoreAgentCheckpoint(
      client,
      { ...checkpoint, sessionId: "different-session" },
      directory,
    ),
    /Checkpoint session ID does not match the transcript/,
  );

  assert.deepEqual(client.calls, []);
  assert.deepEqual(await readFile(checkpoint.sessionFile), originalBytes);
});

test("workspace restore failure preserves the conversation branch", async (t) => {
  const { directory, checkpoint, laterLeaf } = await fixture(t);
  const sessionsDirectory = join(directory, "sessions");
  const before = new Set(await readdir(sessionsDirectory));
  const originalBytes = await readFile(checkpoint.sessionFile);

  const client = new RestoreClient();
  const failure = new Error("Workspace restoration failed");
  client.restoreError = failure;

  await assert.rejects(
    restoreAgentCheckpoint(client, checkpoint, directory),
    (error: unknown) => error === failure,
  );

  assert.deepEqual(client.calls, [checkpoint.workspaceCheckpointId]);

  const newFiles = (await readdir(sessionsDirectory))
    .filter((name) => !before.has(name));
  assert.equal(newFiles.length, 1, "Expected one retained conversation branch");

  const branch = SessionManager.open(join(sessionsDirectory, newFiles[0]!));
  assert.notEqual(branch.getSessionId(), checkpoint.sessionId);
  assert.equal(branch.getLeafId(), checkpoint.leafId);
  assert.ok(branch.getEntry(checkpoint.leafId));
  assert.equal(branch.getEntry(laterLeaf), undefined);

  assert.deepEqual(await readFile(checkpoint.sessionFile), originalBytes);
});
