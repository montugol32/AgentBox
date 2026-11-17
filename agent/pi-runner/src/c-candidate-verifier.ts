import assert from "node:assert/strict";

import { AgentBoxClient, type ExecResult } from "./agentbox-client.js";
import { EXPECTED_TEST_OUTPUT, TRUSTED_VERIFIER } from "./c-repair-fixture.js";

export interface CVerification {
  workspaceCheckpointId: string;
  passed: boolean;
  compile: ExecResult;
  tests: ExecResult | null;
}

function cleanSuccess(result: ExecResult): boolean {
  return result.exit_code === 0 &&
    result.stderr === "" &&
    !result.stdout_truncated &&
    !result.stderr_truncated;
}

export async function verifyCCandidate(
  client: AgentBoxClient,
  workspaceCheckpointId: string,
  signal?: AbortSignal,
): Promise<CVerification> {
  signal?.throwIfAborted();
  // Let allocation finish so cancellation cannot hide the new sandbox ID.
  const sandboxId = await client.restore(workspaceCheckpointId);
  console.log("C verification sandbox:", sandboxId);

  const failures: unknown[] = [];
  let verification: CVerification | undefined;

  try {
    signal?.throwIfAborted();
    // Install the host-controlled verifier outside the restored workspace.
    const install = await client.execute(sandboxId, [
      "sh", "-c", `printf '%s' "$1" > /tmp/agentbox-verifier.c`,
      "install-verifier", TRUSTED_VERIFIER,
    ], signal);
    signal?.throwIfAborted();
    assert.ok(cleanSuccess(install), "Could not install trusted verifier");

    const compile = await client.execute(sandboxId, [
      "cc", "-std=c11", "-Wall", "-Wextra", "-Werror",
      "/workspace/add.c", "/tmp/agentbox-verifier.c",
      "-o", "/tmp/agentbox-check",
    ], signal);
    signal?.throwIfAborted();

    let tests: ExecResult | null = null;
    if (cleanSuccess(compile)) {
      tests = await client.execute(sandboxId, ["/tmp/agentbox-check"], signal);
      signal?.throwIfAborted();
    }

    verification = {
      workspaceCheckpointId,
      passed:
        cleanSuccess(compile) &&
        tests !== null &&
        cleanSuccess(tests) &&
        tests.stdout === EXPECTED_TEST_OUTPUT,
      compile,
      tests,
    };
  } catch (error) {
    failures.push(error);
  } finally {
    try {
      await client.remove(sandboxId);
      console.log("C verification sandbox removed");
    } catch (error) {
      failures.push(error);
    }
  }

  // Cancellation can also arrive while independent cleanup is pending.
  if (signal?.aborted && !failures.includes(signal.reason)) {
    failures.unshift(signal.reason);
  }
  if (failures.length > 0) {
    throw new AggregateError(failures, "C candidate verification failed");
  }
  assert.ok(verification);
  return verification;
}
