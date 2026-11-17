import assert from "node:assert/strict";
import { mkdtemp, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test, { type TestContext } from "node:test";
import { SessionManager } from "@earendil-works/pi-coding-agent";
import type { AgentCheckpoint } from "./agent-checkpoint.js";
import { AgentBoxClient, type ExecResult } from "./agentbox-client.js";
import { runCRepairExperiment } from "./c-candidate-experiment.js";
import {
  BROKEN_SOURCE, WRONG_CANDIDATE, CORRECT_CANDIDATE, EXPECTED_TEST_OUTPUT, TRUSTED_VERIFIER,
} from "./c-repair-fixture.js";

const baselineId = "b".repeat(64);
const candidates = [{ name: "A", source: WRONG_CANDIDATE }, { name: "B", source: CORRECT_CANDIDATE }];

class CExperimentClient extends AgentBoxClient {
  readonly snapshots = new Map([[baselineId, BROKEN_SOURCE]]);
  readonly active = new Map<string, { source: string; checkpoint: string; harness: boolean }>();
  readonly restored: Array<{ checkpoint: string; id: string }> = [];
  readonly branchIds: string[] = [];
  readonly removed: string[] = [];
  fault?: string;
  failure = new Error("injected experiment failure");
  cleanupFailure = new Error("injected cleanup failure");
  private branchAttempts = 0;

  override async restore(checkpoint: string): Promise<string> {
    if (checkpoint === baselineId && ++this.branchAttempts === 2 && this.fault === "second restore") throw this.failure;
    const source = this.snapshots.get(checkpoint);
    assert.notEqual(source, undefined);
    const id = (100 + this.restored.length).toString(16).padStart(64, "0");
    this.restored.push({ checkpoint, id });
    this.active.set(id, { source: source!, checkpoint, harness: false });
    if (checkpoint === baselineId) this.branchIds.push(id);
    return id;
  }
  override async execute(id: string, argv: string[]): Promise<ExecResult> {
    const workspace = this.active.get(id);
    assert.ok(workspace);
    const result: ExecResult = {
      stdout: "", stderr: "", exit_code: 0, stdout_truncated: false, stderr_truncated: false,
    };
    if (argv[0] === "sh" && argv[3] === "write-candidate") {
      assert.equal(workspace.checkpoint, baselineId);
      workspace.source = argv[4]!;
      if (this.fault === "write") result.exit_code = 7;
    } else if (argv[0] === "cat") {
      assert.deepEqual(argv, ["cat", "/workspace/add.c"]);
      result.stdout = this.fault === "read mismatch" ? "wrong source" : workspace.source;
      if (this.fault === "read truncation") result.stdout_truncated = true;
    } else if (argv[0] === "sh") {
      assert.notEqual(workspace.checkpoint, baselineId, "verifier must use a fresh candidate snapshot");
      assert.equal(argv[4], TRUSTED_VERIFIER);
      workspace.harness = true;
      if (this.fault === "verification") throw this.failure;
    } else if (argv[0] === "cc") {
      assert.equal(workspace.harness, true);
      assert.ok(argv.includes("/tmp/agentbox-verifier.c"));
      if (workspace.source === "invalid C") {
        result.exit_code = 1;
        result.stderr = "syntax error";
      }
    } else {
      assert.deepEqual(argv, ["/tmp/agentbox-check"]);
      result.stdout = workspace.source === CORRECT_CANDIDATE ? EXPECTED_TEST_OUTPUT : "FAIL\n";
      result.exit_code = workspace.source === CORRECT_CANDIDATE ? 0 : 1;
    }
    return result;
  }
  override async checkpoint(id: string): Promise<string> {
    if (this.fault === "checkpoint" || this.fault === "combined") throw this.failure;
    const workspace = this.active.get(id);
    assert.ok(workspace);
    const checkpoint = (1000 + this.snapshots.size).toString(16).padStart(64, "0");
    this.snapshots.set(checkpoint, workspace.source);
    workspace.source = "mutated after snapshot";
    return checkpoint;
  }
  override async remove(id: string): Promise<void> {
    this.removed.push(id);
    if ((this.fault === "cleanup" || this.fault === "combined") && id === this.branchIds[0]) throw this.cleanupFailure;
    this.active.delete(id);
  }
}

async function fixture(t: TestContext) {
  const directory = await mkdtemp(join(tmpdir(), "agentbox-c-experiment-test-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const manager = SessionManager.create(directory, join(directory, "sessions"));
  const leafId = manager.appendMessage({ role: "user", content: "Repair add.c.", timestamp: Date.now() });
  const sessionFile = manager.getSessionFile();
  assert.ok(sessionFile);
  const baseline: AgentCheckpoint = {
    schemaVersion: 1, workspaceCheckpointId: baselineId, sourceSandboxId: "a".repeat(64),
    sessionId: manager.getSessionId(), sessionFile, leafId, createdAt: new Date().toISOString(),
  };
  const laterLeaf = manager.appendMessage({ role: "user", content: "Later source observation.", timestamp: Date.now() });
  return { baseline, laterLeaf };
}

test("C experiment selects tested source from independent saved snapshots", async (t) => {
  const { baseline, laterLeaf } = await fixture(t);
  const original = await readFile(baseline.sessionFile);
  const client = new CExperimentClient();
  const result = await runCRepairExperiment(client, baseline, candidates);

  assert.deepEqual(result.candidates.map((candidate) => candidate.verification.passed), [false, true]);
  assert.equal(result.selectedCandidate, "B");
  assert.deepEqual(result.selectedCheckpoint, result.candidates[1]!.checkpoint);
  assert.deepEqual(result.candidates.map((candidate) => candidate.source), [WRONG_CANDIDATE, CORRECT_CANDIDATE]);
  assert.equal(result.candidates[1]!.verification.tests?.stdout, EXPECTED_TEST_OUTPUT);
  assert.equal(client.restored.length, 4);
  assert.equal(new Set(client.restored.map(({ id }) => id)).size, 4);
  assert.equal(client.active.size, 0);
  assert.equal(result.cleanupCompleted, true);
  assert.equal(client.snapshots.get(baselineId), BROKEN_SOURCE);
  assert.deepEqual(await readFile(baseline.sessionFile), original);
  const branches = result.candidates.map((candidate) => SessionManager.open(candidate.checkpoint.sessionFile));
  assert.notEqual(branches[0]!.getSessionId(), branches[1]!.getSessionId());
  for (const [index, branch] of branches.entries()) {
    assert.equal(branch.getLeafId(), result.candidates[index]!.checkpoint.leafId);
    assert.equal(branch.getEntry(laterLeaf), undefined);
    assert.equal(branch.getEntry(result.candidates[1 - index]!.checkpoint.leafId), undefined);
  }
});

test("C selection handles ties, all failed tests, and compilation failure", async (t) => {
  for (const [name, sources, winner] of [
    ["tie", [CORRECT_CANDIDATE, CORRECT_CANDIDATE], "A"],
    ["all fail", [WRONG_CANDIDATE, BROKEN_SOURCE], null],
    ["compile failure", ["invalid C", CORRECT_CANDIDATE], "B"],
  ] as const) await t.test(name, async (t) => {
    const { baseline } = await fixture(t);
    const client = new CExperimentClient();
    const result = await runCRepairExperiment(client, baseline, [
      { name: "A", source: sources[0] }, { name: "B", source: sources[1] },
    ]);
    assert.equal(result.selectedCandidate, winner);
    assert.equal(result.selectedCheckpoint === null, winner === null);
    if (name === "compile failure") assert.equal(result.candidates[0]!.verification.tests, null);
    assert.equal(client.active.size, 0);
  });
});

test("invalid C candidate lists allocate nothing", async (t) => {
  const { baseline } = await fixture(t);
  for (const list of [[], [{ name: " ", source: CORRECT_CANDIDATE }], [candidates[0]!, candidates[0]!]]) {
    const client = new CExperimentClient();
    await assert.rejects(runCRepairExperiment(client, baseline, list), /unique, nonempty names/);
    assert.deepEqual(client.restored, []);
  }
});

test("C experiment aborts on infrastructure errors and attempts every branch removal", async (t) => {
  for (const fault of ["second restore", "write", "read mismatch", "read truncation", "checkpoint", "verification", "cleanup", "combined"]) {
    await t.test(fault, async (t) => {
      const { baseline } = await fixture(t);
      const client = new CExperimentClient();
      client.fault = fault;
      await assert.rejects(runCRepairExperiment(client, baseline, candidates), (error: unknown) => {
        assert.ok(error instanceof AggregateError);
        if (fault === "combined") assert.deepEqual(error.errors, [client.failure, client.cleanupFailure]);
        if (fault === "second restore" || fault === "checkpoint") assert.ok(error.errors.includes(client.failure));
        if (fault === "cleanup") assert.ok(error.errors.includes(client.cleanupFailure));
        if (fault === "verification") {
          assert.ok(error.errors[0] instanceof AggregateError);
          assert.equal(error.errors[0].errors[0], client.failure);
        }
        return true;
      });
      for (const id of client.branchIds) assert.ok(client.removed.includes(id));
      if (fault !== "cleanup" && fault !== "combined") assert.equal(client.active.size, 0);
      if (fault === "cleanup") assert.equal(client.branchIds.length, 2);
    });
  }
});
