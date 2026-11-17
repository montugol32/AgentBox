import {
  AgentBoxClient,
  AgentBoxHttpError,
} from "./agentbox-client.js";

const client = new AgentBoxClient();
const id = await client.create();

console.log("Created:", id);

try {
  // Confirm the sandbox is ready before starting the experiment.
  const ready = await client.execute(id, ["true"]);
  if (ready.exit_code !== 0) {
    throw new Error("Sandbox readiness command failed");
  }

  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), 1000);

  let canceled = false;

  try {
    await client.execute(
      id,
      ["sleep", "30"],
      controller.signal,
    );
  } catch (error) {
    const isAbortError =
      error instanceof Error && error.name === "AbortError";

    if (
      !controller.signal.aborted ||
      (error !== controller.signal.reason && !isAbortError)
    ) {
      throw error;
    }

    canceled = true;
    console.log("Client request canceled");
  } finally {
    clearTimeout(timer);
  }

  if (!canceled) {
    throw new Error("Expected execution to be canceled");
  }

  // This probe waits behind the server's operation gate.
  // After execution cleanup, the sandbox should be absent.
  let retired = false;

  try {
    await client.execute(id, ["true"]);
  } catch (error) {
    if (error instanceof AgentBoxHttpError && error.status === 404) {
      retired = true;
    } else {
      throw error;
    }
  }

  if (!retired) {
    throw new Error("Canceled execution left the sandbox accessible");
  }

  console.log("Server confirmed sandbox is absent");
} finally {
  // Independent cleanup: do not reuse the canceled signal.
  await client.remove(id);
}

console.log("PASS: HTTP cancellation triggers sandbox cleanup");