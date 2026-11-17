import assert from "node:assert/strict";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";

import { AgentBoxClient, type ExecResult } from "./agentbox-client.js";
import { EXPECTED_TEST_OUTPUT, TRUSTED_VERIFIER } from "./c-repair-fixture.js";
import type { GeminiCandidate } from "./gemini-candidate.js";
import { evaluateGeminiCandidates, type GeminiOutcome } from "./gemini-experiment.js";

test("pre-canceled experiments generate no candidates", async () => {
  const client = new ExperimentVerifierClient();
  const fake = generator(client);
  const controller = new AbortController();
  const reason = new DOMException("Canceled", "AbortError");
  controller.abort(reason);

  await assert.rejects(
    evaluateGeminiCandidates(client, baselinePath, directory, {
      signal: controller.signal,
      generate: fake.generate,
    }),
    (error: unknown) => error === reason,
  );
  assert.deepEqual(fake.calls, []);
  assert.deepEqual(client.events, []);
});

test("cancellation after generation prevents verification", async () => {
  const client = new ExperimentVerifierClient();
  const fake = generator(client);
  const controller = new AbortController();
  const reason = new DOMException("Canceled", "AbortError");

  await assert.rejects(
    evaluateGeminiCandidates(client, baselinePath, directory, {
      signal: controller.signal,
      generate: async (baseline, output, strategy, signal) => {
        assert.equal(signal, controller.signal);
        const candidate = await fake.generate(baseline, output, strategy);
        controller.abort(reason);
        return candidate;
      },
    }),
    (error: unknown) => error === reason,
  );
  assert.equal(fake.calls.length, 1);
  assert.deepEqual(client.events, ["generate:A"]);
  assert.equal(client.active.size, 0);
});

for (const cancelAfter of ["A", "B"]) {
  test(`cancellation after outcome ${cancelAfter} prevents selection`, async () => {
    const client = new ExperimentVerifierClient();
    const fake = generator(client);
    const controller = new AbortController();
    const reason = new DOMException("Canceled", "AbortError");
    const reported: GeminiOutcome[] = [];

    await assert.rejects(
      evaluateGeminiCandidates(client, baselinePath, directory, {
        signal: controller.signal,
        generate: fake.generate,
        onOutcome: (outcome) => {
          reported.push(outcome);
          if (outcome.name === cancelAfter) controller.abort(reason);
        },
      }),
      (error: unknown) => error === reason,
    );
    const expectedCount = cancelAfter === "A" ? 1 : 2;
    assert.equal(fake.calls.length, expectedCount);
    assert.equal(reported.length, expectedCount);
    assert.ok(reported.every((outcome) => outcome.verification.passed));
    assert.equal(client.active.size, 0);
  });
}

const baselinePath = join(tmpdir(), "agentbox-gemini-test", "baseline.json");
const directory = join(tmpdir(), "agentbox-gemini-test", "experiment");
const checkpointIds = ["a".repeat(64), "b".repeat(64)];
const sandboxIds = ["c".repeat(64), "d".repeat(64)];
const names = ["A", "B"];
const success = (): ExecResult => ({
  stdout: "", stderr: "", exit_code: 0, stdout_truncated: false, stderr_truncated: false,
});

interface VerificationPlan {
  compile: ExecResult;
  tests: ExecResult;
  failureStage?: "restore" | "install" | "compile" | "tests";
  failure?: Error;
  cleanupError?: Error;
}

class ExperimentVerifierClient extends AgentBoxClient {
  readonly events: string[] = [];
  readonly active = new Set<string>();
  readonly plans: VerificationPlan[] = [0, 1].map(() => ({
    compile: success(), tests: { ...success(), stdout: EXPECTED_TEST_OUTPUT },
  }));

  override async restore(checkpoint: string): Promise<string> {
    const index = checkpointIds.indexOf(checkpoint);
    assert.notEqual(index, -1, "must verify the generated checkpoint, not the baseline");
    this.events.push(`restore:${names[index]}`);
    const plan = this.plans[index]!;
    if (plan.failureStage === "restore") throw plan.failure;
    const id = sandboxIds[index]!;
    this.active.add(id);
    return id;
  }

