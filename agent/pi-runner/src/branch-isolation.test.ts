import assert from "node:assert/strict";
import { mkdtemp, readFile, readdir, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test, { type TestContext } from "node:test";
import { SessionManager } from "@earendil-works/pi-coding-agent";

import type { AgentCheckpoint } from "./agent-checkpoint.js";
import { AgentBoxClient, type ExecResult } from "./agentbox-client.js";
import { checkBranchIsolation } from "./branch-isolation.js";

class BranchClient extends AgentBoxClient {
  readonly restored: string[] = [];
  readonly removed: string[] = [];
  readonly workspaces = new Map<string, { content: string }>();
  readonly shared = { content: "version-1\n" };
  initialContent = "version-1\n";
  shareWorkspaces = false;
  failSecondRestore = false;
  executeError?: Error;
  removeError?: Error;
  truncated = false;
  commandExitCode = 0;

  override async restore(checkpointId: string): Promise<string> {
    this.restored.push(checkpointId);
    if (this.failSecondRestore && this.restored.length === 2) {
      throw new Error("second restore failed");
    }
    const id = (this.restored.length === 1 ? "c" : "d").repeat(64);
    this.workspaces.set(id, this.shareWorkspaces
      ? this.shared : { content: this.initialContent });
    return id;
  }

  override async execute(id: string, argv: string[]): Promise<ExecResult> {
    if (this.executeError) throw this.executeError;
    const workspace = this.workspaces.get(id);
    assert.ok(workspace, "executed in an unknown sandbox");
    let stdout = "";
    if (argv[0] === "cat") {
      assert.deepEqual(argv, ["cat", "/workspace/demo.txt"]);
      stdout = workspace.content;
    } else {
      assert.equal(argv[0], "sh");
      assert.equal(argv.length, 5);
      workspace.content = `${argv[4]}\n`;
    }
    return {
      stdout, stderr: "", exit_code: this.commandExitCode,
      stdout_truncated: this.truncated, stderr_truncated: false,
    };
  }

  override async remove(id: string): Promise<void> {
    this.removed.push(id);
    if (this.removeError && id === "c".repeat(64)) throw this.removeError;
    this.workspaces.delete(id);
  }
}

async function fixture(t: TestContext) {
  const directory = await mkdtemp(join(tmpdir(), "agentbox-branch-test-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const sessionsDirectory = join(directory, "sessions");
  const manager = SessionManager.create(directory, sessionsDirectory);
  const leafId = manager.appendMessage({
    role: "user", content: "Workspace contains version-1.", timestamp: Date.now(),
  });
  const sessionFile = manager.getSessionFile();
  assert.ok(sessionFile);
  const checkpoint: AgentCheckpoint = {
    schemaVersion: 1, workspaceCheckpointId: "b".repeat(64),
    sourceSandboxId: "a".repeat(64), sessionId: manager.getSessionId(),
    sessionFile, leafId, createdAt: new Date().toISOString(),
  };
  const laterLeaf = manager.appendMessage({
    role: "user", content: "Post-checkpoint source observation.", timestamp: Date.now(),
  });
  return { checkpoint, laterLeaf, sessionsDirectory };
}

test("two branches isolate workspace writes and conversation history", async (t) => {
  const { checkpoint, laterLeaf, sessionsDirectory } = await fixture(t);
  const originalBytes = await readFile(checkpoint.sessionFile);
  const before = new Set(await readdir(sessionsDirectory));
  const client = new BranchClient();

  await checkBranchIsolation(client, checkpoint);

  assert.deepEqual(client.restored, [checkpoint.workspaceCheckpointId, checkpoint.workspaceCheckpointId]);
  assert.deepEqual([...client.removed].sort(), ["c".repeat(64), "d".repeat(64)]);
  assert.equal(client.workspaces.size, 0);
  assert.deepEqual(await readFile(checkpoint.sessionFile), originalBytes);
  const branches = (await readdir(sessionsDirectory))
    .filter((file) => !before.has(file))
    .map((file) => SessionManager.open(join(sessionsDirectory, file)));
  assert.equal(branches.length, 2);
  assert.notEqual(branches[0]!.getSessionId(), branches[1]!.getSessionId());
  for (const branch of branches) {
    assert.ok(branch.getEntry(checkpoint.leafId));
    assert.equal(branch.getEntry(laterLeaf), undefined);
  }
});

test("branch check rejects incorrect or shared workspace state and cleans up", async (t) => {
  for (const scenario of ["wrong baseline", "shared writes", "nonzero exit", "truncated output"]) {
    await t.test(scenario, async (t) => {
      const { checkpoint } = await fixture(t);
      const client = new BranchClient();
      if (scenario === "wrong baseline") client.initialContent = "wrong\n";
      if (scenario === "shared writes") client.shareWorkspaces = true;
      if (scenario === "nonzero exit") client.commandExitCode = 7;
      if (scenario === "truncated output") client.truncated = true;

      await assert.rejects(checkBranchIsolation(client, checkpoint), AggregateError);
      assert.deepEqual([...client.removed].sort(), ["c".repeat(64), "d".repeat(64)]);
      assert.equal(client.workspaces.size, 0);
    });
  }
});

test("second restore failure still removes the first branch", async (t) => {
  const { checkpoint } = await fixture(t);
  const client = new BranchClient();
  client.failSecondRestore = true;

  await assert.rejects(checkBranchIsolation(client, checkpoint), (error: unknown) => {
    assert.ok(error instanceof AggregateError);
    assert.match(error.errors[0].message, /second restore failed/);
    return true;
  });
  assert.deepEqual(client.removed, ["c".repeat(64)]);
  assert.equal(client.workspaces.size, 0);
});

test("workflow and cleanup errors are preserved and all removals attempted", async (t) => {
  const { checkpoint } = await fixture(t);
  const client = new BranchClient();
  const executionFailure = new Error("execution unavailable");
  const cleanupFailure = new Error("cleanup unavailable");
  client.executeError = executionFailure;
  client.removeError = cleanupFailure;

  await assert.rejects(checkBranchIsolation(client, checkpoint), (error: unknown) => {
    assert.ok(error instanceof AggregateError);
    assert.deepEqual(error.errors, [executionFailure, cleanupFailure]);
    return true;
  });
  assert.deepEqual([...client.removed].sort(), ["c".repeat(64), "d".repeat(64)]);
  assert.equal(client.workspaces.has("d".repeat(64)), false);
});

test("cleanup failure prevents a successful branch check", async (t) => {
  const { checkpoint } = await fixture(t);
  const client = new BranchClient();
  const failure = new Error("cleanup unavailable");
  client.removeError = failure;

  await assert.rejects(checkBranchIsolation(client, checkpoint), (error: unknown) => {
    assert.ok(error instanceof AggregateError);
    assert.deepEqual(error.errors, [failure]);
    return true;
  });
  assert.equal(client.removed.length, 2);
});
