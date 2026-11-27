# AgentBox

AgentBox is a learning project for running AI agent commands inside
Docker containers through a Go HTTP API.

A TypeScript runner connects Gemini through Pi and exposes an
`agentbox_exec` tool. A Python demo asks the agent to repair broken C
code, then independently compiles and tests the candidate in a fresh
container.

## Architecture

The Go server owns Docker operations. The TypeScript runner connects
Pi and Gemini to the server through the `agentbox_exec` tool.

```mermaid
flowchart TD
    E[Experiment controller] --> R[Pi runner and Gemini]
    R --> T[agentbox_exec tool]
    T --> API[Go HTTP API]
    API --> D[Docker sandbox]
    API --> S[Workspace checkpoint store]

    E --> B[Restore baseline into separate candidate branches]
    B --> R
    E --> V[Trusted verifier in a fresh sandbox]
    V --> O[Verification results and selected checkpoint]
```

### Repair experiment

1. Create a broken C workspace and confirm that it fails the trusted tests.
2. Capture the workspace together with a saved agent conversation position.
3. Restore the same baseline into separate workspace and conversation branches.
4. Generate repair candidates using different instructions.
5. Capture each candidate and verify its saved workspace in a fresh container.
6. Select the first passing candidate in input order.
7. Publish results and references only after successful cleanup.

The Python repair demo provides a simpler repair-and-verification workflow.
The scripted C demo exercises branching and selection without model calls.

### Design decisions

- **Per-sandbox gate:** prevents execution, deletion, and checkpoint capture
  from overlapping on the same sandbox.
- **Global execution limit:** bounds concurrent commands across sandboxes.
- **Fresh verification container:** checks the saved candidate using a
  host-controlled harness rather than trusting the agent's claim.
- **Paired checkpoint:** associates workspace files with a conversation
  position so both can be restored into a separate branch.
- **Independent cleanup context:** allows container removal after the
  original request has been canceled.

Workspace checkpoints preserve files, not running process memory.
Verification covers the supplied test cases; it is not a proof of
correctness or tamper-proof grading.

## Current limitations

- Intended for trusted local development.
- The API has no authentication and listens on localhost.
- Concurrent executions are limited by `AGENTBOX_MAX_EXECUTIONS`
  (default: 2). Managed container capacity is separately limited by
  `AGENTBOX_MAX_SANDBOXES` (default: 10), under a single server's allocation
  authority. This is not a distributed limit across multiple servers or
  external Docker creators.
- Recovery handles stale created containers, not every orphan state.
- Docker containers share the host kernel.
- Passing the demo's tests does not prove correctness for every input.
- Checkpoints capture `/workspace` files only. They do not capture process
  memory, background processes, changes outside `/workspace`, or agent
  conversation history.
- Capture shares the sandbox gate with execution and deletion. Background
  processes inside the container can still modify files during export.
- Restore creates a fresh container using the currently configured image;
  checkpoints do not yet record an immutable image digest.
- Checkpoint retention and disk usage limits are not implemented.

## Prerequisites

- Go 1.25.6 or a compatible newer version.
- Node.js 24 and npm.
- Python 3.
- A running Docker Engine accessible to your user.
- A Gemini API key for the agent demos.

## Quick start

Install the TypeScript dependencies and run the automated checks:

```bash
npm --prefix agent/pi-runner ci
make check
```

These checks cover Go tests with the race detector, TypeScript type
checking, TypeScript tests, and Python artifact exporter tests. They do not
require Docker or a Gemini key. Python tests use the standard library and
the `patch` command to verify that exported patches reproduce candidate files.

With Docker running, build the sandbox image and start the server:

```bash
make image
make server
```

In another terminal, run the C repair branching demo:

```bash
make demo-c
```

This demo creates two scripted repair candidates from the same baseline,
checks each in a fresh container using a trusted verifier, and selects
the first passing candidate. It does not call Gemini.

## Continuous integration

GitHub Actions runs `make check` on pushes and pull requests.
Live Docker and Gemini demos are run separately.

## Run locally

Run these commands from the project root.

Build the sandbox image:

```bash
docker build -t agentbox-c:dev images/c
```

