import { defineTool } from "@earendil-works/pi-coding-agent";
import { Type } from "typebox";
import {
  AgentBoxClient,
  type ExecResult,
} from "./agentbox-client.js";

export function createExecTool(
  client: AgentBoxClient,
  sandboxId: string,
  onResult: (result: ExecResult) => void,
  maxExecutions = 3,
) {
  let executions = 0;

  return defineTool({
    name: "agentbox_exec",
    label: "Execute inside AgentBox",
    description:
        "Execute a program inside the AgentBox sandbox. " +
        "argv[0] is ONLY the executable; subsequent entries are its arguments. " +
        'Correct: ["ls", "-F", "/workspace"]. ' +
        'Incorrect: ["ls -F /workspace"]. ' +
        'For shell syntax use ["sh", "-c", "your shell command"]. ' +
        "A nonzero exit_code means the command failed; inspect its output.",
    parameters: Type.Object({
    argv: Type.Array(Type.String(), {
        minItems: 1,
        maxItems: 64,
        description:
        'Executable and separate arguments, e.g. ["cat", "/workspace/add.c"]. ' +
        "Do not combine the executable and its arguments into one string.",
    }),
    }),

    execute: async (_toolCallId, params, signal) => {
      signal?.throwIfAborted();

      if (++executions > maxExecutions) {
        throw new Error("Agent execution budget exhausted");
      }

      const result = await client.execute(sandboxId, params.argv , signal);
      onResult(result);

      // Keep model-facing output small.
      const output = {
        ...result,
        stdout: result.stdout.slice(0, 4000),
        stderr: result.stderr.slice(0, 4000),
        stdout_truncated:
          result.stdout_truncated || result.stdout.length > 4000,
        stderr_truncated:
          result.stderr_truncated || result.stderr.length > 4000,
      };

      return {
        content: [{
          type: "text",
          text: JSON.stringify(output),
        }],
        details: {
          exitCode: result.exit_code,
        },
      };
    },
  });
}