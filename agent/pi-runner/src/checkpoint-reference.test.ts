import assert from "node:assert/strict";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";

import {
  loadAgentCheckpoint,
  parseAgentCheckpoint,
} from "./checkpoint-reference.js";

function validReference() {
  return {
    schemaVersion: 1,
    workspaceCheckpointId: "a".repeat(64),
    sourceSandboxId: "b".repeat(64),
    sessionId: "session-123",
    sessionFile: join(tmpdir(), "agentbox-session.jsonl"),
    leafId: "entry-123",
    createdAt: "2026-11-04T10:00:00.000Z",
  };
}

test("parser accepts a valid reference without modifying it", () => {
  const input = validReference();
  const before = structuredClone(input);

  const parsed = parseAgentCheckpoint(input);

  assert.deepEqual(parsed, before);
  assert.deepEqual(input, before);
  assert.notEqual(parsed, input);
});

test("parser rejects invalid objects and schema versions", () => {
  for (const value of [
    null,
    undefined,
    "checkpoint",
    42,
    [],
    {},
    { ...validReference(), schemaVersion: 2 },
    { ...validReference(), schemaVersion: "1" },
  ]) {
    assert.throws(() => parseAgentCheckpoint(value));
  }
});

test("parser requires every string field", () => {
  const fields = [
    "workspaceCheckpointId",
    "sourceSandboxId",
    "sessionId",
    "sessionFile",
    "leafId",
    "createdAt",
  ];

  for (const field of fields) {
    for (const value of [undefined, null, 42, "", "   "]) {
      assert.throws(
        () => parseAgentCheckpoint({ ...validReference(), [field]: value }),
        /Invalid checkpoint reference field/,
        `${field} should reject ${JSON.stringify(value)}`,
      );
    }
  }
});

test("parser validates ID formats", () => {
  for (const field of ["workspaceCheckpointId", "sourceSandboxId"]) {
    for (const value of [
      "a".repeat(63),
      "a".repeat(65),
      "A".repeat(64),
      "g".repeat(64),
      "../checkpoint",
    ]) {
      assert.throws(
        () => parseAgentCheckpoint({ ...validReference(), [field]: value }),
        field === "workspaceCheckpointId"
          ? /Invalid workspace checkpoint ID/
          : /Invalid source sandbox ID/,
        `${field} should reject ${JSON.stringify(value)}`,
      );
    }
  }
});

test("parser rejects relative session paths and invalid timestamps", () => {
  assert.throws(
    () => parseAgentCheckpoint({
      ...validReference(),
      sessionFile: "sessions/example.jsonl",
    }),
    /must use an absolute path/,
  );

  assert.throws(
    () => parseAgentCheckpoint({ ...validReference(), createdAt: "not-a-date" }),
    /Invalid checkpoint creation timestamp/,
  );
});

test("loader reads and validates a saved reference", async (t) => {
  const directory = await mkdtemp(join(tmpdir(), "agentbox-reference-test-"));
  t.after(() => rm(directory, { recursive: true, force: true }));

  const path = join(directory, "checkpoint.json");
  const reference = validReference();
  await writeFile(path, JSON.stringify(reference));
  assert.deepEqual(await loadAgentCheckpoint(path), reference);

  await writeFile(path, "{");
  await assert.rejects(loadAgentCheckpoint(path), SyntaxError);

  await writeFile(path, JSON.stringify({ schemaVersion: 2 }));
  await assert.rejects(
    loadAgentCheckpoint(path),
    /Unsupported checkpoint reference schema/,
  );

  await assert.rejects(
    loadAgentCheckpoint(join(directory, "missing.json")),
    { code: "ENOENT" },
  );
});
