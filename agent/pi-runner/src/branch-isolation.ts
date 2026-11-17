import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";

import type { AgentCheckpoint } from "./agent-checkpoint.js";
import { restoreAgentCheckpoint } from "./agent-restore.js";
import { AgentBoxClient } from "./agentbox-client.js";

// A deterministic smoke check for a checkpoint containing version-1.
export async function checkBranchIsolation(
  client: AgentBoxClient,
  checkpoint: AgentCheckpoint,
): Promise<void> {
  const originalTranscript = await readFile(checkpoint.sessionFile);
  const sandboxIds: string[] = [];
  const failures: unknown[] = [];

  async function expectContent(id: string, expected: string): Promise<void> {
    const result = await client.execute(id, ["cat", "/workspace/demo.txt"]);
    assert.equal(result.exit_code, 0, result.stderr);
    assert.equal(result.stdout, expected);
    assert.equal(result.stdout_truncated, false);
  }

  async function writeContent(id: string, content: string): Promise<void> {
    const result = await client.execute(id, [
      "sh", "-c", `printf '%s\\n' "$1" > /workspace/demo.txt`,
      "write-content", content,
    ]);
    assert.equal(result.exit_code, 0, result.stderr);
  }

  try {
    const branchA = await restoreAgentCheckpoint(client, checkpoint);
    sandboxIds.push(branchA.sandboxId);
    console.log("Branch A:", branchA.sandboxId);

    const branchB = await restoreAgentCheckpoint(client, checkpoint);
    sandboxIds.push(branchB.sandboxId);
    console.log("Branch B:", branchB.sandboxId);
    assert.notEqual(branchA.sandboxId, branchB.sandboxId);

    const historyA = branchA.sessionManager;
    const historyB = branchB.sessionManager;
    assert.notEqual(historyA.getSessionId(), historyB.getSessionId());
    assert.notEqual(historyA.getSessionId(), checkpoint.sessionId);
    assert.notEqual(historyB.getSessionId(), checkpoint.sessionId);
    assert.notEqual(historyA.getSessionFile(), historyB.getSessionFile());
    assert.equal(historyA.getLeafId(), checkpoint.leafId);
    assert.equal(historyB.getLeafId(), checkpoint.leafId);

    await expectContent(branchA.sandboxId, "version-1\n");
    await expectContent(branchB.sandboxId, "version-1\n");
    console.log("PASS: both branches start from the same workspace");

    await writeContent(branchA.sandboxId, "candidate-A");
    await expectContent(branchA.sandboxId, "candidate-A\n");
    await expectContent(branchB.sandboxId, "version-1\n");

    await writeContent(branchB.sandboxId, "candidate-B");
    await expectContent(branchB.sandboxId, "candidate-B\n");
    await expectContent(branchA.sandboxId, "candidate-A\n");
    console.log("PASS: branch workspace changes stay isolated");

    // Demonstrate that later entries in one branch cannot enter its sibling.
    const branchLeaf = historyA.appendMessage({
      role: "user", content: "Branch A now contains candidate-A.", timestamp: Date.now(),
    });
    assert.equal(historyB.getEntry(branchLeaf), undefined);
    assert.equal(historyB.getLeafId(), checkpoint.leafId);
    assert.deepEqual(await readFile(checkpoint.sessionFile), originalTranscript);
    console.log("PASS: branch histories are independent; source transcript unchanged");
  } catch (error) {
    failures.push(error);
  } finally {
    const results = await Promise.allSettled(
      sandboxIds.map(async (id) => {
        await client.remove(id);
        console.log("Removed:", id);
      }),
    );
    for (const result of results) {
      if (result.status === "rejected") failures.push(result.reason);
    }
  }

  if (failures.length > 0) {
    throw new AggregateError(failures, "Branch smoke failed");
  }
}