  override async execute(id: string, argv: string[]): Promise<ExecResult> {
    const index = sandboxIds.indexOf(id);
    assert.notEqual(index, -1);
    assert.ok(this.active.has(id), "verification must execute in an owned fresh sandbox");
    const plan = this.plans[index]!;
    const stage = argv[0] === "sh" ? "install" : argv[0] === "cc" ? "compile" : "tests";
    this.events.push(`${stage}:${names[index]}`);
    if (stage === "install") {
      assert.equal(argv[4], TRUSTED_VERIFIER, "both candidates must get the same trusted harness");
    } else if (stage === "compile") {
      assert.ok(argv.includes("/workspace/add.c"));
      assert.ok(argv.includes("/tmp/agentbox-verifier.c"));
    } else {
      assert.deepEqual(argv, ["/tmp/agentbox-check"]);
    }
    if (plan.failureStage === stage) throw plan.failure;
    return stage === "install" ? success() : plan[stage];
  }

  override async remove(id: string): Promise<void> {
    const index = sandboxIds.indexOf(id);
    assert.notEqual(index, -1);
    this.events.push(`remove:${names[index]}`);
    const error = this.plans[index]!.cleanupError;
    if (error) throw error;
    this.active.delete(id);
  }
}

function generator(client: ExperimentVerifierClient) {
  const calls: Array<{ baseline: string; output: string; strategy: string }> = [];
  let failAt: number | undefined;
  const failure = new Error("candidate generation unavailable");
  const generate = async (baseline: string, output: string, strategy: string): Promise<GeminiCandidate> => {
    const index = calls.length;
    assert.ok(index < 2, "must not request more than two model runs");
    calls.push({ baseline, output, strategy });
    client.events.push(`generate:${names[index]}`);
    if (failAt === index) throw failure;
    return {
      checkpoint: {
        schemaVersion: 1, workspaceCheckpointId: checkpointIds[index]!,
        sourceSandboxId: (index === 0 ? "e" : "f").repeat(64),
        sessionId: `candidate-session-${index}`,
        sessionFile: join(output, "sessions", "session.jsonl"),
        leafId: `candidate-leaf-${index}`, createdAt: "2026-11-05T00:00:00.000Z",
      },
      outputDirectory: output, stdoutLog: `${output}.stdout.log`, stderrLog: `${output}.stderr.log`,
    };
  };
  return { calls, generate, failure, failOn: (index: number) => { failAt = index; } };
}

test("Gemini orchestration handles rejection, ties, and no passing candidates", async (t) => {
  for (const [label, passed, winner] of [
    ["A fails B passes", [false, true], "B"],
    ["A passes B fails", [true, false], "A"],
    ["both pass uses input order", [true, true], "A"],
    ["neither passes", [false, false], null],
  ] as const) {
    await t.test(label, async () => {
      const client = new ExperimentVerifierClient();
      const fake = generator(client);
      for (const [index, pass] of passed.entries()) {
        if (!pass) client.plans[index]!.tests = { ...success(), exit_code: 1, stdout: "FAIL\n" };
      }
      const reported: GeminiOutcome[] = [];
      const result = await evaluateGeminiCandidates(client, baselinePath, directory, {
        generate: fake.generate,
        onOutcome: (outcome) => {
          const index = names.indexOf(outcome.name);
          assert.equal(client.active.has(sandboxIds[index]!), false, "publish only after verifier cleanup");
          client.events.push(`outcome:${outcome.name}`);
          reported.push(outcome);
        },
      });

      assert.deepEqual(result.outcomes.map((outcome) => outcome.name), ["A", "B"]);
      assert.deepEqual(result.outcomes.map((outcome) => outcome.verification.passed), [...passed]);
      assert.deepEqual(reported, result.outcomes);
      assert.equal(result.selected?.name ?? null, winner);
      if (winner) assert.equal(result.selected, result.outcomes[names.indexOf(winner)]);
      assert.equal(fake.calls.length, 2, "evaluate B even if A passes");
      assert.deepEqual(fake.calls.map((call) => call.baseline), [baselinePath, baselinePath]);
      assert.deepEqual(fake.calls.map((call) => call.output), [join(directory, "candidate-A"), join(directory, "candidate-B")]);
      assert.ok(fake.calls.every((call) => call.strategy.trim().length > 0));
      assert.notEqual(fake.calls[0]!.strategy, fake.calls[1]!.strategy);
      assert.ok(client.events.indexOf("outcome:A") < client.events.indexOf("generate:B"),
        "generation, verification, and cleanup must finish before starting B");
      assert.equal(client.active.size, 0);
      for (const [index, outcome] of result.outcomes.entries()) {
        assert.equal(outcome.verification.workspaceCheckpointId, checkpointIds[index]);
        assert.equal(outcome.generation.checkpoint.workspaceCheckpointId, checkpointIds[index]);
      }
    });
  }
});

