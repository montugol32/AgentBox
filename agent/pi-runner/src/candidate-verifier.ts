import assert from "node:assert/strict";

import { AgentBoxClient, type ExecResult } from "./agentbox-client.js";

export interface CandidateVerification {
  workspaceCheckpointId: string;
  passed: boolean;
  observed: ExecResult;
}

// Fixed expectation for the version-3 continuation demo, supplied by the
// verifier rather than the agent.
export async function verifyWorkspaceCandidate(
  client: AgentBoxClient,
  workspaceCheckpointId: string,
): Promise<CandidateVerification> {
  const sandboxId = await client.restore(workspaceCheckpointId);
  console.log("Verification sandbox:", sandboxId);

  const failures: unknown[] = [];
  let observed: ExecResult | undefined;

  try {
    observed = await client.execute(sandboxId, ["cat", "/workspace/demo.txt"]);
  } catch (error) {
    failures.push(error);
  } finally {
    try {
      await client.remove(sandboxId);
      console.log("Verification sandbox removed");
    } catch (error) {
      failures.push(error);
    }
  }

  if (failures.length > 0) {
    throw new AggregateError(failures, "Candidate verification failed");
  }
  assert.ok(observed);

  return {
    workspaceCheckpointId,
    passed:
      observed.exit_code === 0 &&
      observed.stdout === "version-3\n" &&
      observed.stderr === "" &&
      !observed.stdout_truncated &&
      !observed.stderr_truncated,
    observed,
  };
}
