import { join } from "node:path";

import { AgentBoxClient } from "./agentbox-client.js";
import { verifyCCandidate, type CVerification } from "./c-candidate-verifier.js";
import { generateGeminiCandidate, type GeminiCandidate } from "./gemini-candidate.js";

export interface GeminiOutcome {
  name: string;
  strategy: string;
  generation: GeminiCandidate;
  verification: CVerification;
}

export async function evaluateGeminiCandidates(
  client: AgentBoxClient,
  baselineReferencePath: string,
  directory: string,
  options: {
    generate?: typeof generateGeminiCandidate;
    onOutcome?: (outcome: GeminiOutcome) => void;
    signal?: AbortSignal;
  } = {},
): Promise<{ outcomes: GeminiOutcome[]; selected: GeminiOutcome | null }> {
  const signal = options.signal;
  signal?.throwIfAborted();
  const generate = options.generate ?? generateGeminiCandidate;
  const outcomes: GeminiOutcome[] = [];
  const strategies = [
    {
      name: "A",
      strategy: "Make the smallest correct change and check ordinary inputs.",
    },
    {
      name: "B",
      strategy: "Reason about negative, zero, and boundary inputs whose sums fit in int, then implement a simple correct fix.",
    },
  ];

  for (const candidate of strategies) {
    signal?.throwIfAborted();
    console.log("Generating candidate:", candidate.name);
    const generation = await generate(
      baselineReferencePath,
      join(directory, `candidate-${candidate.name}`),
      candidate.strategy,
      signal,
    );
    signal?.throwIfAborted();
    const verification = await verifyCCandidate(client, generation.checkpoint.workspaceCheckpointId, signal);
    signal?.throwIfAborted();
    const outcome = { ...candidate, generation, verification };
    outcomes.push(outcome);
    options.onOutcome?.(outcome);
    console.log(`Candidate ${candidate.name}:`, verification.passed ? "PASS" : "REJECTED");
  }

  signal?.throwIfAborted();
  return {
    outcomes,
    selected: outcomes.find((outcome) => outcome.verification.passed) ?? null,
  };
}
