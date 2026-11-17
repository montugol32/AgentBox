import assert from "node:assert/strict";
import { mkdtemp, rm, unlink } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test, { type TestContext } from "node:test";

import {
  SessionManager,
  type AgentSession,
} from "@earendil-works/pi-coding-agent";

import { captureAgentCheckpoint } from "./agent-checkpoint.js";
import { AgentBoxClient, AgentBoxHttpError } from "./agentbox-client.js";

const sandboxId = "a".repeat(64);
const checkpointId = "b".repeat(64);

class CheckpointClient extends AgentBoxClient {
  readonly calls: string[] = [];
  onCheckpoint: () => Promise<string> = async () => checkpointId;

  override async checkpoint(id: string): Promise<string> {
    this.calls.push(id);
    return this.onCheckpoint();
  }
}

async function persistentManager(t: TestContext): Promise<SessionManager> {
  const directory = await mkdtemp(join(tmpdir(), "agentbox-capture-test-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const manager = SessionManager.create(directory, join(directory, "sessions"));
  manager.appendMessage({
    role: "user",
    content: "Workspace is at the checkpoint boundary.",
    timestamp: Date.now(),
  });
  return manager;
}

function sessionView(manager: SessionManager) {
  const state = { isIdle: true, sessionManager: manager };
  // The helper reads only these two AgentSession properties. Use real Pi
  // session storage without constructing a model-backed agent in unit tests.
  return { state, session: state as AgentSession };
}

test("capture pairs the workspace ID with a persistent conversation position", async (t) => {
  const manager = await persistentManager(t);
  const { session } = sessionView(manager);
  const client = new CheckpointClient();
  const sessionId = manager.getSessionId();
  const sessionFile = manager.getSessionFile();
  const leafId = manager.getLeafId();
  const started = Date.now();

  const result = await captureAgentCheckpoint(client, sandboxId, session);
  const recorded = Date.parse(result.createdAt);

  assert.deepEqual(client.calls, [sandboxId]);
  assert.deepEqual(result, {
    schemaVersion: 1,
    workspaceCheckpointId: checkpointId,
    sourceSandboxId: sandboxId,
    sessionId,
    sessionFile,
    leafId,
    createdAt: result.createdAt,
  });
  assert.ok(recorded >= started && recorded <= Date.now());
  assert.ok(sessionFile);
  const reopened = SessionManager.open(sessionFile);
  assert.equal(reopened.getSessionId(), sessionId);
  assert.equal(reopened.getLeafId(), leafId);
  assert.equal(manager.getLeafId(), leafId, "capture must not append conversation entries");
});

test("active sessions are rejected before creating a workspace checkpoint", async (t) => {
  const manager = await persistentManager(t);
  const { state, session } = sessionView(manager);
  state.isIdle = false;
  const client = new CheckpointClient();

  await assert.rejects(
    captureAgentCheckpoint(client, sandboxId, session),
    /Cannot checkpoint an active agent session/,
  );
  assert.deepEqual(client.calls, []);
});

test("capture requires a nonempty persistent session", async (t) => {
  for (const kind of ["in-memory", "empty persistent"] as const) {
    await t.test(kind, async (t) => {
      let manager: SessionManager;
      if (kind === "in-memory") {
        manager = SessionManager.inMemory();
        manager.appendMessage({ role: "user", content: "hello", timestamp: Date.now() });
      } else {
        manager = await persistentManager(t);
        manager.newSession();
      }
      const { session } = sessionView(manager);
      const client = new CheckpointClient();

      await assert.rejects(
        captureAgentCheckpoint(client, sandboxId, session),
        /Checkpoint requires a persistent, nonempty session/,
      );
      assert.deepEqual(client.calls, []);
    });
  }
});

test("missing transcript file prevents workspace checkpoint creation", async (t) => {
  const manager = await persistentManager(t);
  const file = manager.getSessionFile();
  assert.ok(file);
  await unlink(file);
  const { session } = sessionView(manager);
  const client = new CheckpointClient();

  await assert.rejects(captureAgentCheckpoint(client, sandboxId, session), { code: "ENOENT" });
  assert.deepEqual(client.calls, []);
});

test("checkpoint request failures propagate unchanged", async (t) => {
  for (const failure of [
    new AgentBoxHttpError(503, "Docker unavailable"),
    new DOMException("Request aborted", "AbortError"),
  ]) {
    await t.test(failure.name, async (t) => {
      const manager = await persistentManager(t);
      const { session } = sessionView(manager);
      const client = new CheckpointClient();
      client.onCheckpoint = async () => { throw failure; };

      await assert.rejects(
        captureAgentCheckpoint(client, sandboxId, session),
        (error: unknown) => error === failure,
      );
      assert.deepEqual(client.calls, [sandboxId]);
    });
  }
});

test("conversation changes during workspace capture reject the paired reference", async (t) => {
  for (const change of ["active", "new message", "session ID", "session file"] as const) {
    await t.test(change, async (t) => {
      const manager = await persistentManager(t);
      const { state, session } = sessionView(manager);
      const client = new CheckpointClient();
      client.onCheckpoint = async () => {
        switch (change) {
          case "active":
            state.isIdle = false;
            break;
          case "new message":
            manager.appendMessage({
              role: "user", content: "A later observation.", timestamp: Date.now(),
            });
            break;
          case "session ID":
            t.mock.method(manager, "getSessionId", () => "different-session");
            break;
          case "session file":
            t.mock.method(manager, "getSessionFile", () => "/different/session.jsonl");
            break;
        }
        return checkpointId;
      };

      await assert.rejects(
        captureAgentCheckpoint(client, sandboxId, session),
        /Agent session changed during checkpoint capture/,
      );
      assert.deepEqual(client.calls, [sandboxId]);
    });
  }
});
