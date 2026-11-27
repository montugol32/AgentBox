# Demos and experiments

[Project overview](../README.md)

Commands assume the repository root unless a different working directory is shown.

## Local concurrency smoke test

A smoke test is a quick check that a basic workflow works with the main
components connected. This demo exercises the Python client, Go HTTP API,
and real Docker containers without calling Gemini.

Start the server with one execution slot:

```bash
AGENTBOX_MAX_EXECUTIONS=1 go run ./cmd/agentbox-server
```

In another terminal, run:

```bash
python3 examples/concurrency_demo.py
```

Stop the server, restart it with two execution slots, and run the demo again:

```bash
AGENTBOX_MAX_EXECUTIONS=2 go run ./cmd/agentbox-server
```

The demo submits one command to each of two sandboxes concurrently. Each
command writes a sandbox-specific marker to the same workspace path,
sleeps for two seconds, and reads the marker back. The demo checks exit
codes, file separation, and cleanup. Elapsed time is printed for comparison
rather than asserted against a machine-dependent threshold.

Observed locally on 2026-10-27, with one run per configuration:

| Measurement | One execution slot | Two execution slots |
|---|---|---|
| Execution phase elapsed time | 4.38 s | 2.17 s |
| Capacity wait, per request | 0 / 2,282 ms | 0 / 0 ms |
| Runtime, per command | 2,282 / 2,089 ms | 2,156 / 2,162 ms |
| Sandbox gate wait, per request | 0 / 0 ms | 0 / 0 ms |
| File separation and cleanup | Passed | Passed |

With one slot, the second request's capacity wait matched the first
command's runtime. With two slots, both commands ran without measurable
capacity waiting. Per-command runtime stayed similar.

Server execution logs separate `sandbox_wait_ms`, `capacity_wait_ms`, and
`runtime_ms`. Runtime measures the entire `Execute` call, including Docker
operations and error cleanup. These timing logs cover requests that reach
`Execute`; requests canceled while waiting do not emit this timing line.

The elapsed measurement excludes sandbox creation and removal. These
results are a local smoke measurement using two sleeping commands, not a
general throughput or CPU workload benchmark.

## Allocation benchmark

With the server running, execute:

```bash
python3 examples/allocation_benchmark.py
```

For a cold baseline, start the server with `AGENTBOX_WARM_POOL_SIZE=0`.
Restart it with `AGENTBOX_WARM_POOL_SIZE=2` and repeat the benchmark to
observe warm hits and cold fallbacks.

Each run makes ten sequential allocation requests. Timing covers the
client-observed allocation HTTP round trip, excluding the later readiness
probe and deletion. Responses are classified by their allocation-source
header, not by server configuration. The benchmark checks readiness and
removes each allocated sandbox.

After all ten iterations and their cleanup succeed, a unique
`artifacts/allocation-*/report.json` records raw samples, per-source counts
and statistics, and the UTC recording time. An empty sample group has null
statistics. The following earlier console measurements predate report
saving:

| Run | Allocation source | Samples | Minimum | Median | Maximum |
|---|---|---|---|---|---|
| Pool disabled | Cold | 10 | 309.07 ms | 369.30 ms | 719.74 ms |
| Pool size 2 | Warm | 7 | 2.03 ms | 2.40 ms | 6.51 ms |
| Pool size 2 | Cold fallback | 3 | 430.52 ms | 440.16 ms | 509.01 ms |

In these local runs, prewarming reduced latency when ready inventory was
available. Three pool-enabled requests still fell back to cold allocation.
These small samples do not establish stable tail latency or general
throughput. Cold allocation uses an already-built local image; image
download and build time are excluded.

## Candidate evaluation demo

With the Go server running, use `npm run paired:smoke` from
`agent/pi-runner` to create a baseline reference. Its printed artifact
directory contains `checkpoint.json`. Run `npm run candidate:demo --`
followed by the path to that reference.

The demo creates two independent workspace and conversation branches from
the same baseline. Scripted candidate A writes `version-2`; candidate B
writes `version-3`. Each candidate is checkpointed and verified in a separate
fresh sandbox by the same fixed check: `/workspace/demo.txt` must contain
exactly `version-3` followed by a newline, with exit code zero, empty stderr,
and no truncated output. No Gemini call is made by this demo.

