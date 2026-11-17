import assert from "node:assert/strict";
import { AgentBoxClient } from "./agentbox-client.js";

const client = new AgentBoxClient();
const sandboxIds: string[] = [];
const failures: unknown[] = [];

async function writeVersion(id: string, version: string): Promise<void> {
  const result = await client.execute(id, [
    "sh",
    "-c",
    `printf '%s\\n' "$1" > /workspace/demo.txt`,
    "write-version",
    version,
  ]);

  assert.equal(result.exit_code, 0, result.stderr);
}

async function expectVersion(id: string, version: string): Promise<void> {
  const result = await client.execute(id, ["cat", "/workspace/demo.txt"]);

  assert.equal(result.exit_code, 0, result.stderr);
  assert.equal(result.stdout, `${version}\n`);
}

try {
  const originalId = await client.create();
  sandboxIds.push(originalId);
  console.log("Created:", originalId);

  await writeVersion(originalId, "version-1");

  const checkpointId = await client.checkpoint(originalId);
  console.log("Checkpoint:", checkpointId);

  await writeVersion(originalId, "version-2");

  const restoredId = await client.restore(checkpointId);
  sandboxIds.push(restoredId);
  console.log("Restored:", restoredId);

  assert.notEqual(restoredId, originalId);
  await expectVersion(restoredId, "version-1");
  console.log("PASS: restored sandbox contains version-1");

  await writeVersion(restoredId, "restored-only");
  await expectVersion(restoredId, "restored-only");
  await expectVersion(originalId, "version-2");
  console.log("PASS: restored workspace is writable and isolated");
} catch (error) {
  failures.push(error);
} finally {
  // Attempt every removal, even if another removal fails.
  const results = await Promise.allSettled(
    sandboxIds.map(async (id) => {
      await client.remove(id);
      console.log("Removed:", id);
    }),
  );

  for (const result of results) {
    if (result.status === "rejected") {
      failures.push(result.reason);
    }
  }
}

if (failures.length > 0) {
  throw new AggregateError(failures, "Checkpoint smoke failed");
}

console.log("PASS: TypeScript checkpoint and restore; cleanup completed");
