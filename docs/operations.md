# Running Rekiln

[Project overview](../README.md)

Commands assume the repository root unless a different working directory is shown.

For an existing AgentBox installation, see the [migration guide](migration.md).
Legacy configuration and container ownership labels remain supported.

## Prerequisites

- Go 1.25.6 or a compatible newer version.
- Node.js 24 and npm.
- Python 3.
- GNU Make, a C compiler for Go's race detector, and the `patch` command.
- A running Docker Engine accessible to your user.
- A Gemini API key for the agent demos.

## Runtime images and language support

Rekiln executes command argument arrays inside a container. The container
image supplies the language runtime, compiler, build system, and dependencies.
The bundled image is a C toolchain used by the included repair experiments;
the execution API does not depend on C.

The runtime currently creates containers from the local tag `rekiln-c:dev`.
There is no per-request image selection or image environment setting. To use
another toolchain, build a compatible image under that tag before starting
the server. For example, this image provides Python:

```bash
docker build -t rekiln-c:dev - <<'DOCKERFILE'
FROM alpine:3.22

RUN apk add --no-cache python3 \
    && mkdir -p /workspace \
    && chown 65534:65534 /workspace

WORKDIR /workspace
USER 65534:65534
CMD ["sleep", "600"]
DOCKERFILE
```

After starting the server, an execution request can use:

```json
{"argv":["python3","-c","print('hello from Python')"]}
```

Use the [integration guide](api.md) to create, execute in, and delete that
sandbox. Provide workspace files through commands or checkpoint restoration.
Containers have no network access, so install dependencies in the image or
provide them in the workspace before running the build.

The runtime sets user `65534:65534`, working directory `/workspace`, and command
`sleep 600`. Compatible images must provide `sleep` and a workspace writable by
that user. Current containers have 128 MiB memory, one CPU, and 64 PIDs; command
execution has a ten-second deadline including queue waits. Builds must fit
those limits, or the runtime configuration must be adapted.

Stop the server before replacing the image. Existing containers retain their
original image, while new containers and checkpoint restores use the current
tag. Checkpoints do not record an immutable image digest. Run `make image` to
rebuild the bundled C image when returning to its compiler-based demos.

## Run locally

Run these commands from the project root.

Build the sandbox image:

```bash
docker build -t rekiln-c:dev images/c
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
go run ./cmd/rekiln-server
```

To change the execution limit, set it when starting the server:

```bash
REKILN_MAX_EXECUTIONS=4 go run ./cmd/rekiln-server
```

The server reads this setting once at startup. An unset variable defaults
to two executions. Empty, zero, negative, or noninteger values cause startup
to fail before connecting to Docker.

Requests wait for their sandbox gate and then for an execution slot. The
ten-second execution deadline includes both waits and command execution.
Deletion uses the sandbox gate without acquiring an execution slot.

Enable the optional warm pool:

```bash
REKILN_WARM_POOL_SIZE=2 go run -mod=vendor ./cmd/rekiln-server
```

`REKILN_WARM_POOL_SIZE` defaults to `0` (disabled) and must be a
nonnegative integer. `REKILN_MAX_SANDBOXES` defaults to `10` and must be a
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
REKILN_MAX_SANDBOXES=10 REKILN_WARM_POOL_SIZE=2 make server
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
`rekiln.managed=true` containers, including stopped containers. If inventory
already exceeds the configured limit, the server starts so callers can delete
existing sandboxes, but admits no new containers until usage falls below the
limit. Run one Rekiln server per Docker daemon and avoid creating managed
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
docker ps -a --filter label=rekiln.managed=true
```

With no existing managed containers, start a server with two slots and no
warm pool:

```bash
REKILN_MAX_SANDBOXES=2 REKILN_WARM_POOL_SIZE=0 make server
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