Selection chooses the first passing candidate in input order. This is a
correctness check for this file-editing task, not a ranking of solution
quality or a general code verifier. Incorrect content is a rejected
candidate; infrastructure and cleanup errors abort the experiment.

After cleanup succeeds, the demo saves per-candidate paired references,
`selected-checkpoint.json`, and `report.json` under a unique
`artifacts/candidate-experiment-*` directory. Checkpoints and conversation
branches remain available after all candidate and verification containers
are removed. The selected reference can be passed to the runner's
`--resume` mode or `npm run verify:continuation --` for another independent
check. API keys are needed only when resuming model execution.

Run `npm run check` and `npm test` from `agent/pi-runner` for TypeScript
validation and automated tests. Tests cover verifier rejection criteria,
ties, no passing candidates, independent snapshot verification, partial
failures, and cleanup error preservation.

## C repair branching demo

With the Go server running from the project root, run:

```bash
cd agent/pi-runner
npm run check
npm test
npm run c-candidate:demo
```

This demo creates its own broken `add.c` baseline and verifies that it
compiles but fails the trusted tests. It then creates separate paired
workspace/conversation branches. Scripted candidate A multiplies the inputs;
candidate B adds them. Both saved candidates are compiled in fresh
verification containers with the same host-controlled ten-case C harness,
installed under `/tmp` outside the restored workspace. Existing workspace
test files and binaries are not used for this check.

The harness covers positive, negative, zero, and integer-boundary inputs
whose sums fit in `int`. Compilation failure or failed tests reject a
candidate. Infrastructure or cleanup failure aborts the experiment. Candidate
B must pass all ten cases before the demo publishes its success report.
This checks the sample task and does not prove correctness for every C
implementation or provide tamper-proof grading of adversarial programs.

Artifacts under `artifacts/c-repair-experiment-*` include `before.c`, the
trusted harness, per-candidate source files and unified patches, paired
checkpoint references, `selected.patch`, `selected-checkpoint.json`, and
`report.json`. The report includes baseline and candidate compile/test
outputs, the verifier's SHA-256, selection policy, and cleanup status.
Containers are removed while checkpoints and session artifacts remain.

This experiment makes no model requests: candidate generation is scripted.
The selected reference can later be resumed by the Pi runner. The separate
`verify:continuation` command checks `demo.txt` and is not the C verifier.

## Gemini repair experiment

Start the Go server, then create a broken C baseline:

```bash
npm --prefix agent/pi-runner run c-candidate:demo
```

The demo prints an artifact directory containing
`baseline-checkpoint.json`.

Enter your Gemini key locally:

```bash
read -rsp "Gemini API key: " GEMINI_API_KEY
echo
export GEMINI_API_KEY
export GEMINI_MODEL="gemini-3.5-flash-lite"
```

Set the baseline path to the actual file from your run:

```bash
read -rp "Baseline checkpoint path: " BASELINE_REFERENCE

npm --prefix agent/pi-runner run gemini-candidate:demo -- \
  "$BASELINE_REFERENCE"
```

The experiment generates two Gemini candidates sequentially from the
same baseline. Each candidate is checked in a fresh verification
container. Selection chooses the first passing candidate in input order,
rather than ranking passing repairs.

A successful run prints paths to `report.json` and
`selected-checkpoint.json`. To export the source files and patches:

```bash
read -rp "Verified report path: " VERIFIED_REPORT
python3 examples/export_gemini_artifacts.py "$VERIFIED_REPORT"
```

The export contains the original source, candidate sources and patches,
selected source and patch, verification report, and a manifest.

The exporter requires local checkpoint archives. The selected checkpoint
reference also depends on local checkpoint and session artifacts; the
export is not a standalone resumable environment.

## Why independent verification?

The Python repair demo and TypeScript C experiments decide whether a repair
passed by compiling the candidate and running a host-controlled verifier.
The agent's explanation does not determine success. The Python demo also
rejects changes to the verifier in the agent's sandbox.

The Python demo copies the candidate source and original verifier into a
fresh container. TypeScript C experiments restore the candidate workspace
into a fresh container and install the trusted harness under `/tmp`. Both
compile a new verification binary instead of relying on the agent's binaries
or workspace test results.

The Python demo checks three cases; the TypeScript C harness checks ten,
including negative, zero, and integer-boundary inputs whose sums fit in `int`.
Passing these cases shows that the candidate satisfies those checks. It does
not prove general correctness or provide tamper-proof grading of adversarial
programs.
