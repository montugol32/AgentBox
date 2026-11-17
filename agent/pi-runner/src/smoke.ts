import { AgentBoxClient } from "./agentbox-client.js";

const client = new AgentBoxClient();
const id = await client.create();

console.log("Created:", id);

try {
  const result = await client.execute(id, [
    "sh",
    "-c",
    "echo hello-from-typescript; echo example-error >&2; exit 7",
  ]);

  if (
    result.stdout !== "hello-from-typescript\n" ||
    result.stderr !== "example-error\n" ||
    result.exit_code !== 7
  ) {
    throw new Error(`Unexpected execution result: ${JSON.stringify(result)}`);
  }

  console.log(result);
  console.log("PASS: TypeScript client executes through AgentBox");
} finally {
  await client.remove(id);
  console.log("Sandbox cleanup completed");
}