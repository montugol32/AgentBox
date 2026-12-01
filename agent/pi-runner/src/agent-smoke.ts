import { mkdir, mkdtemp, rename, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

import {
  createAgentSession,
  createExtensionRuntime,
  ModelRuntime,
  type ResourceLoader,
  SessionManager,
  SettingsManager,
} from "@earendil-works/pi-coding-agent";

import {
  RekilnClient,
  type ExecResult,
} from "./rekiln-client.js";
import { createExecTool, execToolNameForSession, type ExecToolName } from "./rekiln-tool.js";
import { configuredRunDirectory } from "./runner-config.js";
import { captureAgentCheckpoint } from "./agent-checkpoint.js";
import { loadAgentCheckpoint } from "./checkpoint-reference.js";
import { restoreAgentCheckpoint } from "./agent-restore.js";
import { createRunnerShutdown } from "./runner-shutdown.js";

const args = process.argv.slice(2);
const repairMode = args[0] === "--repair";
const resumeMode = args[0] === "--resume";
const taskPrompt = resumeMode && args[2] === "--prompt"
  ? args[3]
  : undefined;
const taskMode = resumeMode && taskPrompt !== undefined;

const validArgs = repairMode
  ? args.length === 2 && /^[a-f0-9]{64}$/.test(args[1] ?? "")
  : resumeMode
    ? (args[1]?.trim().length ?? 0) > 0 &&
      (
        args.length === 2 ||
        (
          args.length === 4 &&
          args[2] === "--prompt" &&
          (taskPrompt?.trim().length ?? 0) > 0
        )
      )
    : args.length === 0;

if (!validArgs) {
  throw new Error(
    "Usage: agent-smoke.ts [--repair <sandbox-id> | --resume <checkpoint.json> [--prompt <task>]]",
  );
}

const suppliedSandboxId = repairMode ? args[1] : undefined;
const resumeCheckpoint = resumeMode
  ? await loadAgentCheckpoint(args[1]!)
  : undefined;

const apiKey = process.env.GEMINI_API_KEY;
if (!apiKey) {
  throw new Error("Set GEMINI_API_KEY before running");
}

const modelId = process.env.GEMINI_MODEL ?? "gemini-3.1-flash-lite";
const agentDir = await mkdtemp(join(tmpdir(), "rekiln-pi-"));
const shutdown = createRunnerShutdown();

try {
  const artifactsDirectory = fileURLToPath(
    new URL("../../../artifacts/", import.meta.url),
  );
  await mkdir(artifactsDirectory, { recursive: true });

  const configuredDirectory = configuredRunDirectory();
  let runDirectory: string;

  if (configuredDirectory !== undefined) {
    if (!configuredDirectory.trim()) {
      throw new Error("REKILN_RUN_DIRECTORY must not be empty");
    }

    runDirectory = resolve(configuredDirectory);

    // Require a fresh directory; its parent must already exist.
    await mkdir(runDirectory, { mode: 0o700 });
  } else {
    runDirectory = await mkdtemp(
      join(artifactsDirectory, "agent-run-"),
    );
  }
  console.log("Run artifacts:", runDirectory);

  const modelRuntime = await ModelRuntime.create({
    authPath: join(agentDir, "auth.json"),
    modelsPath: join(agentDir, "models.json"),
  });

  await modelRuntime.setRuntimeApiKey("google", apiKey);

  const model = modelRuntime.getModel("google", modelId);
  if (!model) {
    throw new Error(`Model missing from Pi catalog: google/${modelId}`);
  }

  let execToolName: ExecToolName = "rekiln_exec";
  // Explicit resources: no discovered extensions, skills, or context files.
  const resourceLoader: ResourceLoader = {
    getExtensions: () => ({
      extensions: [],
      errors: [],
      runtime: createExtensionRuntime(),
    }),
    getSkills: () => ({ skills: [], diagnostics: [] }),
    getPrompts: () => ({ prompts: [], diagnostics: [] }),
    getThemes: () => ({ themes: [], diagnostics: [] }),
    getAgentsFiles: () => ({ agentsFiles: [] }),
    getSystemPrompt: () =>
      `Use ${execToolName} to perform the requested sandbox command. ` +
      "Report the observed result briefly.",
    getSystemPromptSource: () => undefined,
    getAppendSystemPrompt: () => [],
    getAppendSystemPromptSources: () => [],
    extendResources: () => {},
    reload: async () => {},
  };

  shutdown.signal.throwIfAborted();
  const client = new RekilnClient();
  let sandboxId: string;
  let restoredManager: SessionManager | undefined;

  if (resumeCheckpoint) {
    const restored = await restoreAgentCheckpoint(
      client,
      resumeCheckpoint,
      agentDir,
    );
    sandboxId = restored.sandboxId;
    restoredManager = restored.sessionManager;
  } else {
    sandboxId = suppliedSandboxId ?? await client.create();
  }

  console.log(
    resumeMode
      ? "Restored sandbox:"
      : repairMode
        ? "Repairing supplied sandbox:"
        : "Created:",
    sandboxId,
    );
  try {
    // If shutdown arrived during allocation, retain its ID for cleanup.
    shutdown.signal.throwIfAborted();
    const observed: ExecResult[] = [];
    execToolName = execToolNameForSession(restoredManager);

    const tool = createExecTool(client, sandboxId, (result) => {
      observed.push(result);
      console.log("Observed tool result:", result);
    },
    (repairMode || taskMode) ? 12 : 3,
    execToolName,
    );

    const { session } = await createAgentSession({
      cwd: agentDir,
      agentDir,
      model,
      modelRuntime,
      thinkingLevel: "low",
      resourceLoader,
      tools: [execToolName],
      customTools: [tool],
      sessionManager: restoredManager ?? SessionManager.create(
        agentDir,
        join(runDirectory, "sessions"),
      ),
      settingsManager: SettingsManager.inMemory({
        retry: {
            enabled: true,
            maxRetries: 2,
            baseDelayMs: 2000,
            maxAgentDelayMs: 10000,
        },
        compaction: { enabled: false },
        }),
    });

    let timedOut = false;

    const runTimeoutMs = (repairMode || taskMode) ? 240_000 : 90_000;

    const timer = setTimeout(() => {
      timedOut = true;
      void session.abort();
    }, runTimeoutMs);

    const abortSession = () => {
      void session.abort().catch((error: unknown) => {
        console.error("Could not abort agent session:", error);
      });
    };
    shutdown.signal.addEventListener("abort", abortSession, { once: true });

    try {
      shutdown.signal.throwIfAborted();
      const activeTools = session.getActiveToolNames();
      if (
        activeTools.length !== 1 ||
        activeTools[0] !== execToolName
      ) {
        throw new Error(`Unexpected active tools: ${activeTools}`);
      }

      console.log("Active tools:", activeTools);

      session.subscribe((event) => {
        if (
            event.type === "message_end" &&
            event.message.role === "assistant"
        ) {
            console.log("Model turn ended:", event.message.stopReason);

            if (event.message.errorMessage) {
            console.error("Model error:", event.message.errorMessage);
            }
        }
        });

      shutdown.signal.throwIfAborted();
      await session.prompt(
        taskMode
          ? [
              "The workspace and conversation were restored into a fresh sandbox.",
              "Inspect relevant files before making changes.",
              `Use only ${execToolName} for workspace operations.`,
              "You have at most 12 executions.",
              "Run checks relevant to your changes.",
              "Report what changed and the checks you actually observed.",
              "Task:",
              taskPrompt,
            ].join("\n")
          : resumeMode
          ? (
              "The workspace and conversation were restored into a fresh sandbox. " +
              `Call ${execToolName} exactly once with argv ` +
              '["sh","-c","echo hello-from-resumed-agent; exit 0"]. ' +
              "Then report the observed stdout and exit code."
            )
          : repairMode
            ? [
                "Repair /workspace/add.c.",
                "Its add(int a, int b) function must return a + b",
                "for inputs whose sum fits in int.",
                "Inspect the files and reproduce the failure before editing.",

                'Pass commands as separate argv entries: ["ls", "/workspace"], ' +
                'never ["ls /workspace"].',

                "Modify only add.c. Do not modify verifier.c or other files.",
                "Compile add.c with verifier.c using cc and run the tests.",
                `Use only ${execToolName}. You have at most 12 executions.`,
                "Finish with a brief explanation of your change.",
                "An independent verifier will evaluate your candidate afterward.",
                "Minimize tool calls by combining related commands with sh -c.",
                "Read the implementation and verifier and run the existing test together.",
                "After editing, compile and test in one command using &&.",
            ].join(" ")
            : (
                `Call ${execToolName} exactly once with argv ` +
                '["sh","-c","echo hello-from-gemini; exit 7"]. ' +
                "Then report stdout and the exit code."
            ),
        );

      shutdown.signal.throwIfAborted();

      if (timedOut) {
        throw new Error(
            `Agent run exceeded ${runTimeoutMs / 1000} seconds`,
        );
        }

      const lastAssistant = [...session.messages]
        .reverse()
        .find((message) => message.role === "assistant");

        if (!lastAssistant || lastAssistant.stopReason !== "stop") {
        throw new Error(
            "Agent did not complete normally: " +
            JSON.stringify({
            stopReason: lastAssistant?.stopReason,
            error: lastAssistant?.errorMessage,
            }),
        );
        }

      if (repairMode || taskMode) {
        if (observed.length === 0) {
            throw new Error("Agent finished without executing a tool");
        }
      } else {
        const expectedStdout = resumeMode
          ? "hello-from-resumed-agent\n"
          : "hello-from-gemini\n";
        const expectedExitCode = resumeMode ? 0 : 7;

        if (
          observed.length !== 1 ||
          observed[0].stdout !== expectedStdout ||
          observed[0].exit_code !== expectedExitCode
        ) {
          throw new Error(`Unexpected tool results: ${JSON.stringify(observed)}`);
        }
      }

      // Model execution is finished. Its timer must not interrupt capture.
      clearTimeout(timer);

      shutdown.signal.throwIfAborted();
      const pairedCheckpoint = await captureAgentCheckpoint(
        client,
        sandboxId,
        session,
      );
      shutdown.signal.throwIfAborted();

      const referencePath = join(runDirectory, "checkpoint.json");
      const temporaryPath = join(runDirectory, ".checkpoint.json.tmp");

      await writeFile(
        temporaryPath,
        JSON.stringify(pairedCheckpoint, null, 2) + "\n",
        { flag: "wx", mode: 0o600 },
      );
      await rename(temporaryPath, referencePath);
      shutdown.signal.throwIfAborted();

      console.log("Paired checkpoint:", referencePath);
      console.log(session.getLastAssistantText());
      console.log(
        taskMode
          ? "Agent continuation completed; task outcome awaits independent verification"
          : repairMode
            ? "Agent finished; candidate awaits independent verification"
            : resumeMode
              ? "PASS: restored agent executed through Rekiln"
              : "PASS: Gemini executed through Rekiln",
        );
    } finally {
      clearTimeout(timer);
      shutdown.signal.removeEventListener("abort", abortSession);
      await session.abort();
      session.dispose();
    }
  } finally {
    if (!repairMode) {
            await client.remove(sandboxId);
            console.log("Sandbox cleanup completed");
        }
    }
} finally {
  try {
    await rm(agentDir, { recursive: true, force: true });
  } finally {
    shutdown.dispose();
  }
}

// A shutdown received during checkpoint publication or cleanup must also
// produce a failed child exit, even when a checkpoint file already exists.
shutdown.signal.throwIfAborted();
