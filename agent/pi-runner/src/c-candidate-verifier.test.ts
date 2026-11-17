import assert from "node:assert/strict";
import test from "node:test";
import { AgentBoxClient, type ExecResult } from "./agentbox-client.js";
import { verifyCCandidate } from "./c-candidate-verifier.js";
import { EXPECTED_TEST_OUTPUT, TRUSTED_VERIFIER } from "./c-repair-fixture.js";

const checkpointId = "a".repeat(64);
const sandboxId = "b".repeat(64);
const success = (): ExecResult => ({
  stdout: "", stderr: "", exit_code: 0, stdout_truncated: false, stderr_truncated: false,
});

class CVerifierClient extends AgentBoxClient {
  readonly calls: string[] = [];
  install = success();
  compile = success();
  tests = { ...success(), stdout: EXPECTED_TEST_OUTPUT };
  failureStage?: string;
  failure = new Error("injected execution failure");
  cleanupError?: Error;

  override async restore(id: string): Promise<string> {
    assert.equal(id, checkpointId);
    this.calls.push("restore");
    if (this.failureStage === "restore") throw this.failure;
    return sandboxId;
  }
  override async execute(id: string, argv: string[]): Promise<ExecResult> {
    assert.equal(id, sandboxId);
    const stage = argv[0] === "sh" ? "install" : argv[0] === "cc" ? "compile" : "tests";
    this.calls.push(stage);
    if (stage === "install") {
      assert.deepEqual(argv, ["sh", "-c", `printf '%s' "$1" > /tmp/agentbox-verifier.c`, "install-verifier", TRUSTED_VERIFIER]);
    } else if (stage === "compile") {
      assert.deepEqual(argv, ["cc", "-std=c11", "-Wall", "-Wextra", "-Werror",
        "/workspace/add.c", "/tmp/agentbox-verifier.c", "-o", "/tmp/agentbox-check"]);
    } else {
      assert.deepEqual(argv, ["/tmp/agentbox-check"]);
    }
    if (this.failureStage === stage) throw this.failure;
    return this[stage];
  }
  override async remove(id: string): Promise<void> {
    assert.equal(id, sandboxId);
    this.calls.push("remove");
    if (this.cleanupError) throw this.cleanupError;
  }
}

test("C verifier installs the trusted harness and accepts ten passing cases", async () => {
  const client = new CVerifierClient();
  const result = await verifyCCandidate(client, checkpointId);
  assert.equal(result.passed, true);
  assert.equal(result.workspaceCheckpointId, checkpointId);
  assert.deepEqual(result.compile, client.compile);
  assert.deepEqual(result.tests, client.tests);
  assert.deepEqual(client.calls, ["restore", "install", "compile", "tests", "remove"]);
});

test("cancellation during restore removes the newly allocated verifier sandbox", async () => {
  const client = new CVerifierClient();
  const controller = new AbortController();
  const reason = new DOMException("Canceled during restore", "AbortError");
  const restore = client.restore.bind(client);

  client.restore = async (id: string) => {
    const sandbox = await restore(id);
    controller.abort(reason);
    return sandbox;
  };
  await assert.rejects(
    verifyCCandidate(client, checkpointId, controller.signal),
    (error: unknown) => {
      assert.ok(error instanceof AggregateError);
      assert.ok(error.errors.includes(reason));
      return true;
    },
  );
  assert.deepEqual(client.calls, ["restore", "remove"]);
});

test("pre-canceled C verification performs no API calls", async () => {
  const client = new CVerifierClient();
  const controller = new AbortController();
  const reason = new DOMException("Canceled before verification", "AbortError");
  controller.abort(reason);
  await assert.rejects(verifyCCandidate(client, checkpointId, controller.signal),
    (error: unknown) => error === reason);
  assert.deepEqual(client.calls, []);
});

test("C verification forwards cancellation and rejects results returned after abort", async (t) => {
  for (const stage of ["install", "compile", "tests"]) {
    for (const throws of [false, true]) {
      await t.test(`${stage} ${throws ? "aborts request" : "returns after cancellation"}`, async () => {
        const client = new CVerifierClient();
        const controller = new AbortController();
        const reason = new DOMException(`Canceled during ${stage}`, "AbortError");
        const execute = client.execute.bind(client);
        client.execute = async (id: string, argv: string[], signal?: AbortSignal) => {
          assert.equal(signal, controller.signal);
          const result = await execute(id, argv);
          const current = argv[0] === "sh" ? "install" : argv[0] === "cc" ? "compile" : "tests";
          if (current === stage) {
            controller.abort(reason);
            if (throws) throw reason;
          }
          return result;
        };
        await assert.rejects(verifyCCandidate(client, checkpointId, controller.signal), (error: unknown) => {
          assert.ok(error instanceof AggregateError);
          assert.deepEqual(error.errors, [reason]);
          return true;
        });
        const expected = ["restore", "install", "compile", "tests"];
        assert.deepEqual(client.calls, [...expected.slice(0, expected.indexOf(stage) + 1), "remove"]);
      });
    }
  }
});