Install and check the TypeScript runner:

```bash
cd agent/pi-runner
npm ci
npm run check
cd ../..
```

Start the API server in one terminal:

```bash
go run ./cmd/agentbox-server
```

To change the execution limit, set it when starting the server:

```bash
AGENTBOX_MAX_EXECUTIONS=4 go run ./cmd/agentbox-server
```

The server reads this setting once at startup. An unset variable defaults
to two executions. Empty, zero, negative, or noninteger values cause startup
to fail before connecting to Docker.

Requests wait for their sandbox gate and then for an execution slot. The
ten-second execution deadline includes both waits and command execution.
Deletion uses the sandbox gate without acquiring an execution slot.

Enable the optional warm pool:

```bash
AGENTBOX_WARM_POOL_SIZE=2 go run -mod=vendor ./cmd/agentbox-server
```

`AGENTBOX_WARM_POOL_SIZE` defaults to `0` (disabled) and must be a
nonnegative integer. `AGENTBOX_MAX_SANDBOXES` defaults to `10` and must be a
positive integer. Startup rejects a warm-pool size larger than this setting
before initializing checkpoint storage or connecting to Docker. Equal values
are allowed, but leave no free space for restorations while all slots are
occupied by warm containers.

Initial warming completes before HTTP serving starts.
The worker subsequently checks missing capacity every second and prepares
fresh containers. Used containers are destroyed rather than returned to
the pool. An empty pool falls back to create-on-demand allocation;
acquisition errors return HTTP 503.

Signal cancellation covers startup recovery and initial warming. During
graceful shutdown, active HTTP handlers finish, the refill worker stops,
and the pool removes its remaining idle containers before the Docker client
closes. Containers already handed out are outside idle-pool cleanup.

### Total sandbox capacity

Configure the budget when starting the server:

```bash
AGENTBOX_MAX_SANDBOXES=10 AGENTBOX_WARM_POOL_SIZE=2 make server
```

Reservations cover container creation in progress, idle warm containers,
allocated sandboxes, and checkpoint restore targets. Taking a warm container
transfers its existing reservation. Executing commands and capturing a
checkpoint do not reserve another container slot.

When full, cold creation and restoration return HTTP 503 immediately without
issuing another Docker create request. Existing sandboxes can still execute
commands. Warm-pool refill pauses at the budget and retries on subsequent
worker passes; initial warming may therefore leave a partially filled pool.

Startup first performs stale-created recovery, then adopts all remaining
`agentbox.managed=true` containers, including stopped containers. If inventory
already exceeds the configured limit, the server starts so callers can delete
existing sandboxes, but admits no new containers until usage falls below the
limit. Run one AgentBox server per Docker daemon and avoid creating managed
containers outside it; admission is not coordinated across server processes.

A reservation is released only on confirmed deletion or a Docker not-found
response for its container. Failed removal keeps the reservation. Containers
deleted externally may continue to consume a reservation until an API
operation confirms their absence. A stopped container still counts until
removed. Graceful shutdown removes idle warm inventory; allocated sandboxes
remain caller-owned and are counted again at the next startup.

Docker creation errors with a known rejection release the pending slot.
After an uncertain error, such as a lost response, the runtime attempts to
find the container by its generated name and remove it using an independent
cleanup context. If the outcome remains uncertain, capacity stays reserved:
a not-found response at that moment cannot rule out a late creation.
Recovery can release the reservation when it removes that named container.
Otherwise, inspect Docker inventory and the logged name, ensure the failed
creation has settled, and restart to rebuild accounting from actual inventory.
This conservative behavior may reduce availability during Docker failures.

To exercise the limit without Gemini, first check existing inventory:

```bash
docker ps -a --filter label=agentbox.managed=true
```

With no existing managed containers, start a server with two slots and no
warm pool:

```bash
AGENTBOX_MAX_SANDBOXES=2 AGENTBOX_WARM_POOL_SIZE=0 make server
```

In another terminal:

```bash
python3 examples/capacity_demo.py 2
```