test("compiler rejection permits evaluating the next Gemini candidate", async () => {
  const client = new ExperimentVerifierClient();
  const fake = generator(client);
  client.plans[0]!.compile = { ...success(), exit_code: 1, stderr: "syntax error" };
  const result = await evaluateGeminiCandidates(client, baselinePath, directory, { generate: fake.generate });
  assert.equal(result.outcomes[0]!.verification.passed, false);
  assert.equal(result.outcomes[0]!.verification.tests, null);
  assert.equal(client.events.includes("tests:A"), false);
  assert.equal(result.selected?.name, "B");
  assert.equal(client.active.size, 0);
});

test("generation failure aborts selection and preserves completed callback outcomes", async (t) => {
  for (const index of [0, 1]) await t.test(`candidate ${names[index]}`, async () => {
    const client = new ExperimentVerifierClient();
    const fake = generator(client);
    fake.failOn(index);
    const reported: GeminiOutcome[] = [];
    await assert.rejects(evaluateGeminiCandidates(client, baselinePath, directory, {
      generate: fake.generate, onOutcome: (outcome) => reported.push(outcome),
    }), (error: unknown) => error === fake.failure);
    assert.equal(fake.calls.length, index + 1);
    assert.equal(reported.length, index);
    if (index === 1) assert.equal(reported[0]!.verification.passed, true);
    assert.equal(client.events.includes(`restore:${names[index]}`), false);
    assert.equal(client.active.size, 0);
  });
});

test("verification infrastructure failures abort rather than select an earlier passing candidate", async (t) => {
  for (const index of [0, 1]) {
    for (const stage of ["restore", "install", "compile", "tests", "cleanup"] as const) {
      await t.test(`${names[index]} ${stage}`, async () => {
        const client = new ExperimentVerifierClient();
        const fake = generator(client);
        const failure = new Error(`injected ${stage} failure`);
        const plan = client.plans[index]!;
        if (stage === "cleanup") plan.cleanupError = failure;
        else { plan.failureStage = stage; plan.failure = failure; }
        const reported: GeminiOutcome[] = [];

        await assert.rejects(evaluateGeminiCandidates(client, baselinePath, directory, {
          generate: fake.generate, onOutcome: (outcome) => reported.push(outcome),
        }), (error: unknown) => {
          if (stage === "restore") assert.equal(error, failure);
          else {
            assert.ok(error instanceof AggregateError);
            assert.deepEqual(error.errors, [failure]);
          }
          return true;
        });
        assert.equal(fake.calls.length, index + 1);
        assert.equal(reported.length, index);
        assert.equal(client.events.includes(`remove:${names[index]}`), stage !== "restore");
        if (stage !== "cleanup") assert.equal(client.active.size, 0);
      });
    }
  }
});

test("combined verification and cleanup errors are both preserved", async () => {
  const client = new ExperimentVerifierClient();
  const fake = generator(client);
  const executionError = new Error("test execution unavailable");
  const cleanupError = new Error("sandbox removal unavailable");
  client.plans[0]!.failureStage = "tests";
  client.plans[0]!.failure = executionError;
  client.plans[0]!.cleanupError = cleanupError;
  await assert.rejects(evaluateGeminiCandidates(client, baselinePath, directory, {
    generate: fake.generate,
  }), (error: unknown) => {
    assert.ok(error instanceof AggregateError);
    assert.deepEqual(error.errors, [executionError, cleanupError]);
    return true;
  });
  assert.equal(fake.calls.length, 1);
});

test("outcome callback failure stops the experiment after verifier cleanup", async () => {
  const client = new ExperimentVerifierClient();
  const fake = generator(client);
  const failure = new Error("report callback failed");
  await assert.rejects(evaluateGeminiCandidates(client, baselinePath, directory, {
    generate: fake.generate,
    onOutcome: () => { throw failure; },
  }), (error: unknown) => error === failure);
  assert.equal(client.active.size, 0);
  assert.equal(fake.calls.length, 1);
});
