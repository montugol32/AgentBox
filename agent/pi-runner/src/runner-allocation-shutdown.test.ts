import assert from "node:assert/strict";
import { access, readFile } from "node:fs/promises";
import { join } from "node:path";
import test from "node:test";
import { checkpointId, runRunnerScenario, sandboxId } from "./test-fixtures/runner-harness.js";

for (const signal of ["SIGINT", "SIGTERM"] as const) {
  test(`${signal} during creation removes the sandbox after allocation finishes`, { timeout: 60_000 }, async (t) => {
    const result = await runRunnerScenario(t, { stage: "allocation", signal });
    assert.equal(result.signal, null);
    assert.notEqual(result.code, 0);
    assert.match(result.stderr, new RegExp(`Received ${signal}`));
    assert.deepEqual(result.requests, ["POST /sandboxes", `DELETE /sandboxes/${sandboxId}`]);
    assert.equal(result.events.some((event) => event.type === "allocation-request-aborted"), false);
    assert.equal(result.stdout.includes("Active tools:"), false);
    assert.equal(result.stdout.includes("PASS:"), false);
    await assert.rejects(access(join(result.runDirectory, "checkpoint.json")), { code: "ENOENT" });
  });
}

test("shutdown during paired restore removes its new sandbox without changing source history", { timeout: 60_000 }, async (t) => {
  const result = await runRunnerScenario(t, { stage: "allocation", mode: "resume" });
  assert.equal(result.signal, null);
  assert.notEqual(result.code, 0);
  assert.match(result.stderr, /Received SIGTERM/);
  assert.deepEqual(result.requests, [`POST /checkpoints/${checkpointId}/restore`, `DELETE /sandboxes/${sandboxId}`]);
  assert.ok(result.sourceSessionFile);
  assert.deepEqual(await readFile(result.sourceSessionFile), result.baselineBytes);
  assert.equal(result.stdout.includes("Active tools:"), false);
});

test("shutdown before allocation makes no sandbox API requests", { timeout: 60_000 }, async (t) => {
  const result = await runRunnerScenario(t, { stage: "before-allocation" });
  assert.equal(result.signal, null);
  assert.notEqual(result.code, 0);
  assert.match(result.stderr, /Received SIGTERM/);
  assert.deepEqual(result.requests, []);
  assert.equal(result.events.some((event) => event.type === "model-started"), false);
});