The argument is the expected number of free slots (1–32). If retaining
existing containers, set the server limit to their count plus two before
running this example. Keep the warm pool disabled and other callers idle
during the check. The demo fills the budget, checks creation and restore
rejection, executes in an existing sandbox, deletes one container, and
restores successfully into the freed slot. Its sandbox cleanup accepts
already-absent containers; its saved workspace checkpoint remains on disk.

### HTTP and agent demos

In another terminal, check the API without calling Gemini:

```bash
curl -fsS http://127.0.0.1:8080/healthz
python3 examples/http_demo.py
```

For the agent repair demo, enter your API key locally:

```bash
read -rsp "Gemini API key: " GEMINI_API_KEY
echo
export GEMINI_API_KEY
export GEMINI_MODEL="gemini-3.5-flash-lite"

python3 examples/code_fix_demo.py
```

The repair demo saves source files, a patch, agent logs, verification
results, and a success report under `artifacts/code-fix-*`.
A success report is written only after verification and cleanup succeed.

## Use AgentBox from your application

Start the server and build its sandbox image using the local setup above.
Your application calls `http://127.0.0.1:8080`; it does not need Pi, Gemini,
or an API key to execute commands. Containers have no network access and
run as a non-root user. This API is intended for trusted local callers and
has no authentication; keep it bound to localhost.

### Create, execute, and delete with curl

Run this block in Bash. Python 3 parses the creation response so `jq` is
not required. The subshell's exit trap attempts deletion even if execution
fails; its trap does not replace any traps in your parent shell.

```bash
(
  set -euo pipefail
  BASE_URL="http://127.0.0.1:8080"
  SANDBOX_ID=$(
    curl --max-time 30 -fsS -X POST "$BASE_URL/sandboxes" |
      python3 -c 'import json, sys; print(json.load(sys.stdin)["id"])'
  )

  cleanup() {
    local status
    status=$(curl --max-time 30 -sS -o /dev/null -w '%{http_code}' \
      -X DELETE "$BASE_URL/sandboxes/$SANDBOX_ID") || return
    case "$status" in
      204|404) ;;
      *) echo "Sandbox cleanup failed: HTTP $status" >&2; return 1 ;;
    esac
  }
  trap cleanup EXIT

  echo "Created: $SANDBOX_ID"
  curl --max-time 30 -fsS \
    -X POST "$BASE_URL/sandboxes/$SANDBOX_ID/exec" \
    -H 'Content-Type: application/json' \
    --data '{"argv":["printf","hello-from-curl\n"]}'
)
```

Creation returns **HTTP 201** with this JSON shape (`id` is a full
64-character lowercase hexadecimal container ID):

```json
{"id":"<sandbox-id>","status":"running"}
```

Execution returns **HTTP 200** with separate output streams and the command's
exit code:

```json
{
  "stdout": "hello-from-curl\n",
  "stderr": "",
  "exit_code": 0,
  "stdout_truncated": false,
  "stderr_truncated": false
}
```

Deletion returns **HTTP 204** with no body. **HTTP 404** means the sandbox
is already absent; applications can accept either status during cleanup.
Each application owns deletion of the sandboxes it creates, including
containers returned by checkpoint restoration.

### Python application example

Run the standalone standard-library example from the project root:

```bash
python3 examples/application_demo.py
```

See [application_demo.py](examples/application_demo.py) for the complete
create → execute → delete flow. It sends a successful command and a command
that exits with code 7, checks HTTP statuses, and uses `try/finally` to attempt
cleanup after execution errors. Cleanup accepts 204 and 404 and reports other
statuses as errors. Network failures also raise exceptions.

### Request rules and failures

Execution accepts one JSON object containing only `argv`, an array of 1–64
strings. Send the executable and each argument separately:

```json
{"argv":["ls","/workspace"]}
```

The executable must be nonempty, arguments must not contain NUL bytes, and
the request body is limited to 16 KiB. A shell is not invoked automatically;
use `["sh", "-c", "your shell command"]` when shell syntax is required.
Files persist between commands in the same sandbox. Use `/workspace` for
files that should be included in workspace checkpoints.

