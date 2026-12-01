import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { createServer, type ServerResponse } from "node:http";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import type { TestContext } from "node:test";
import { SessionManager } from "@earendil-works/pi-coding-agent";

export const sandboxId = "a".repeat(64);
export const checkpointId = "b".repeat(64);
type Stage = "before-allocation" | "allocation" | "model" | "execution" |
  "checkpoint" | "publication" | "cleanup";
interface HarnessEvent {
  type: string;
  signal?: string;
  path?: string;
}

export interface RunnerScenario {
  stage?: Stage;
  signal?: "SIGINT" | "SIGTERM";
  mode?: "normal" | "resume" | "repair";
  deleteStatus?: number;
  repeatDuringCleanup?: boolean;
  legacyTool?: boolean;
}

export async function runRunnerScenario(t: TestContext, scenario: RunnerScenario) {
  const temporary = await mkdtemp(join(tmpdir(), "rekiln-runner-test-"));
  const runDirectory = join(temporary, "run");
  const requests: string[] = [];
  const events: HarnessEvent[] = [];
  const watchers: Array<{ type: string; signal?: string; resolve: (event: HarnessEvent) => void }> = [];
  const record = (event: HarnessEvent) => {
    events.push(event);
    for (let i = watchers.length - 1; i >= 0; i--) {
      const watcher = watchers[i]!;
      if (watcher.type === event.type && (!watcher.signal || watcher.signal === event.signal)) {
        watchers.splice(i, 1);
        watcher.resolve(event);
      }
    }
  };
  const waitFor = (type: string, signal?: string): Promise<HarnessEvent> => {
    const found = events.find((event) => event.type === type && (!signal || signal === event.signal));
    return found ? Promise.resolve(found) : new Promise((resolve) => watchers.push({ type, signal, resolve }));
  };
  const signal = scenario.signal ?? "SIGTERM";
  const mode = scenario.mode ?? "normal";
  let baselinePath: string | undefined;
  let baselineBytes: Buffer | undefined;
  let sourceSessionFile: string | undefined;

  if (mode === "resume") {
    const manager = SessionManager.create(temporary, join(temporary, "source-sessions"));
    let leafId = manager.appendMessage({ role: "user", content: "Saved conversation boundary.", timestamp: Date.now() });
    if (scenario.legacyTool) {
      manager.appendMessage({
        role: "assistant", api: "google-generative-ai", provider: "google", model: "test-model",
        content: [{ type: "toolCall", id: "legacy-call", name: "agentbox_exec", arguments: { argv: ["true"] } }],
        usage: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0, totalTokens: 0,
          cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0, total: 0 } },
        stopReason: "toolUse", timestamp: Date.now(),
      });
      leafId = manager.appendMessage({
        role: "toolResult", toolCallId: "legacy-call", toolName: "agentbox_exec",
        content: [{ type: "text", text: "saved result" }], isError: false, timestamp: Date.now(),
      });
    }
    sourceSessionFile = manager.getSessionFile();
    assert.ok(sourceSessionFile);
    baselineBytes = await readFile(sourceSessionFile);
    baselinePath = join(temporary, "baseline.json");
    await writeFile(baselinePath, JSON.stringify({
      schemaVersion: 1, workspaceCheckpointId: checkpointId, sourceSandboxId: "c".repeat(64),
      sessionId: manager.getSessionId(), sessionFile: sourceSessionFile, leafId,
      createdAt: new Date().toISOString(),
    }));
  }

  const respond = (res: ServerResponse, status: number, body?: unknown) => {
    if (res.destroyed) return;
    res.writeHead(status, { "Content-Type": "application/json" });
    res.end(body === undefined ? undefined : JSON.stringify(body));
  };
  const server = createServer((req, res) => {
    requests.push(`${req.method} ${req.url}`);
    const allocation = req.method === "POST" && (req.url === "/sandboxes" ||
      req.url === `/checkpoints/${checkpointId}/restore`);
    if (allocation) {
      res.on("close", () => {
        if (!res.writableFinished) record({ type: "allocation-request-aborted" });
      });
      record({ type: "allocation" });
      const finish = () => respond(res, 201, { id: sandboxId, status: "running" });
      if (scenario.stage === "allocation") void waitFor("signal-received", signal).then(finish);
      else finish();
      return;
    }
    if (req.method === "POST" && req.url === `/sandboxes/${sandboxId}/exec`) {
      req.resume();
      record({ type: "execution" });
      if (scenario.stage === "execution") {
        res.on("close", () => {
          if (!res.writableFinished) record({ type: "execution-request-aborted" });
        });
      } else {
        respond(res, 200, {
          stdout: mode === "resume" ? "hello-from-resumed-agent\n" : "hello-from-gemini\n",
          stderr: "", exit_code: mode === "resume" ? 0 : 7,
          stdout_truncated: false, stderr_truncated: false,
        });
      }
      return;
    }
    if (req.method === "POST" && req.url === `/sandboxes/${sandboxId}/checkpoints`) {
      record({ type: "checkpoint" });
      const finish = () => respond(res, 201, { id: checkpointId });
      if (scenario.stage === "checkpoint") void waitFor("signal-received", signal).then(finish);
      else finish();
      return;
    }
    if (req.method === "DELETE" && req.url === `/sandboxes/${sandboxId}`) {
      record({ type: "cleanup" });
      const status = scenario.deleteStatus ?? 204;
      const finish = () => respond(res, status, status >= 400 ? { message: "cleanup failed" } : undefined);
      if (scenario.repeatDuringCleanup) void waitFor("signal-received", "SIGINT").then(finish);
      else if (scenario.stage === "cleanup") void waitFor("signal-received", signal).then(finish);
      else finish();
      return;
    }
    record({ type: "unexpected-api-request" });
    respond(res, 500, { message: "Unexpected request" });
  });

  let child: ReturnType<typeof spawn> | undefined;
  let exited: Promise<{ code: number | null; signal: NodeJS.Signals | null }> | undefined;
  t.after(async () => {
    if (child && child.exitCode === null && child.signalCode === null) child.kill("SIGKILL");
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
  const preload = fileURLToPath(new URL("./runner-network.mjs", import.meta.url));
  const args = mode === "resume" ? ["--resume", baselinePath!] : mode === "repair" ? ["--repair", sandboxId] : [];

  child = spawn(process.execPath, ["--import", preload, "--import", "tsx", "src/agent-smoke.ts", ...args], {
    cwd: runnerDirectory,
    env: {
      ...process.env, GEMINI_API_KEY: "unused-test-key", GEMINI_MODEL: "gemini-3.5-flash-lite",
      REKILN_RUN_DIRECTORY: runDirectory,
      REKILN_TEST_API_URL: `http://127.0.0.1:${address.port}`,
      REKILN_TEST_PAUSE: scenario.stage ?? "",
      REKILN_TEST_RUN_MODE: mode,
      REKILN_TEST_MODEL_MODE: scenario.stage === "model" ? "hang" : "success",
      REKILN_TEST_LEGACY_TOOL: scenario.legacyTool ? "1" : "0",
    },
    stdio: ["ignore", "pipe", "pipe", "ipc"],
  });
  let stdout = "";
  let stderr = "";
  child.stdout?.on("data", (chunk) => { stdout += chunk; });
  child.stderr?.on("data", (chunk) => { stderr += chunk; });
  child.on("message", (message) => {
    if (typeof message === "object" && message !== null && "type" in message && typeof message.type === "string") {
      record(message as HarnessEvent);
    }
  });
  exited = new Promise((resolve, reject) => {
    child!.once("error", reject);
    child!.once("close", (code, exitSignal) => resolve({ code, signal: exitSignal }));
  });

  if (scenario.stage) {
    const stage = scenario.stage === "model" ? "model-started" :
      scenario.stage === "publication" ? "checkpoint-published" : scenario.stage;
    await Promise.race([
      waitFor(stage),
      exited.then(() => { throw new Error(`Runner exited before ${stage}:\n${stdout}\n${stderr}`); }),
    ]);
    assert.equal(child.kill(signal), true);
    if (scenario.repeatDuringCleanup) {
      await Promise.race([
        waitFor("cleanup"),
        exited.then(() => { throw new Error(`Runner exited before repeated shutdown:\n${stderr}`); }),
      ]);
      assert.equal(child.kill("SIGINT"), true);
    }
  }
  const result = await exited;
  return { ...result, stdout, stderr, requests, events, runDirectory, sourceSessionFile, baselineBytes };
}
