import assert from "node:assert/strict";
import { mkdtemp, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test, { type TestContext } from "node:test";
import { SessionManager } from "@earendil-works/pi-coding-agent";

import { RekilnClient } from "./rekiln-client.js";
import { createExecTool, execToolNameForSession } from "./rekiln-tool.js";
import { configuredRunDirectory } from "./runner-config.js";
import { runRunnerScenario } from "./test-fixtures/runner-harness.js";

async function managerFor(t: TestContext) {
  const directory = await mkdtemp(join(tmpdir(), "rekiln-rename-test-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  return SessionManager.create(directory, join(directory, "sessions"));
}

test("run-directory configuration preserves legacy fallback and modern precedence", () => {
  assert.equal(configuredRunDirectory({}), undefined);
  assert.equal(configuredRunDirectory({ AGENTBOX_RUN_DIRECTORY: "/old" }), "/old");
  assert.equal(configuredRunDirectory({ AGENTBOX_RUN_DIRECTORY: "/old", REKILN_RUN_DIRECTORY: "/new" }), "/new");
  assert.equal(configuredRunDirectory({ AGENTBOX_RUN_DIRECTORY: "/old", REKILN_RUN_DIRECTORY: "" }), "");
});

test("new conversations expose only the Rekiln execution tool", async (t) => {
  const manager = await managerFor(t);
  manager.appendMessage({ role: "user", content: "Run a command.", timestamp: Date.now() });
  assert.equal(execToolNameForSession(), "rekiln_exec");
  assert.equal(execToolNameForSession(manager), "rekiln_exec");
  assert.equal(createExecTool(new RekilnClient(), "a".repeat(64), () => {}).name, "rekiln_exec");
});

test("legacy tool results preserve their tool contract only on the restored branch", async (t) => {
  const manager = await managerFor(t);
  const baseline = manager.appendMessage({ role: "user", content: "Before execution.", timestamp: Date.now() });
  manager.appendMessage({
    role: "toolResult", toolCallId: "old-call", toolName: "agentbox_exec",
    content: [{ type: "text", text: "saved result" }], isError: false, timestamp: Date.now(),
  });
  const name = execToolNameForSession(manager);
  assert.equal(name, "agentbox_exec");
  assert.equal(createExecTool(new RekilnClient(), "a".repeat(64), () => {}, 3, name).name, "agentbox_exec");
  manager.branch(baseline);
  assert.equal(execToolNameForSession(manager), "rekiln_exec");
});

test("legacy assistant tool calls are recognized even before their result", async (t) => {
  const manager = await managerFor(t);
  manager.appendMessage({
    role: "assistant", api: "google-generative-ai", provider: "google", model: "test-model",
    content: [{ type: "toolCall", id: "old-call", name: "agentbox_exec", arguments: { argv: ["true"] } }],
    usage: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0, totalTokens: 0,
      cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0, total: 0 } },
    stopReason: "toolUse", timestamp: Date.now(),
  });
  assert.equal(execToolNameForSession(manager), "agentbox_exec");
});

test("real runner resumes a legacy tool conversation without rewriting its source", { timeout: 30_000 }, async (t) => {
  const result = await runRunnerScenario(t, { mode: "resume", legacyTool: true });
  assert.equal(result.code, 0, result.stderr);
  assert.match(result.stdout, /Active tools:.*agentbox_exec/);
  assert.match(result.stdout, /PASS: restored agent executed through Rekiln/);
  assert.equal(result.requests.filter((request) => request.endsWith("/exec")).length, 1);
  assert.ok(result.sourceSessionFile);
  assert.deepEqual(await readFile(result.sourceSessionFile), result.baselineBytes);
});