| HTTP status | Meaning and caller action |
| --- | --- |
| 200 | Execution completed. Inspect `exit_code` and both truncation flags. A nonzero command exit is still HTTP 200. |
| 400 | Invalid ID, JSON, or arguments, including oversized execution requests. Correct the request. |
| 404 | Sandbox or checkpoint is absent. Treat as success only when deleting. |
| 405 | Method is unsupported for that route. Check the method and path. |
| 413 | Workspace checkpoint export exceeds the size limit. Reduce workspace size. |
| 500 | Runtime, startup, checkpoint, or storage operation failed. Inspect server logs. |
| 503 | Container capacity is exhausted, or sandbox creation/warm-pool acquisition failed. Delete an owned sandbox to free capacity, or inspect Docker and server logs. Restoration also returns 503 when full. |
| 504 | An operation or its queue wait exceeded its deadline. Do not assume the command was never started. |

Error bodies are generally plain text, not execution-result JSON. Check the
HTTP status before decoding a success response.

The execution deadline is ten seconds, including the per-sandbox gate wait,
global execution-slot wait, and runtime execution. Creation and deletion use
15-second operation contexts; checkpoint restoration uses 30 seconds.
Runtime error cleanup may add time before an HTTP response is returned.
The examples allow 30 seconds for their create, execute, and delete requests;
allow more than 30 seconds when implementing checkpoint restoration.

An execution timeout or cancellation after the runtime begins execution
attempts to remove the entire sandbox. A timeout while waiting for a gate or
execution slot does not itself retire it. Validation errors and ordinary
nonzero command exits preserve the sandbox. Cleanup can fail, so always
attempt deletion using a fresh request even after an execution error.

Each output stream retains at most 1 MiB; check `stdout_truncated` and
`stderr_truncated` before treating output as complete. Client timeouts and
connection failures can leave the outcome uncertain. Do not blindly retry
creation or commands with side effects: the API has no idempotency keys.
`finally` and exit traps cover normal error handling, not forced process
termination or a lost creation response before the client learns the ID.

