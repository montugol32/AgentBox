import { RekilnClient } from "./rekiln-client.js";
import { checkBranchIsolation } from "./branch-isolation.js";
import { loadAgentCheckpoint } from "./checkpoint-reference.js";

const args = process.argv.slice(2);
if (args.length !== 1 || !args[0]?.trim()) {
  throw new Error("Usage: branch-smoke.ts <checkpoint.json>");
}

const checkpoint = await loadAgentCheckpoint(args[0]);
await checkBranchIsolation(new RekilnClient(), checkpoint);
console.log("PASS: independent workspace and conversation branches; cleanup completed");
