import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { access, mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { createServer, type IncomingMessage, type ServerResponse } from "node:http";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { setImmediate as nextTurn } from "node:timers/promises";
import { fileURLToPath, pathToFileURL } from "node:url";
import type { TestContext } from "node:test";
import { SessionManager } from "@earendil-works/pi-coding-agent";

type Stage = "baseline-restore" | "baseline-compile" | "child-allocation" | "child-model" |
  "child-execution" | "child-capture" | "child-publication" | "candidate-compile" |
  "candidate-cleanup" | "second-child-model" | "report-publication";
interface Event { type: string; pid?: number; signal?: string; path?: string; role?: string }
interface RequestRecord { method?: string; path?: string; role?: string; pid: number }
interface Sandbox { role: string; pid: number }

export async function runExperimentScenario(t: TestContext, options: {
  stage?: Stage;
  signal?: "SIGINT" | "SIGTERM";
  holdChildCleanup?: boolean;
  childCleanupFails?: boolean;
  baselineFails?: boolean;
} = {}) {
  const temporary = await mkdtemp(join(tmpdir(), "agentbox-experiment-cli-test-"));
  const manager = SessionManager.create(temporary, join(temporary, "source-sessions"));
  const leafId = manager.appendMessage({ role: "user", content: "Repair the broken add.c.", timestamp: Date.now() });
  const sourceFile = manager.getSessionFile();
  assert.ok(sourceFile);
  const originalTranscript = await readFile(sourceFile);
  const baselineId = "b".repeat(64);
  const candidateIds = ["c".repeat(64), "d".repeat(64)];
  const referencePath = join(temporary, "baseline.json");
  await writeFile(referencePath, JSON.stringify({
    schemaVersion: 1, workspaceCheckpointId: baselineId, sourceSandboxId: "e".repeat(64),
    sessionId: manager.getSessionId(), sessionFile: sourceFile, leafId,
    createdAt: new Date().toISOString(),
  }));

  const events: Event[] = [];
  const requests: RequestRecord[] = [];
  const watchers: Array<{ matches: (event: Event) => boolean; resolve: (event: Event) => void }> = [];
  const record = (event: Event) => {
    events.push(event);
    for (let i = watchers.length - 1; i >= 0; i--) {
      const waiter = watchers[i]!;
      if (waiter.matches(event)) { watchers.splice(i, 1); waiter.resolve(event); }
    }
  };
  const waitFor = (matches: (event: Event) => boolean): Promise<Event> => {
    const found = events.find(matches);
    return found ? Promise.resolve(found) : new Promise((resolve) => watchers.push({ matches, resolve }));
  };
  const signal = options.signal ?? "SIGTERM";
  const active = new Map<string, Sandbox>();
  const created: string[] = [];
  const childPids: number[] = [];
  let root: ReturnType<typeof spawn> | undefined;
  let rootPid: number | undefined;
  let exited: Promise<{ code: number | null; signal: NodeJS.Signals | null }> | undefined;
  let rootClosed = false;
  let releaseChildCleanup: (() => void) | undefined;
  let stdout = "";
  let stderr = "";
  const handlerErrors: unknown[] = [];

  const respond = (res: ServerResponse, status: number, body?: unknown) => {
    if (res.destroyed) return;
    res.writeHead(status, { "Content-Type": "application/json" });
    res.end(body === undefined ? undefined : JSON.stringify(body));
  };
  const jsonBody = async (req: IncomingMessage) => {
    const chunks: Buffer[] = [];
    for await (const chunk of req) chunks.push(Buffer.from(chunk));
    return JSON.parse(Buffer.concat(chunks).toString("utf8"));
  };
  const signalDelivered = (pid: number) => waitFor((event) =>
    event.type === "signal-received" && event.pid === pid);
  const ready = () => record({ type: "stage-ready" });

  const handle = async (req: IncomingMessage, res: ServerResponse) => {
    if (req.method === "POST" && req.url === "/__test/events") {
      const event = await jsonBody(req) as Event;
      assert.equal(typeof event.type, "string");
      record(event);
      const isChild = event.pid !== rootPid;
      const childIndex = childPids.indexOf(event.pid!);
      const pausePublication = options.stage === "child-publication" && isChild && event.type === "checkpoint-published";
      const pauseReport = options.stage === "report-publication" && !isChild && event.type === "report-published";
      if ((options.stage === "child-model" && isChild && childIndex === 0 && event.type === "model-started") ||
          (options.stage === "second-child-model" && isChild && childIndex === 1 && event.type === "model-started") ||
          pausePublication || pauseReport) ready();
      // Retain a real handle while test-only filesystem pauses await a signal.
      if (pausePublication || pauseReport) await signalDelivered(event.pid!);
      respond(res, 204);
      return;
    }

    const pid = Number(req.headers["x-agentbox-test-pid"]);
    assert.ok(pid > 0, "API requests must identify their test process");
    const request: RequestRecord = { method: req.method, path: req.url, pid };
    requests.push(request);
    const restore = req.url?.match(/^\/checkpoints\/([a-f0-9]{64})\/restore$/);
    if (req.method === "POST" && restore) {
      const isChild = pid !== rootPid;
      if (isChild && !childPids.includes(pid)) childPids.push(pid);
      const role = isChild ? `candidate-${childPids.indexOf(pid) === 0 ? "A" : "B"}` :
        restore[1] === baselineId ? "baseline" : restore[1] === candidateIds[0] ? "verification-A" : "verification-B";
      request.role = role;
      const id = (100 + created.length).toString(16).padStart(64, "0");
      created.push(id);
      active.set(id, { role, pid });
      const pause = (options.stage === "baseline-restore" && role === "baseline") ||
        (options.stage === "child-allocation" && role === "candidate-A");
      if (pause) { ready(); await signalDelivered(pid); }
      respond(res, 201, { id, status: "running" });
      return;
    }

    const sandbox = req.url?.match(/^\/sandboxes\/([a-f0-9]{64})(\/exec|\/checkpoints)?$/);
    assert.ok(sandbox, `Unexpected API path: ${req.url}`);
    const id = sandbox[1]!;
    const owned = active.get(id);
    assert.ok(owned, `Request used unknown sandbox: ${id}`);
    request.role = owned.role;
    if (req.method === "DELETE") {
      record({ type: "cleanup", role: owned.role, pid });
      if (options.holdChildCleanup && owned.role === "candidate-A") {
        await new Promise<void>((resolve) => { releaseChildCleanup = resolve; record({ type: "held-child-cleanup" }); });
      }
      if (options.stage === "candidate-cleanup" && owned.role === "verification-A") {
        ready(); await signalDelivered(pid);
      }
      if (options.childCleanupFails && owned.role === "candidate-A") {
        respond(res, 500, { message: "test cleanup failure" });
      } else {
        active.delete(id);
        respond(res, 204);
      }
      return;
    }
    if (req.method === "POST" && sandbox[2] === "/checkpoints") {
      const index = owned.role === "candidate-A" ? 0 : 1;
      if (options.stage === "child-capture" && index === 0) { ready(); await signalDelivered(pid); }
      respond(res, 201, { id: candidateIds[index] });
      return;
    }
    assert.equal(sandbox[2], "/exec");
    const { argv } = await jsonBody(req);
    const compile = argv[0] === "cc";
    const tests = argv[0] === "/tmp/agentbox-check";
    const probe = pid !== rootPid;
    const pause = (options.stage === "baseline-compile" && owned.role === "baseline" && compile) ||
      (options.stage === "candidate-compile" && owned.role === "verification-A" && compile) ||
      (options.stage === "child-execution" && owned.role === "candidate-A" && probe);
    if (pause) {
      res.on("close", () => {
        if (!res.writableFinished) record({ type: "request-aborted", role: owned.role, pid });
      });
      ready();
      return;
    }
    if (options.baselineFails && owned.role === "baseline") {
      respond(res, 500, { message: "test verification unavailable" });
      return;
    }
    respond(res, 200, {
      stdout: tests ? owned.role === "baseline" ? "FAIL\n" : "PASS: 10 cases\n" : probe ? "observed candidate command\n" : "",
      stderr: "", exit_code: tests && owned.role === "baseline" ? 1 : 0,
      stdout_truncated: false, stderr_truncated: false,
    });
  };

  const server = createServer((req, res) => {
    void handle(req, res).catch((error) => { handlerErrors.push(error); respond(res, 500, { message: String(error) }); });
  });
  t.after(async () => {
    // Each test owns a separate process group, including nested runner children.
    if (root?.pid) {
      try { process.kill(-root.pid, "SIGKILL"); } catch (error) {
        if ((error as NodeJS.ErrnoException).code !== "ESRCH") throw error;
      }
    }
    try { await exited; } finally {
      server.closeAllConnections();
      await new Promise<void>((resolve) => server.close(() => resolve()));
      await rm(temporary, { recursive: true, force: true });
    }
  });
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  const address = server.address();
  assert.ok(address && typeof address !== "string");
  const runnerDirectory = fileURLToPath(new URL("../../", import.meta.url));
  const preload = pathToFileURL(fileURLToPath(new URL("./experiment-network.mjs", import.meta.url))).href;

  root = spawn(process.execPath, ["--import", "tsx", "src/gemini-candidate-demo.ts", referencePath], {
    cwd: runnerDirectory,
    detached: true,
    env: {
      ...process.env,
      NODE_OPTIONS: `--import=${preload}`,
      GEMINI_API_KEY: "unused-test-key", GEMINI_MODEL: "gemini-3.5-flash-lite",
      AGENTBOX_RUN_DIRECTORY: "", AGENTBOX_TEST_API_URL: `http://127.0.0.1:${address.port}`,
      AGENTBOX_TEST_EVENT_RELAY: "1", AGENTBOX_TEST_ARTIFACTS_PARENT: temporary,
      AGENTBOX_TEST_RUN_MODE: "resume",
      AGENTBOX_TEST_PAUSE: options.stage === "child-publication" ? "publication" : options.stage ?? "",
      AGENTBOX_TEST_MODEL_MODE: options.stage === "child-model" ? "hang" :
        options.stage === "second-child-model" ? "hang-B" : "success",
    },
    stdio: ["ignore", "pipe", "pipe"],
  });
  rootPid = root.pid;
  root.stdout?.on("data", (chunk) => { stdout += chunk; });
  root.stderr?.on("data", (chunk) => { stderr += chunk; });
  exited = new Promise((resolve, reject) => {
    root!.once("error", reject);
    root!.once("close", (code, exitSignal) => { rootClosed = true; resolve({ code, signal: exitSignal }); });
  });
  const waitWhileRunning = (matches: (event: Event) => boolean) => Promise.race([
    waitFor(matches), exited.then(() => { throw new Error(`Experiment exited before test boundary:\n${stdout}\n${stderr}`); }),
  ]);
  let publishedBeforeCancel: unknown;
  if (options.stage) {
    await waitWhileRunning((event) => event.type === "stage-ready");
    if (options.stage === "report-publication") {
      const event = await waitWhileRunning((event) => event.type === "experiment-directory");
      publishedBeforeCancel = JSON.parse(await readFile(join(event.path!, "report.json"), "utf8"));
    }
    assert.equal(root.kill(signal), true, "signal only the parent; it must forward cancellation itself");
    if (options.holdChildCleanup) {
      await waitWhileRunning((event) => event.type === "held-child-cleanup");
      await nextTurn();
      assert.equal(rootClosed, false, "parent exited before the child finished cleanup");
      assert.ok(releaseChildCleanup);
      releaseChildCleanup();
    }
  }

  const result = await exited;
  assert.deepEqual(handlerErrors, [], stdout + stderr);
  const experimentDirectory = events.find((event) => event.type === "experiment-directory")?.path;
  assert.ok(experimentDirectory, stdout + stderr);
  const report = JSON.parse(await readFile(join(experimentDirectory, "report.json"), "utf8"));
  assert.deepEqual(await readFile(sourceFile), originalTranscript);
  for (const event of events.filter((event) => event.type === "agent-directory")) {
    assert.ok(event.path);
    await assert.rejects(access(event.path), { code: "ENOENT" });
  }
  return {
    ...result, stdout, stderr, report, directory: experimentDirectory, events, requests,
    active, created, childPids, publishedBeforeCancel, rootPid,
  };
}
