import { access } from "node:fs/promises";
import type { AgentSession } from "@earendil-works/pi-coding-agent";

import { AgentBoxClient } from "./agentbox-client.js";

export interface AgentCheckpoint {
  schemaVersion: 1;
  workspaceCheckpointId: string;
  sourceSandboxId: string;
  sessionId: string;
  sessionFile: string;
  leafId: string;
  createdAt: string;
}

// The caller must prevent new prompts and workspace mutations until capture ends.
export async function captureAgentCheckpoint(
  client: AgentBoxClient,
  sandboxId: string,
  session: AgentSession,
): Promise<AgentCheckpoint> {
  if (!session.isIdle) {
    throw new Error("Cannot checkpoint an active agent session");
  }

  const manager = session.sessionManager;
  const sessionId = manager.getSessionId();
  const sessionFile = manager.getSessionFile();
  const leafId = manager.getLeafId();

  if (!sessionFile || !leafId) {
    throw new Error("Checkpoint requires a persistent, nonempty session");
  }

  // Ensure a session file exists before creating a workspace checkpoint.
  await access(sessionFile);

  const workspaceCheckpointId = await client.checkpoint(sandboxId);

  // Detect conversation changes while the HTTP request was in progress.
  if (
    !session.isIdle ||
    manager.getSessionId() !== sessionId ||
    manager.getSessionFile() !== sessionFile ||
    manager.getLeafId() !== leafId
  ) {
    throw new Error("Agent session changed during checkpoint capture");
  }

  return {
    schemaVersion: 1,
    workspaceCheckpointId,
    sourceSandboxId: sandboxId,
    sessionId,
    sessionFile,
    leafId,
    createdAt: new Date().toISOString(),
  };
}
