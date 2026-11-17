import assert from "node:assert/strict";
import { access, readFile } from "node:fs/promises";
import { join } from "node:path";
import test from "node:test";
import { runRunnerScenario, sandboxId } from "./test-fixtures/runner-harness.js";

async function assertTemporaryStateCleaned(result: Awaited<ReturnType<typeof runRunnerScenario>>) {
  const directory = result.events.find((event) => event.type === "agent-directory");
  assert.ok(directory?.path, "temporary agent directory was not observed");
  await assert.rejects(access(directory.path), { code: "ENOENT" });
}

for (const signal of ["SIGINT", "SIGTERM"] as const) {
  test(`${signal} aborts an active model request and cleans up`, { timeout: 60_000 }, async (t) => {
    const result = await runRunnerScenario(t, { stage: "model", signal });
    assert.equal(result.signal, null);
    assert.notEqual(result.code, 0);
    assert.match(result.stderr, new RegExp(`Received ${signal}`));
    assert.deepEqual(result.requests, ["POST /sandboxes", `DELETE /sandboxes/${sandboxId}`]);
    assert.equal(result.events.filter((event) => event.type === "model-aborted").length, 1);
    assert.equal(result.stdout.includes("PASS:"), false);
    await assert.rejects(access(join(result.runDirectory, "checkpoint.json")), { code: "ENOENT" });
    await assertTemporaryStateCleaned(result);
  });
}

test("shutdown during tool execution cancels the request and removes the sandbox", { timeout: 60_000 }, async (t) => {
  const result = await runRunnerScenario(t, { stage: "execution" });
  assert.equal(result.signal, null);
  assert.notEqual(result.code, 0);
  assert.match(result.stderr, /Received SIGTERM/);
  assert.deepEqual(result.requests, ["POST /sandboxes", `POST /sandboxes/${sandboxId}/exec`, `DELETE /sandboxes/${sandboxId}`]);
  assert.ok(result.events.some((event) => event.type === "execution-request-aborted"));
  assert.equal(result.stdout.includes("PASS:"), false);
  await assertTemporaryStateCleaned(result);
});

test("shutdown during capture prevents checkpoint reference publication", { timeout: 60_000 }, async (t) => {
  const result = await runRunnerScenario(t, { stage: "checkpoint" });
  assert.equal(result.signal, null);
  assert.notEqual(result.code, 0);
  assert.match(result.stderr, /Received SIGTERM/);
  assert.equal(result.requests.at(-1), `DELETE /sandboxes/${sandboxId}`);
  assert.equal(result.stdout.includes("PASS:"), false);
  await assert.rejects(access(join(result.runDirectory, "checkpoint.json")), { code: "ENOENT" });
  await assertTemporaryStateCleaned(result);
});

test("cancellation after publication still exits unsuccessfully despite an existing reference", { timeout: 60_000 }, async (t) => {
  const result = await runRunnerScenario(t, { stage: "publication" });
  assert.equal(result.signal, null);
  assert.notEqual(result.code, 0);
  assert.match(result.stderr, /Received SIGTERM/);
  const reference = JSON.parse(await readFile(join(result.runDirectory, "checkpoint.json"), "utf8"));
  assert.equal(reference.sourceSandboxId, sandboxId);
  assert.equal(result.stdout.includes("PASS:"), false);
  assert.equal(result.requests.at(-1), `DELETE /sandboxes/${sandboxId}`);
  await assertTemporaryStateCleaned(result);
});

test("shutdown while cleanup is pending cannot produce a successful child exit", { timeout: 60_000 }, async (t) => {
  const result = await runRunnerScenario(t, { stage: "cleanup" });
  assert.equal(result.signal, null);
  assert.notEqual(result.code, 0);
  assert.match(result.stderr, /Received SIGTERM/);
  assert.equal(result.requests.filter((request) => request.startsWith("DELETE ")).length, 1);
  await access(join(result.runDirectory, "checkpoint.json"));
  await assertTemporaryStateCleaned(result);
});

test("already absent sandboxes are accepted during canceled runner cleanup", { timeout: 60_000 }, async (t) => {
  const result = await runRunnerScenario(t, { stage: "model", deleteStatus: 404 });
  assert.equal(result.signal, null);
  assert.notEqual(result.code, 0);
  assert.match(result.stderr, /Received SIGTERM/);
  assert.ok(result.stdout.includes("Sandbox cleanup completed"));
  await assertTemporaryStateCleaned(result);
});

test("cleanup failure is reported and never presented as successful removal", { timeout: 60_000 }, async (t) => {
  const result = await runRunnerScenario(t, { stage: "model", deleteStatus: 500 });
  assert.equal(result.signal, null);
  assert.notEqual(result.code, 0);
  assert.match(result.stderr, /HTTP 500/);
  assert.equal(result.stdout.includes("Sandbox cleanup completed"), false);
  assert.equal(result.stdout.includes("PASS:"), false);
  await assertTemporaryStateCleaned(result);
});

test("repair mode cancellation leaves the supplied sandbox owned by its caller", { timeout: 60_000 }, async (t) => {
  const result = await runRunnerScenario(t, { stage: "model", mode: "repair" });
  assert.equal(result.signal, null);
  assert.notEqual(result.code, 0);
  assert.match(result.stderr, /Received SIGTERM/);
  assert.deepEqual(result.requests, []);
  assert.equal(result.events.filter((event) => event.type === "model-aborted").length, 1);
  await assertTemporaryStateCleaned(result);
});

test("repeated signals preserve the first cancellation and finish one cleanup", { timeout: 60_000 }, async (t) => {
  const result = await runRunnerScenario(t, { stage: "model", repeatDuringCleanup: true });
  assert.equal(result.signal, null);
  assert.notEqual(result.code, 0);
  assert.match(result.stderr, /Received SIGTERM/);
  assert.equal(result.events.filter((event) => event.type === "model-aborted").length, 1);
  assert.equal(result.requests.filter((request) => request.startsWith("DELETE ")).length, 1);
  assert.deepEqual(result.events.filter((event) => event.type === "signal-received").map((event) => event.signal), ["SIGTERM", "SIGINT"]);
  await assertTemporaryStateCleaned(result);
});

test("uncanceled runner completes a fake model tool turn, publishes a reference, and cleans up", { timeout: 60_000 }, async (t) => {
  const result = await runRunnerScenario(t, {});
  assert.equal(result.signal, null);
  assert.equal(result.code, 0, result.stderr);
  assert.ok(result.stdout.includes("PASS: Gemini executed through AgentBox"));
  assert.ok(result.stdout.includes("Sandbox cleanup completed"));
  assert.deepEqual(result.requests, ["POST /sandboxes", `POST /sandboxes/${sandboxId}/exec`,
    `POST /sandboxes/${sandboxId}/checkpoints`, `DELETE /sandboxes/${sandboxId}`]);
  const reference = JSON.parse(await readFile(join(result.runDirectory, "checkpoint.json"), "utf8"));
  assert.equal(reference.sourceSandboxId, sandboxId);
  await access(reference.sessionFile);
  await assertTemporaryStateCleaned(result);
});
