import fs from "node:fs/promises";
import { syncBuiltinESMExports } from "node:module";
import { join } from "node:path";

// Loaded only by runner subprocess tests. All real network access is blocked
// except requests redirected to the parent's loopback fake Rekiln server.
const originalFetch = globalThis.fetch;
const pause = process.env.REKILN_TEST_PAUSE;
const runDirectory = process.env.REKILN_RUN_DIRECTORY;
const signals = [];
const signalWaiters = [];
export const notify = (message) => {
  const event = { ...message, pid: process.pid, runDirectory };
  if (process.connected) process.send?.(event);
  if (process.env.REKILN_TEST_EVENT_RELAY === "1") {
    void originalFetch(new URL("/__test/events", process.env.REKILN_TEST_API_URL), {
      method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(event),
    }).then((response) => response.text()).catch((error) => {
      console.error("Test event relay failed:", error);
    });
  }
};
export const waitForSignal = async () => {
  if (signals.length > 0) return;
  // A pending Promise alone does not keep Node alive while the test pauses
  // at a filesystem boundary. Keep the IPC channel referenced until delivery.
  process.channel?.ref();
  try {
    await new Promise((resolve) => signalWaiters.push(resolve));
  } finally {
    process.channel?.unref();
  }
};

for (const signal of ["SIGINT", "SIGTERM"]) {
  process.on(signal, () => {
    signals.push(signal);
    for (const resolve of signalWaiters.splice(0)) resolve();
    notify({ type: "signal-received", signal });
  });
}

// Pause at real I/O boundaries rather than relying on timing sleeps.
const originalMkdir = fs.mkdir.bind(fs);
fs.mkdir = async (...args) => {
  const result = await originalMkdir(...args);
  if (pause === "before-allocation" && args[0] === runDirectory) {
    notify({ type: "before-allocation" });
    await waitForSignal();
  }
  return result;
};
const originalRename = fs.rename.bind(fs);
fs.rename = async (...args) => {
  const result = await originalRename(...args);
  if (pause === "publication" && args[1] === join(runDirectory, "checkpoint.json")) {
    notify({ type: "checkpoint-published" });
    await waitForSignal();
  }
  return result;
};
const originalMkdtemp = fs.mkdtemp.bind(fs);
fs.mkdtemp = async (...args) => {
  const result = await originalMkdtemp(...args);
  if (String(args[0]).includes("rekiln-pi-")) notify({ type: "agent-directory", path: result });
  return result;
};
syncBuiltinESMExports();

let modelRequests = 0;
globalThis.fetch = (input, init) => {
  const url = new URL(input instanceof Request ? input.url : String(input));
  if (url.origin === "http://127.0.0.1:8080") {
    const redirected = new URL(url.pathname + url.search, process.env.REKILN_TEST_API_URL);
    let options = init;
    if (process.env.REKILN_TEST_EVENT_RELAY === "1") {
      const headers = new Headers(init?.headers ?? (input instanceof Request ? input.headers : undefined));
      headers.set("X-Rekiln-Test-Pid", String(process.pid));
      options = { ...init, headers };
    }
    return originalFetch(input instanceof Request ? new Request(redirected, input) : redirected, options);
  }

  if (url.origin !== "https://generativelanguage.googleapis.com" ||
      !url.pathname.includes("streamGenerateContent")) {
    throw new Error(`External network blocked in runner test: ${url.origin}`);
  }

  modelRequests++;
  notify({ type: "model-started" });
  if (process.env.REKILN_TEST_MODEL_MODE === "hang" ||
      (process.env.REKILN_TEST_MODEL_MODE === "hang-B" && runDirectory?.endsWith("candidate-B"))) {
    const signal = init?.signal ?? (input instanceof Request ? input.signal : undefined);
    if (!signal) throw new Error("Model request has no abort signal");
    return new Promise((_resolve, reject) => {
      const abort = () => {
        notify({ type: "model-aborted" });
        reject(signal.reason ?? new DOMException("Aborted", "AbortError"));
      };
      if (signal.aborted) abort();
      else signal.addEventListener("abort", abort, { once: true });
    });
  }

  const resumed = process.env.REKILN_TEST_RUN_MODE === "resume";
  const parts = modelRequests === 1
    ? [{ functionCall: {
        id: "runner-test-call", name: process.env.REKILN_TEST_LEGACY_TOOL === "1" ? "agentbox_exec" : "rekiln_exec",
        args: { argv: ["sh", "-c", resumed
          ? "echo hello-from-resumed-agent; exit 0"
          : "echo hello-from-gemini; exit 7"] },
      } }]
    : [{ text: "Observed the sandbox command result." }];
  const response = {
    candidates: [{ content: { role: "model", parts }, finishReason: "STOP" }],
    usageMetadata: { promptTokenCount: 10, candidatesTokenCount: 10, totalTokenCount: 20 },
  };
  return Promise.resolve(new Response(`data: ${JSON.stringify(response)}\n\n`, {
    headers: { "Content-Type": "text/event-stream" },
  }));
};

