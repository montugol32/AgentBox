import { access } from "node:fs/promises";
import { SessionManager } from "@earendil-works/pi-coding-agent";

import type { AgentCheckpoint } from "./agent-checkpoint.js";
import { AgentBoxClient } from "./agentbox-client.js";

export interface RestoredAgentCheckpoint {
  sandboxId: string;
  sessionManager: SessionManager;
}

// Only use checkpoint references produced by trusted local orchestration.
export async function restoreAgentCheckpoint(
  client: AgentBoxClient,
  checkpoint: AgentCheckpoint,
  cwd = process.cwd(),
): Promise<RestoredAgentCheckpoint> {
  if (
    checkpoint.schemaVersion !== 1 ||
    !/^[a-f0-9]{64}$/.test(checkpoint.workspaceCheckpointId)
  ) {
    throw new Error("Unsupported agent checkpoint reference");
  }

  // Opening a missing session must not silently become a new conversation.
  await access(checkpoint.sessionFile);

  // The original temporary working directory may no longer exist.
  const manager = SessionManager.open(
    checkpoint.sessionFile,
    undefined,
    cwd,
  );

  if (manager.getSessionId() !== checkpoint.sessionId) {
    throw new Error("Checkpoint session ID does not match the transcript");
  }

  if (!manager.getEntry(checkpoint.leafId)) {
    throw new Error("Checkpoint conversation position is missing");
  }

  // Branch before allocating a container. This changes this manager to the
  // new branch while leaving the source conversation file unchanged.
  const branchFile = manager.createBranchedSession(checkpoint.leafId);
  if (!branchFile) {
    throw new Error("Restored conversation branch was not persisted");
  }

  if (manager.getLeafId() !== checkpoint.leafId) {
    throw new Error("Restored conversation position does not match checkpoint");
  }

  const sandboxId = await client.restore(checkpoint.workspaceCheckpointId);

  return {
    sandboxId,
    sessionManager: manager,
  };
}
