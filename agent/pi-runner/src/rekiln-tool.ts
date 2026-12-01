import { defineTool, type SessionManager } from "@earendil-works/pi-coding-agent";
import { Type } from "typebox";
import {
  RekilnClient,
  type ExecResult,
} from "./rekiln-client.js";

export type ExecToolName = "rekiln_exec" | "agentbox_exec";

// Keep a restored conversation's historical tool contract without rewriting
// its messages. New conversations use the Rekiln name.
export function execToolNameForSession(
  manager?: Pick<SessionManager, "getBranch">,
): ExecToolName {
  const legacy = manager?.getBranch().some((entry) => {
    if (entry.type !== "message") return false;
    const message = entry.message;
    if (message.role === "toolResult") return message.toolName === "agentbox_exec";
    return message.role === "assistant" && message.content.some(
      (part) => part.type === "toolCall" && part.name === "agentbox_exec",
    );
  });
  return legacy ? "agentbox_exec" : "rekiln_exec";
}

export function createExecTool(
  client: RekilnClient,
  sandboxId: string,
  onResult: (result: ExecResult) => void,
  maxExecutions = 3,
  toolName: ExecToolName = "rekiln_exec",
) {
  let executions = 0;

  return defineTool({
    name: toolName,
    label: "Execute inside Rekiln",
    description:
        "Execute a program inside the Rekiln sandbox. " +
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
