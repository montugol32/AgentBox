import assert from "node:assert/strict";
import test from "node:test";
import { AgentBoxClient, type ExecResult } from "./agentbox-client.js";
import { verifyWorkspaceCandidate } from "./candidate-verifier.js";

const checkpointId = "a".repeat(64);
const sandboxId = "b".repeat(64);

class VerifierClient extends AgentBoxClient {
  readonly calls: string[] = [];
  restoreError?: Error;
  executeError?: Error;
  removeError?: Error;
  result: ExecResult = {
    stdout: "version-3\n", stderr: "", exit_code: 0,
    stdout_truncated: false, stderr_truncated: false,
  };

  override async restore(id: string): Promise<string> {
    this.calls.push(`restore:${id}`);
    if (this.restoreError) throw this.restoreError;
    return sandboxId;
  }

  override async execute(id: string, argv: string[]): Promise<ExecResult> {
    this.calls.push(`execute:${id}`);
    assert.deepEqual(argv, ["cat", "/workspace/demo.txt"]);
    if (this.executeError) throw this.executeError;
    return this.result;
  }

  override async remove(id: string): Promise<void> {
    this.calls.push(`remove:${id}`);
    if (this.removeError) throw this.removeError;
  }
}

const completeCalls = [
  `restore:${checkpointId}`, `execute:${sandboxId}`, `remove:${sandboxId}`,
];

test("verifier accepts exact content after successful cleanup", async () => {
  const client = new VerifierClient();
  const result = await verifyWorkspaceCandidate(client, checkpointId);
  assert.equal(result.passed, true);
  assert.equal(result.workspaceCheckpointId, checkpointId);
  assert.deepEqual(result.observed, client.result);
  assert.deepEqual(client.calls, completeCalls);
});

test("incorrect candidate results are rejected and cleaned up", async (t) => {
  const cases: Array<[string, Partial<ExecResult>]> = [
    ["older version", { stdout: "version-1\n" }],
    ["missing newline", { stdout: "version-3" }],
    ["extra output", { stdout: "version-3\nextra\n" }],
    ["nonzero exit", { exit_code: 7 }],
    ["stderr present", { stderr: "warning\n" }],
    ["stdout truncated", { stdout_truncated: true }],
    ["stderr truncated", { stderr_truncated: true }],
  ];
  for (const [name, changes] of cases) {
    await t.test(name, async () => {
      const client = new VerifierClient();
      client.result = { ...client.result, ...changes };
      const result = await verifyWorkspaceCandidate(client, checkpointId);
      assert.equal(result.passed, false);
      assert.deepEqual(result.observed, client.result);
      assert.deepEqual(client.calls, completeCalls);
    });
  }
});

test("verifier restore failure propagates without execution or removal", async () => {
  const client = new VerifierClient();
  const failure = new Error("restore unavailable");
  client.restoreError = failure;
  await assert.rejects(verifyWorkspaceCandidate(client, checkpointId), (error: unknown) => error === failure);
  assert.deepEqual(client.calls, [`restore:${checkpointId}`]);
});

test("execution and cleanup failures prevent a verification result", async (t) => {
  for (const scenario of ["execution", "cleanup", "both"]) {
    await t.test(scenario, async () => {
      const client = new VerifierClient();
      const executionFailure = new Error("execution unavailable");
      const cleanupFailure = new Error("cleanup unavailable");
      if (scenario !== "cleanup") client.executeError = executionFailure;
      if (scenario !== "execution") client.removeError = cleanupFailure;
      const expectedErrors = [
        ...(client.executeError ? [executionFailure] : []),
        ...(client.removeError ? [cleanupFailure] : []),
      ];
      await assert.rejects(verifyWorkspaceCandidate(client, checkpointId), (error: unknown) => {
        assert.ok(error instanceof AggregateError);
        assert.deepEqual(error.errors, expectedErrors);
        return true;
      });
      assert.deepEqual(client.calls, completeCalls);
    });
  }
});
