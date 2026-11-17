import assert from "node:assert/strict";
import { access, readFile } from "node:fs/promises";
import { join } from "node:path";
import test from "node:test";
import { runExperimentScenario } from "./test-fixtures/experiment-harness.js";

function assertCanceled(result: Awaited<ReturnType<typeof runExperimentScenario>>) {
  assert.equal(result.signal, null);
  assert.notEqual(result.code, 0);
  assert.equal(result.report.status, "canceled");
  assert.equal(result.report.selectedCandidate, null);
  assert.equal(result.report.selectedCheckpoint, null);
  assert.notEqual(result.report.cleanupCompleted, true);
  assert.match(result.report.cancellationReason, /Received SIGINT|Received SIGTERM/);
  assert.equal(result.stdout.includes("PASS: selected"), false);
}

for (const stage of ["baseline-restore", "baseline-compile"] as const) {
  test(`experiment cancellation during ${stage} cleans up without generating candidates`, { timeout: 60_000 }, async (t) => {
    const result = await runExperimentScenario(t, { stage });
    assertCanceled(result);
    assert.equal(result.childPids.length, 0);
    assert.deepEqual(result.report.outcomes, []);
    assert.equal(result.active.size, 0);
    assert.ok(result.requests.some((request) => request.method === "DELETE"));
    if (stage === "baseline-compile") assert.ok(result.events.some((event) => event.type === "request-aborted"));
    await assert.rejects(access(join(result.directory, "selected-checkpoint.json")), { code: "ENOENT" });
  });
}

for (const [stage, signal] of [
  ["child-allocation", "SIGTERM"], ["child-model", "SIGINT"],
  ["child-execution", "SIGTERM"], ["child-capture", "SIGTERM"],
  ["child-publication", "SIGTERM"],
] as const) {
  test(`parent cancellation reaches the active runner during ${stage}`, { timeout: 90_000 }, async (t) => {
    const result = await runExperimentScenario(t, { stage, signal, holdChildCleanup: stage === "child-model" });
    assertCanceled(result);
    assert.equal(result.childPids.length, 1, "candidate B must never start");
    assert.deepEqual(result.report.outcomes, []);
    assert.equal(result.active.size, 0);
    const runnerPid = result.childPids[0];
    assert.ok(result.events.some((event) => event.type === "signal-received" && event.pid === runnerPid && event.signal === "SIGTERM"),
      "parent must forward SIGTERM to the runner");
    assert.ok(result.requests.some((request) => request.method === "DELETE" && request.role === "candidate-A"));
    if (stage === "child-model") assert.ok(result.events.some((event) => event.type === "model-aborted" && event.pid === runnerPid));
    if (stage === "child-execution") assert.ok(result.events.some((event) => event.type === "request-aborted" && event.pid === runnerPid));
    const candidateReference = join(result.directory, "candidate-A", "checkpoint.json");
    if (stage === "child-publication") await access(candidateReference);
    else await assert.rejects(access(candidateReference), { code: "ENOENT" });
    await assert.rejects(access(join(result.directory, "selected-checkpoint.json")), { code: "ENOENT" });
  });
}

for (const stage of ["candidate-compile", "candidate-cleanup"] as const) {
  test(`cancellation during ${stage} cannot publish a passing outcome`, { timeout: 90_000 }, async (t) => {
    const result = await runExperimentScenario(t, { stage });
    assertCanceled(result);
    assert.equal(result.childPids.length, 1);
    assert.deepEqual(result.report.outcomes, []);
    assert.equal(result.active.size, 0);
    assert.ok(result.requests.some((request) => request.method === "DELETE" && request.role === "verification-A"));
  });
}

test("canceling candidate B retains A's evidence but never selects A", { timeout: 90_000 }, async (t) => {
  const result = await runExperimentScenario(t, { stage: "second-child-model" });
  assertCanceled(result);
  assert.equal(result.childPids.length, 2);
  assert.equal(result.report.outcomes.length, 1);
  assert.equal(result.report.outcomes[0].name, "A");
  assert.equal(result.report.outcomes[0].verification.passed, true);
  assert.equal(result.active.size, 0);
});

test("cancellation after verified report publication replaces it with canceled status", { timeout: 90_000 }, async (t) => {
  const result = await runExperimentScenario(t, { stage: "report-publication" });
  assertCanceled(result);
  assert.equal((result.publishedBeforeCancel as { status: string }).status, "verified");
  assert.equal(result.report.outcomes.length, 2);
  assert.equal(result.active.size, 0);
  await access(join(result.directory, "selected-checkpoint.json"));
  await assert.rejects(access(join(result.directory, ".report.json.tmp")), { code: "ENOENT" });
});

test("canceled child cleanup failures remain failures without claiming all sandboxes removed", { timeout: 90_000 }, async (t) => {
  const result = await runExperimentScenario(t, { stage: "child-model", childCleanupFails: true });
  assertCanceled(result);
  assert.equal(result.active.size, 1, "fake removal failed; do not claim successful cleanup");
  assert.equal(result.childPids.length, 1);
  const log = await readFile(join(result.directory, "candidate-A.stderr.log"), "utf8");
  assert.match(log, /HTTP 500/);
});

test("ordinary verification failures produce failed rather than canceled reports", { timeout: 60_000 }, async (t) => {
  const result = await runExperimentScenario(t, { baselineFails: true });
  assert.notEqual(result.code, 0);
  assert.equal(result.report.status, "failed");
  assert.equal(result.report.selectedCandidate, null);
  assert.equal(result.report.cancellationReason, undefined);
  assert.equal(result.childPids.length, 0);
  assert.equal(result.active.size, 0);
});

test("uncanceled experiment completes two fake model candidates and publishes a verified selection", { timeout: 90_000 }, async (t) => {
  const result = await runExperimentScenario(t);
  assert.equal(result.code, 0, result.stderr);
  assert.equal(result.signal, null);
  assert.equal(result.report.status, "verified");
  assert.equal(result.report.selectedCandidate, "A");
  assert.equal(result.report.cleanupCompleted, true);
  assert.equal(result.report.outcomes.length, 2);
  assert.equal(result.childPids.length, 2);
  assert.equal(result.created.length, 5);
  assert.equal(result.active.size, 0);
  const reference = JSON.parse(await readFile(join(result.directory, "selected-checkpoint.json"), "utf8"));
  assert.deepEqual(reference, result.report.selectedCheckpoint);
});
