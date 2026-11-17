import { spawn } from "node:child_process";
import { open, type FileHandle } from "node:fs/promises";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

import type { AgentCheckpoint } from "./agent-checkpoint.js";
import { loadAgentCheckpoint } from "./checkpoint-reference.js";
import { waitForRunner } from "./wait-for-runner.js";

export interface GeminiCandidate {
  checkpoint: AgentCheckpoint;
  outputDirectory: string;
  stdoutLog: string;
  stderrLog: string;
}

export async function generateGeminiCandidate(
  baselineReferencePath: string,
  outputDirectory: string,
  strategy: string,
  signal?: AbortSignal,
): Promise<GeminiCandidate> {
  signal?.throwIfAborted();
  if (!process.env.GEMINI_API_KEY) {
    throw new Error("Set GEMINI_API_KEY before generating candidates");
  }
  if (!strategy.trim()) {
    throw new Error("Candidate strategy must not be empty");
  }

  const baselinePath = resolve(baselineReferencePath);
  const baseline = await loadAgentCheckpoint(baselinePath);
  const directory = resolve(outputDirectory);
  const runnerDirectory = fileURLToPath(new URL("../", import.meta.url));
  const runnerFile = fileURLToPath(new URL("./agent-smoke.ts", import.meta.url));

  const stdoutLog = `${directory}.stdout.log`;
  const stderrLog = `${directory}.stderr.log`;
  const handles: FileHandle[] = [];
  const failures: unknown[] = [];
  let candidate: GeminiCandidate | undefined;

  try {
    signal?.throwIfAborted();
    // The output directory must be new; its parent must already exist.
    const stdout = await open(stdoutLog, "wx", 0o600);
    handles.push(stdout);
    const stderr = await open(stderrLog, "wx", 0o600);
    handles.push(stderr);

    const prompt = [
      "Repair /workspace/add.c.",
      "add(a, b) must return a + b whenever the sum fits in int.",
      "Modify only add.c.",
      "Inspect the implementation before editing.",
      "Compile with warnings enabled and run relevant checks.",
      "Independent verification will evaluate the saved result.",
      `Strategy: ${strategy}`,
    ].join("\n");

    signal?.throwIfAborted();
    const child = spawn(
      process.execPath,
      [
        "--import", "tsx",
        runnerFile,
        "--resume", baselinePath,
        "--prompt", prompt,
      ],
      {
        cwd: runnerDirectory,
        env: {
          ...process.env,
          AGENTBOX_RUN_DIRECTORY: directory,
        },
        stdio: ["ignore", stdout.fd, stderr.fd],
        shell: false,
      },
    );
    await waitForRunner(child, signal);

    // A file left behind by a failed run is never accepted.
    const checkpoint = await loadAgentCheckpoint(join(directory, "checkpoint.json"));
    signal?.throwIfAborted();
    if (
      checkpoint.sessionId === baseline.sessionId ||
      checkpoint.sessionFile === baseline.sessionFile ||
      checkpoint.sourceSandboxId === baseline.sourceSandboxId
    ) {
      throw new Error("Candidate did not use an independent branch");
    }

    candidate = { checkpoint, outputDirectory: directory, stdoutLog, stderrLog };
  } catch (error) {
    failures.push(error);
  } finally {
    const results = await Promise.allSettled(handles.map((handle) => handle.close()));
    for (const result of results) {
      if (result.status === "rejected") failures.push(result.reason);
    }
  }

  if (failures.length > 0) {
    throw new AggregateError(failures,
      `Gemini candidate generation failed; inspect ${stdoutLog} and ${stderrLog}`);
  }
  signal?.throwIfAborted();
  if (!candidate) throw new Error("Candidate checkpoint was not produced");
  return candidate;
}
