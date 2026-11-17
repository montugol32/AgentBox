import assert from "node:assert/strict";
import { mkdtemp, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test, { type TestContext } from "node:test";
import { SessionManager } from "@earendil-works/pi-coding-agent";
import type { AgentCheckpoint } from "./agent-checkpoint.js";
import { AgentBoxClient, type ExecResult } from "./agentbox-client.js";
import { runCandidateExperiment } from "./candidate-experiment.js";

const baselineId = "b".repeat(64);
const candidates = [{ name: "A", content: "version-2" }, { name: "B", content: "version-3" }];

class ExperimentClient extends AgentBoxClient {
  readonly snapshots = new Map([[baselineId, "version-1\n"]]);
  readonly active = new Map<string, { content: string; source: string }>();
  readonly restored: Array<{ checkpoint: string; id: string }> = [];
  readonly removed: string[] = [];
  readonly branchIds: string[] = [];
  mutateAfterCheckpoint = false;
  secondBranchError?: Error;
  checkpointError?: Error;
  verificationError?: Error;
  cleanupError?: Error;
  failWrite = false;
  private branchAttempts = 0;

  override async restore(checkpoint: string): Promise<string> {
    if (checkpoint === baselineId && ++this.branchAttempts === 2 && this.secondBranchError) {
      throw this.secondBranchError;
    }
    const content = this.snapshots.get(checkpoint);
    assert.notEqual(content, undefined, "unknown checkpoint");
    const id = (100 + this.restored.length).toString(16).padStart(64, "0");
    this.restored.push({ checkpoint, id });
    this.active.set(id, { content: content!, source: checkpoint });
    if (checkpoint === baselineId) this.branchIds.push(id);
    return id;
  }

  override async execute(id: string, argv: string[]): Promise<ExecResult> {
    const workspace = this.active.get(id);
    assert.ok(workspace, "unknown sandbox");
    let stdout = "";
    let exit_code = 0;
    if (argv[0] === "cat") {
      assert.deepEqual(argv, ["cat", "/workspace/demo.txt"]);
      assert.notEqual(workspace.source, baselineId, "verification must restore the candidate snapshot");
      if (this.verificationError) throw this.verificationError;
      stdout = workspace.content;
    } else {
      assert.equal(argv[0], "sh");
      assert.equal(workspace.source, baselineId, "write must target a candidate branch");
      workspace.content = `${argv[4]}\n`;
      if (this.failWrite) exit_code = 7;
    }
    return { stdout, stderr: "", exit_code, stdout_truncated: false, stderr_truncated: false };
  }

  override async checkpoint(id: string): Promise<string> {
    if (this.checkpointError) throw this.checkpointError;
    const workspace = this.active.get(id);
    assert.ok(workspace);
    const checkpoint = (1000 + this.snapshots.size).toString(16).padStart(64, "0");
    this.snapshots.set(checkpoint, workspace.content);
    if (this.mutateAfterCheckpoint) workspace.content = "changed after capture\n";
    return checkpoint;
  }

  override async remove(id: string): Promise<void> {
    this.removed.push(id);
    if (this.cleanupError && id === this.branchIds[0]) throw this.cleanupError;
    this.active.delete(id);
  }
}

async function fixture(t: TestContext) {
  const directory = await mkdtemp(join(tmpdir(), "agentbox-experiment-test-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const manager = SessionManager.create(directory, join(directory, "sessions"));
  const leafId = manager.appendMessage({ role: "user", content: "Baseline observation.", timestamp: Date.now() });
  const sessionFile = manager.getSessionFile();
  assert.ok(sessionFile);
  const baseline: AgentCheckpoint = {
    schemaVersion: 1, workspaceCheckpointId: baselineId, sourceSandboxId: "a".repeat(64),
    sessionId: manager.getSessionId(), sessionFile, leafId, createdAt: new Date().toISOString(),
  };
  const laterLeaf = manager.appendMessage({ role: "user", content: "Later source observation.", timestamp: Date.now() });
  return { baseline, laterLeaf };
}

test("experiment rejects A and selects B using fresh verification snapshots", async (t) => {
  const { baseline, laterLeaf } = await fixture(t);
  const originalBytes = await readFile(baseline.sessionFile);
  const client = new ExperimentClient();
  client.mutateAfterCheckpoint = true;
  const result = await runCandidateExperiment(client, baseline, candidates);

  assert.deepEqual(result.candidates.map((candidate) => candidate.verification.passed), [false, true]);
  assert.equal(result.selectedCandidate, "B");
  assert.deepEqual(result.selectedCheckpoint, result.candidates[1]!.checkpoint);
  assert.equal(result.selectionPolicy, "first-passing-in-input-order");
  assert.equal(result.cleanupCompleted, true);
  assert.equal(client.restored.length, 4, "two candidate and two verification containers required");
  assert.equal(new Set(client.restored.map(({ id }) => id)).size, 4);
  assert.equal(client.active.size, 0);
  assert.deepEqual([...client.removed].sort(), client.restored.map(({ id }) => id).sort());
  assert.equal(client.snapshots.get(baselineId), "version-1\n");
  assert.deepEqual(await readFile(baseline.sessionFile), originalBytes);

  const branches = result.candidates.map((candidate) => SessionManager.open(candidate.checkpoint.sessionFile));
  assert.notEqual(branches[0]!.getSessionId(), branches[1]!.getSessionId());
  for (const [index, branch] of branches.entries()) {
    assert.equal(branch.getLeafId(), result.candidates[index]!.checkpoint.leafId);
    assert.ok(branch.getEntry(baseline.leafId));
    assert.equal(branch.getEntry(laterLeaf), undefined);
    assert.equal(branch.getEntry(result.candidates[1 - index]!.checkpoint.leafId), undefined);
  }
});

test("selection uses input order for ties and returns no winner when all fail", async (t) => {
  for (const [name, content, winner] of [
    ["both pass", "version-3", "A"], ["both fail", "version-2", null],
  ] as const) {
    await t.test(name, async (t) => {
      const { baseline } = await fixture(t);
      const client = new ExperimentClient();
      const result = await runCandidateExperiment(client, baseline, [
        { name: "A", content }, { name: "B", content },
      ]);
      assert.equal(result.selectedCandidate, winner);
      assert.equal(result.selectedCheckpoint === null, winner === null);
      assert.equal(client.active.size, 0);
      assert.equal(result.candidates.length, 2);
    });
  }
});

test("invalid candidate lists allocate no sandboxes", async (t) => {
  const { baseline } = await fixture(t);
  for (const list of [[], [{ name: " ", content: "x" }], [candidates[0]!, candidates[0]!]]) {
    const client = new ExperimentClient();
    await assert.rejects(runCandidateExperiment(client, baseline, list), /unique, nonempty names/);
    assert.deepEqual(client.restored, []);
  }
});

test("infrastructure failures abort selection and clean up acquired branches", async (t) => {
  for (const scenario of ["second restore", "checkpoint", "verification", "write exit", "cleanup", "combined"]) {
    await t.test(scenario, async (t) => {
      const { baseline } = await fixture(t);
      const client = new ExperimentClient();
      const failure = new Error(`injected ${scenario} failure`);
      const cleanupFailure = new Error("cleanup failure");
      if (scenario === "second restore") client.secondBranchError = failure;
      if (scenario === "checkpoint" || scenario === "combined") client.checkpointError = failure;
      if (scenario === "verification") client.verificationError = failure;
      if (scenario === "write exit") client.failWrite = true;
      if (scenario === "cleanup") client.cleanupError = failure;
      if (scenario === "combined") client.cleanupError = cleanupFailure;

      await assert.rejects(runCandidateExperiment(client, baseline, candidates), (error: unknown) => {
        assert.ok(error instanceof AggregateError);
        if (scenario === "verification") {
          assert.ok(error.errors[0] instanceof AggregateError);
          assert.equal(error.errors[0].errors[0], failure);
        } else if (scenario !== "write exit") {
          assert.ok(error.errors.includes(failure));
        }
        if (scenario === "combined") assert.ok(error.errors.includes(cleanupFailure));
        return true;
      });
      for (const id of client.branchIds) assert.ok(client.removed.includes(id));
      if (!client.cleanupError) assert.equal(client.active.size, 0);
      if (scenario === "cleanup") assert.equal(client.branchIds.length, 2);
    });
  }
});