test("cancellation during verifier cleanup waits and preserves removal errors", async (t) => {
  for (const cleanupFails of [false, true]) await t.test(cleanupFails ? "cleanup fails" : "cleanup succeeds", async () => {
    const client = new CVerifierClient();
    const controller = new AbortController();
    const reason = new DOMException("Canceled during cleanup", "AbortError");
    const cleanupError = new Error("Could not remove verifier sandbox");
    let started!: () => void;
    let release!: () => void;
    const cleanupStarted = new Promise<void>((resolve) => { started = resolve; });
    const cleanupRelease = new Promise<void>((resolve) => { release = resolve; });
    client.remove = async (id: string, ...extra: unknown[]) => {
      assert.equal(id, sandboxId);
      assert.deepEqual(extra, [], "cleanup must not inherit an aborted signal");
      client.calls.push("remove");
      started();
      await cleanupRelease;
      if (cleanupFails) throw cleanupError;
    };
    let settled = false;
    const checking = verifyCCandidate(client, checkpointId, controller.signal);
    void checking.then(() => { settled = true; }, () => { settled = true; });
    await cleanupStarted;
    controller.abort(reason);
    await Promise.resolve();
    assert.equal(settled, false);
    release();
    await assert.rejects(checking, (error: unknown) => {
      assert.ok(error instanceof AggregateError);
      assert.deepEqual(error.errors, cleanupFails ? [reason, cleanupError] : [reason]);
      return true;
    });
    assert.equal(client.calls.filter((call) => call === "remove").length, 1);
  });
});

test("C compiler rejection skips running the test binary", async (t) => {
  const cases: Array<[string, Partial<ExecResult>]> = [
    ["compile error", { exit_code: 1, stderr: "syntax error" }],
    ["stderr present", { stderr: "compiler diagnostic" }],
    ["stdout truncated", { stdout_truncated: true }],
    ["stderr truncated", { stderr_truncated: true }],
  ];
  for (const [name, changes] of cases) await t.test(name, async () => {
    const client = new CVerifierClient();
    client.compile = { ...client.compile, ...changes };
    const result = await verifyCCandidate(client, checkpointId);
    assert.equal(result.passed, false);
    assert.equal(result.tests, null);
    assert.deepEqual(client.calls, ["restore", "install", "compile", "remove"]);
  });
});

test("C verifier rejects failed, unexpected, or incomplete test results", async (t) => {
  const cases: Array<[string, Partial<ExecResult>]> = [
    ["test failure", { exit_code: 1, stdout: "FAIL\n" }],
    ["wrong test count", { stdout: "PASS: 3 cases\n" }],
    ["extra output", { stdout: EXPECTED_TEST_OUTPUT + "extra\n" }],
    ["stderr present", { stderr: "runtime diagnostic" }],
    ["stdout truncated", { stdout_truncated: true }],
    ["stderr truncated", { stderr_truncated: true }],
  ];
  for (const [name, changes] of cases) await t.test(name, async () => {
    const client = new CVerifierClient();
    client.tests = { ...client.tests, ...changes };
    const result = await verifyCCandidate(client, checkpointId);
    assert.equal(result.passed, false);
    assert.deepEqual(result.tests, client.tests);
    assert.equal(client.calls.at(-1), "remove");
  });
});

test("C verifier provisioning failure aborts rather than rejecting a candidate", async () => {
  const client = new CVerifierClient();
  client.install.exit_code = 1;
  await assert.rejects(verifyCCandidate(client, checkpointId), (error: unknown) => {
    assert.ok(error instanceof AggregateError);
    assert.match(error.errors[0].message, /Could not install trusted verifier/);
    return true;
  });
  assert.deepEqual(client.calls, ["restore", "install", "remove"]);
});

test("C verifier preserves infrastructure errors and always attempts owned cleanup", async (t) => {
  for (const stage of ["restore", "install", "compile", "tests", "cleanup", "combined"]) {
    await t.test(stage, async () => {
      const client = new CVerifierClient();
      const cleanupError = new Error("cleanup unavailable");
      if (stage === "cleanup" || stage === "combined") client.cleanupError = cleanupError;
      if (stage !== "cleanup") client.failureStage = stage === "combined" ? "tests" : stage;
      await assert.rejects(verifyCCandidate(client, checkpointId), (error: unknown) => {
        if (stage === "restore") assert.equal(error, client.failure);
        else {
          assert.ok(error instanceof AggregateError);
          assert.deepEqual(error.errors, stage === "cleanup" ? [cleanupError] :
            stage === "combined" ? [client.failure, cleanupError] : [client.failure]);
        }
        return true;
      });
      if (stage === "restore") assert.deepEqual(client.calls, ["restore"]);
      else assert.equal(client.calls.at(-1), "remove");
    });
  }
});