For checkpoint request formats and restoration behavior, see
[Workspace checkpoints and restoration](#workspace-checkpoints-and-restoration).

## Tests

Run all automated checks:

```bash
make check
```

Run the Python artifact exporter tests separately:

```bash
make check-python
```

The exporter tests use temporary checkpoint archives and reports. They
check source hashes, archive entry rejection, report consistency, exported
files, and patch application, including empty files and missing final
newlines. No existing artifacts are needed. The `patch` command must be
installed for patch application tests.

Run the Go tests with the race detector:

```bash
go test -mod=vendor -race ./...
```

These tests do not require a running Docker Engine or Gemini API key.
The demos above exercise the live services.

## Dependency patch

The vendored `github.com/moby/moby/client` v0.6.2 includes a local fix in
`vendor/github.com/moby/moby/client/container_copy.go`. In
`CopyFromContainer`, the HTTP error branch calls `ensureReaderClosed(resp)`
before returning. This closes rejected archive responses, including HTTP
404 and 500 responses. Successful archive streams remain open for the
caller to read and close.

Regression coverage is in `TestExportWorkspaceArchiveFailures`. Run the
tests with `-mod=vendor` to explicitly use the patched dependency.

Regenerating `vendor/` with `go mod vendor` overwrites this patch. Reapply
it unless the selected upstream version includes the fix, and rerun the
regression tests. Keep the vendored dependency licenses with the source.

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

## Workspace checkpoints and restoration

The Docker runtime's `ExportWorkspace` method captures `/workspace` as an
opaque tar archive after checking container ownership. Archive size is
limited to 10 MiB including tar metadata. Oversized, failed, or canceled
reads return no partial archive, and acquired response streams are closed.

Tests cover canonical container IDs, ownership rejection, size boundaries,
Docker errors, response metadata, read failures, and stream cancellation.

`checkpoint.ValidateArchive` checks archives without extracting them. It
requires a workspace directory root, canonical workspace-relative paths,
regular files or directories, valid payloads and termination, and no
duplicate or conflicting paths. Archives and declared file contents are
each limited to 10 MiB, with at most 1,000 entries. Links and special files
are rejected. Valid PAX and GNU long filenames are supported.

Validated archives are stored under `artifacts/checkpoints/`. Each checkpoint
ID is the SHA-256 hash of its archive bytes. Loading verifies the hash and
validates the archive again. Completed archives are published by renaming a
temporary file in the same directory.

Restoration creates a fresh container, normalizes file ownership to
65534:65534, and removes special permission bits. Directories use mode 0755;
regular files use 0644 plus their original executable bits.

| Endpoint | Result |
| --- | --- |
| `POST /sandboxes/{id}/checkpoints` | Save the workspace; return a checkpoint ID |
| `POST /checkpoints/{id}/restore` | Restore into a new running sandbox |

Checkpoint export shares the per-sandbox gate with execution and deletion.
The gate is released before saving the captured bytes to disk. Restoration
uses a fresh container and does not consume a warm-pool container.

Run the direct Docker demo:

```bash
go run -mod=vendor ./cmd/checkpoint-demo
```

For HTTP demos, start the server from the project root:

```bash
go run -mod=vendor ./cmd/agentbox-server
```

In another terminal, run either client:

```bash
python3 examples/checkpoint_demo.py
```

Or:

```bash
cd agent/pi-runner
npm run check
npm run checkpoint:smoke
```

These demos verify that restoration recovers version-1, restored files are
writable, and changes in the restored sandbox leave the original at
version-2. Both sandboxes are removed; the saved checkpoint remains.
The Python demo additionally reads and verifies the local archive, so it
assumes access to the server's checkpoint directory. These demos do not
require a Gemini API key.

Tests cover checkpoint storage integrity, restore archive normalization,
Docker copy failures and cleanup, HTTP response and cancellation paths,
and shared-gate coordination with execution and deletion. The TypeScript
runner additionally pairs workspace checkpoints with persistent Pi session
positions. Paired restore creates a separate conversation branch and binds
its execution tool to a fresh restored sandbox. The caller must keep the
agent idle and prevent new mutations during paired capture.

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

## Runner shutdown tests

The Pi runner handles `SIGINT` and `SIGTERM` by requesting cancellation and
unwinding through cleanup. It lets an in-progress allocation return its
sandbox ID before checking cancellation, so that the newly created sandbox
can still be removed. Repair mode borrows its sandbox from the Python
orchestrator; that caller remains responsible for removal.

Run the focused shutdown checks from `agent/pi-runner`:

```bash
npm run check
npm run test:shutdown
```

The subprocess tests execute the real runner and Pi SDK against a loopback
fake AgentBox API and simulated model streams. Test-only preload code blocks
external network requests. No Docker daemon or Gemini key is needed.

Cases cover cancellation before/during allocation, paired restore, active
model and tool requests, checkpoint capture/publication, pending cleanup,
already-absent sandboxes, cleanup failures, repeated signals, temporary
directory removal, and successful execution without cancellation. These
tests confirm cleanup API requests and child exit behavior, not real container
removal.

The suite also starts the actual Gemini experiment CLI and nested candidate
runner processes with simulated model responses. It signals only the parent
to verify forwarding to the child, waits for held child cleanup, and checks
cancellation during baseline verification, candidate generation, compilation,
capture/publication, and verifier cleanup. Canceling candidate B must retain
A's completed evidence without selecting it. Canceling after report publication
must replace verified status with canceled status, even if a checkpoint
reference already exists. Cleanup failures must not claim successful removal.
An uncanceled control checks that two candidates can still complete normally.

Test artifacts use temporary directories and dedicated process groups for
cleanup. Forced termination such as `SIGKILL` cannot run production cleanup
handlers; crash recovery remains separate from graceful cancellation.

## Why independent verification?

The Python demo decides whether a repair passed by compiling the candidate
and checking the original verifier's exit code. The agent's explanation
does not determine success. The demo also rejects changes to the verifier
in the agent's sandbox.

Verification uses a fresh container containing the candidate source and
the original verifier. This avoids relying on binaries or other workspace
changes left behind by the agent during repair.

Passing all three test cases shows that the candidate satisfies those
checks. An incorrect implementation could still pass them, so broader
input coverage is needed before claiming general correctness.
