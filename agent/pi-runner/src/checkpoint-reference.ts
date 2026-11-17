import { readFile } from "node:fs/promises";
import { isAbsolute } from "node:path";

import type { AgentCheckpoint } from "./agent-checkpoint.js";

export function parseAgentCheckpoint(value: unknown): AgentCheckpoint {
  if (typeof value !== "object" || value === null) {
    throw new Error("Checkpoint reference must be an object");
  }

  const record = value as Record<string, unknown>;

  if (record.schemaVersion !== 1) {
    throw new Error("Unsupported checkpoint reference schema");
  }

  function requiredString(name: string): string {
    const field = record[name];
    if (typeof field !== "string" || field.trim().length === 0) {
      throw new Error(`Invalid checkpoint reference field: ${name}`);
    }
    return field;
  }

  const workspaceCheckpointId = requiredString("workspaceCheckpointId");
  const sourceSandboxId = requiredString("sourceSandboxId");
  const sessionId = requiredString("sessionId");
  const sessionFile = requiredString("sessionFile");
  const leafId = requiredString("leafId");
  const createdAt = requiredString("createdAt");

  if (!/^[a-f0-9]{64}$/.test(workspaceCheckpointId)) {
    throw new Error("Invalid workspace checkpoint ID");
  }

  if (!/^[a-f0-9]{64}$/.test(sourceSandboxId)) {
    throw new Error("Invalid source sandbox ID");
  }

  if (!isAbsolute(sessionFile)) {
    throw new Error("Checkpoint session file must use an absolute path");
  }

  if (!Number.isFinite(Date.parse(createdAt))) {
    throw new Error("Invalid checkpoint creation timestamp");
  }

  return {
    schemaVersion: 1,
    workspaceCheckpointId,
    sourceSandboxId,
    sessionId,
    sessionFile,
    leafId,
    createdAt,
  };
}

// References contain host paths; load files from trusted local orchestration.
export async function loadAgentCheckpoint(path: string): Promise<AgentCheckpoint> {
  const content = await readFile(path, "utf8");
  const value: unknown = JSON.parse(content);
  return parseAgentCheckpoint(value);
}
