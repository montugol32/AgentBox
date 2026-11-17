# AgentBox — Engineering Plan, High-Level Design (HLD) and Low-Level Design (LLD)

> **Status:** Proposed design / implementation plan  
> **Version:** 1.0  
> **Last updated:** 2026-10-14  
> **Primary language:** Go  
> **Agent integration:** Pi SDK (TypeScript), replaceable  
> **Execution runtime:** Docker Engine on Linux (local/WSL development initially)

## Contents

1. [Executive summary](#1-executive-summary)
2. [Goals, scope and success criteria](#2-goals-scope-and-success-criteria)
3. [Design principles and key decisions](#3-design-principles-and-key-decisions)
4. [HLD: system architecture](#4-hld-system-architecture)
5. [HLD: workflows and state machines](#5-hld-workflows-and-state-machines)
6. [LLD: components and interfaces](#6-lld-components-and-interfaces)
7. [LLD: HTTP API contracts](#7-lld-http-api-contracts)
8. [LLD: data model and persistence](#8-lld-data-model-and-persistence)
9. [LLD: sandbox lifecycle and execution](#9-lld-sandbox-lifecycle-and-execution)
10. [LLD: isolation and security](#10-lld-isolation-and-security)
11. [LLD: warm pool and scheduling](#11-lld-warm-pool-and-scheduling)
12. [LLD: checkpoints and rollback](#12-lld-checkpoints-and-rollback)
13. [LLD: branching and verification](#13-lld-branching-and-verification)
14. [Pi SDK integration](#14-pi-sdk-integration)
15. [Failure handling and recovery](#15-failure-handling-and-recovery)
16. [Observability, performance and benchmarks](#16-observability-performance-and-benchmarks)
17. [Repository layout and development workflow](#17-repository-layout-and-development-workflow)
18. [Phase-by-phase implementation plan](#18-phase-by-phase-implementation-plan)
19. [End-to-end test plan](#19-end-to-end-test-plan)
20. [Risks, trade-offs and unresolved questions](#20-risks-trade-offs-and-unresolved-questions)
21. [Implementation backlog and definition of done](#21-implementation-backlog-and-definition-of-done)
22. [References](#22-references)

---

## 1. Executive summary

**AgentBox** is a reusable execution runtime in which autonomous AI agents can run commands, inspect and modify files, compile and test programs, recover from failed experiments, and explore multiple approaches in independent isolated environments.

AgentBox **is not an agent framework**. It exposes an execution API usable by Pi, a custom agent, a script, a test client or another framework. Pi is the **initial reference agent**, not a dependency of the sandbox core.

### The five project phases

| Phase | Capability | Outcome |
|---|---|---|
| **1** | Basic Docker sandbox + Pi integration | Agent fixes broken repository through AgentBox APIs |
| **2** | Resource and security isolation | Bounded CPU, memory, PIDs, timeouts and network exposure |
| **3** | Warm sandbox pool + scheduler | Concurrent jobs; measured cold/warm startup and queueing |
| **4** | Workspace checkpoint + rollback | Agent safely experiments, restores files and continues consistently |
| **5** | Branching + verifier | Run alternative fixes independently and choose a validated result |

### What we intentionally are **not** building

No RL training environment, GPU scheduling, Kubernetes cluster, multi-region control plane, hosted SaaS billing, unrestricted internet sandbox, browser automation or custom container runtime in this project. Those belong to possible future projects.

### Final demonstration

```text
User: "Optimize this C++ implementation without changing its results."
                           │
                           ▼
                      Pi / Agent
                           │
                      AgentBox API
                           │
                   checkpoint base
                           │
                  ┌────────┼────────┐
                  ▼        ▼        ▼
              Branch A  Branch B  Branch C
               fix #1    fix #2    fix #3
                  │        │        │
             compile / test / benchmark
                  │        │        │
                  └────────┼────────┘
                           ▼
                  deterministic verifier
                           │
                   winning patch + log
```

---

## 2. Goals, scope and success criteria

### 2.1 Functional requirements

**F1 — Sandbox lifecycle.** Create, inspect, acquire/use and destroy an isolated execution environment with a defined `/workspace`.

**F2 — Execution.** Run non-interactive commands with stdout, stderr, exit status, deadlines and cancellation. Support bounded output and optional streaming.

**F3 — Files.** Read, write, edit and transfer files relative to `/workspace`. Return a Git diff for a code task.

**F4 — Isolation.** Enforce resource and filesystem restrictions and begin with networking disabled. Prevent an ordinary sandbox operation from becoming a host operation.

**F5 — Scheduling.** Admit tasks only when capacity is available; queue work otherwise; reuse **clean, pre-created** sandboxes where appropriate.

**F6 — State.** Save a consistent, identifiable workspace checkpoint; restore one and branch it into multiple independent workspaces.

**F7 — Agent independence.** Pi integration depends on AgentBox's public API only. Removing Pi must not change the Go runtime.

**F8 — Verification.** Run the same test and benchmark protocol across independent candidate branches; return evidence with the selection.

### 2.2 Non-functional requirements

| Quality | Design requirement | How we validate |
|---|---|---|
| Safety | Sandbox commands cannot obtain Docker socket/host root intentionally | Configuration inspection + adversarial tests |
| Correctness | Tool errors, timeouts and cancellations are distinguishable | Integration + fault-injection tests |
| Performance | Long-lived per-task sandbox; avoid container recreate per tool | Native vs Docker vs AgentBox microbenchmarks |
| Boundedness | Queue, output, logs, execution duration and concurrency capped | Saturation and overload tests |
| Reliability | Orphaned containers/jobs found and reconciled after restart | Crash/restart tests |
| Reproducibility | Image digest, repository commit and test settings recorded | Replay same test scenario |
| Extensibility | Runtime adapter interface does not expose Docker types | Fake-runtime unit tests |
| Observability | Each command traceable to task, sandbox and execution ID | Structured logs + metrics dashboard |

### 2.3 Initial assumptions and explicit limits

- **Deployment:** single trusted development host (Linux or WSL2 with Docker); one worker and one AgentBox server initially.
- **Trust model:** agent-generated code and repositories are **untrusted**; the API caller is trusted during the local prototype. Real multi-tenant exposure requires authentication, authorization, strong isolation and hardening not delivered by Phase 1.
- **Filesystem state:** Phase 4 checkpoints are **workspace checkpoints**, not snapshots of arbitrary process memory or all Docker filesystem layers.
- **Long-running processes:** background services are outside the early contract; command execution targets bounded, foreground, non-interactive jobs.
- **Network:** no outbound connectivity in default execution sandboxes. Pre-bake toolchains/dependencies in images or provide a separate tightly controlled import workflow.
- **Resource quotas:** CPU, memory and PIDs in Phase 2; strict disk quotas only if the host/filesystem can enforce them, otherwise disk usage is measured and capacity-gated with a documented limitation.
- **Security guarantee:** Docker containers alone are not a complete hostile multi-tenant security boundary. MicroVMs/stronger isolation are possible future runtime adapters.

---

## 3. Design principles and key decisions

| ID | Decision | Rationale |
|---|---|---|
| **ADR-01** | Go core; Pi/TypeScript reference agent | Keeps sandbox engineering independent of LLM orchestration |
| **ADR-02** | Pi **outside** the execution sandbox | Agent conversation survives sandbox reset; remote tool calls use a stable interface |
| **ADR-03** | One persistent sandbox per active task | Preserve installed files/workspace; amortize creation over many tool calls |
| **ADR-04** | Docker Engine API via official Go SDK | Avoid spawning the `docker` CLI per tool; runtime can be mocked |
| **ADR-05** | HTTP/JSON initially, add streaming | Simple debugging; optimize with evidence rather than choosing gRPC prematurely |
| **ADR-06** | `argv` execution; shell is explicit | Avoid accidental host-side shell interpolation and clarify execution semantics |
| **ADR-07** | SQLite WAL for local metadata | Transactional leases/checkpoints/jobs without premature infrastructure |
| **ADR-08** | Clean pre-created containers, destroy after dirty use | Easier to reason about isolation than resetting arbitrary mutable container state |
| **ADR-09** | Git plus complete workspace archive for initial snapshots | Git alone misses untracked/ignored files; snapshots must state exactly what they preserve |
| **ADR-10** | One mutating operation at a time per sandbox | Consistent files, reliable checkpoint boundaries and simpler cancellation |
| **ADR-11** | Leases with tokens and generation counters | Prevent expired/reassigned clients from mutating a sandbox |
| **ADR-12** | No external plugins/extensions in Pi runner by default | Avoid expanding trusted runner authority beyond AgentBox tools |

**Latency first principles.** A representative sequential task obeys approximately:

\[
L = T_{\mathrm{allocation}} + T_{\mathrm{LLM}} +
\sum_{i=1}^{N}\bigl(T_{\mathrm{RPC},i}+T_{\mathrm{execution},i}\bigr)
+T_{\mathrm{finalize}}
\]

where \(L\) is end-to-end latency, \(N\) is tool-call count, \(T_{\mathrm{allocation}}\) is startup/acquisition time, \(T_{\mathrm{LLM}}\) is cumulative model time, \(T_{\mathrm{RPC},i}\) is AgentBox overhead for call \(i\), \(T_{\mathrm{execution},i}\) is actual work, and \(T_{\mathrm{finalize}}\) is artifact handling/cleanup. Reduce **repeated** overhead and measure first; a faster RPC cannot compensate for unnecessary model/tool iterations.

---

## 4. HLD: system architecture

### 4.1 Logical component diagram

```mermaid
flowchart TB
  U[CLI / demo UI / tests] --> A[Pi Agent Runner - TypeScript]
  U --> API[AgentBox API - Go]
  A -->|HTTP: custom tools only| API
  API --> CTRL[Sandbox Manager + Policy + Lease]
  CTRL --> SCH[Scheduler and bounded queue]
  CTRL --> DB[(SQLite metadata)]
  CTRL --> CP[Checkpoint / Branch Manager]
  SCH --> WORKER[Sandbox Worker - Go]
  CP --> WORKER
  WORKER -->|Docker Engine API| DOCKER[(Docker daemon)]
  DOCKER --> S1[Sandbox A /workspace]
  DOCKER --> S2[Sandbox B /workspace]
  DOCKER --> S3[Sandbox C /workspace]
  CP --> ART[(Local checkpoint and artifact store)]
  API --> OBS[Logs, metrics, traces]
  WORKER --> OBS

  classDef trusted fill:#e5f3ee,stroke:#1a7353,color:#174f3a;
  classDef untrusted fill:#ffebd5,stroke:#ac6b13,color:#623f10;
  class CTRL,SCH,WORKER,API,CP,DB,ART trusted;
  class S1,S2,S3 untrusted;
```

**Trust boundaries:**

1. Agent runner -> AgentBox API: authenticated and scoped to one lease for each call (local MVP may use a development token; do not treat this as production authentication).
2. AgentBox worker -> Docker daemon: trusted host-level privilege; the socket **never** enters user containers or Pi's runner.
3. Worker -> execution sandbox: untrusted command and filesystem; Linux namespace/cgroup/security policy boundary.
4. Snapshot store -> sandbox: workspace content is untrusted; restoring it never grants control-plane privileges.

### 4.2 Deployment: local MVP vs modular target

```text
LOCAL MVP — ONE MACHINE                  LATER, SAME CONTRACTS
┌───────────────────────────────┐        ┌──────────────────────────────┐
│ CLI                           │        │ API / scheduler             │
│ Pi process (unprivileged)     │        │   │                          │
│ AgentBox Go server            │        │   └── worker RPC            │
│ ├── scheduler                 │        └──────────────────────────────┘
│ ├── SQLite                    │                       │
│ ├── worker module             │        ┌──────────────┴──────────────┐
│ └── Docker Engine SDK         │        │ worker A        worker B     │
│      ├── container 1          │        │  └─ Docker       └─ Docker   │
│      └── container 2          │        └─────────────────────────────┘
└───────────────────────────────┘
```

The **conceptual boundaries** are established immediately. An inter-worker network protocol is deferred until another machine is genuinely needed.

### 4.3 Component responsibility matrix

| Component | Owns | Must **not** own |
|---|---|---|
| Pi runner | Prompts, model requests, agent session, tool selection | Docker, leases, sandbox permissions |
| AgentBox API | Routing, request validation, status, API errors | Executing untrusted code in API process |
| Manager | Lifecycle orchestration and durable metadata | LLM provider specifics |
| Scheduler | Waiting tasks, admission and reservation | Running commands |
| Worker | Docker calls, exec/file primitives, cleanup | Agent planning or branch scoring |
| Policy | Image allowlist, resource limits, path and network rules | Letting model bypass constraints |
| Checkpoint manager | Snapshot content, restore, lineage | Pretending to snapshot live processes |
| Verifier | Evidence-driven test/benchmark comparison | Trusting model's unsupported pass claims |

---

## 5. HLD: workflows and state machines

### 5.1 First task: fix a broken repository

```mermaid
sequenceDiagram
  actor User
  participant Pi as Pi Runner
  participant API as AgentBox API
  participant M as Manager
  participant W as Docker Worker
  participant D as Sandbox

  User->>Pi: "Fix failing tests"
  Pi->>API: POST /v1/sandboxes
  API->>M: allocate image/policy
  M->>W: create + start container
  W-->>API: sandbox_id + lease
  API-->>Pi: sandbox ID + lease token
  Pi->>API: POST /files:import (project)
  API->>W: import into /workspace
  Pi->>API: POST /exec (ctest)
  W->>D: exec command
  D-->>W: failure + output
  W-->>Pi: exit_code, stderr, stdout
  Pi->>API: GET /files/path
  Pi->>API: PUT /files/path
  Pi->>API: POST /exec (ctest)
  W-->>Pi: success
  Pi->>API: GET /diff
  API-->>Pi: patch
  Pi->>API: DELETE /sandboxes/{id}
  Pi-->>User: patch + test evidence
```

An agent may perform many operations between sandbox creation and destruction. The running environment stays intact throughout the lease.

### 5.2 Sandbox state machine

```mermaid
stateDiagram-v2
  [*] --> CREATING
  CREATING --> READY: prewarmed or created
  CREATING --> BROKEN: runtime failure
  READY --> LEASED: lease issued
  LEASED --> RUNNING: command accepted
  RUNNING --> LEASED: command completed
  LEASED --> DIRTY: task ends / expires
  DIRTY --> DESTROYING: collect artifacts
  BROKEN --> DESTROYING: cleanup
  READY --> DESTROYING: shrink pool
  DESTROYING --> DESTROYED
  DESTROYED --> [*]
```

**Rules:** `READY` means clean and unassigned; `LEASED` means exclusive ownership; `RUNNING` means there is an active command. A dirty container **never transitions directly to READY**. In an early implementation, a sandbox allocated on demand follows the same states; `READY` may be brief.

### 5.3 Task state machine

```text
SUBMITTED -> QUEUED -> ASSIGNED -> RUNNING -> SUCCEEDED
                           |         |    \-> FAILED
                           |         \-----> CANCELLED
                           \---------------> EXPIRED
```

**A task is not a sandbox.** One task may own one leased sandbox and many commands; Phase 5 may own multiple child branches. A sandbox may be destroyed even when a task record remains for auditing.

### 5.4 Lease state

```text
ALLOCATED (sandbox_id, owner_id, token_hash, generation, expires_at)
  | heartbeat/renew
  v
ALLOCATED
  | release / expiry / revoke
  v
REVOKED -> sandbox quiesce / cleanup
```

Every state-changing request must include an opaque lease token. Worker-side or manager-side validation checks owner, expiration and **generation**, so a stale client cannot mutate a reallocated sandbox. Do not log raw tokens. For the local MVP, a single API process is sufficient; in a distributed future fencing must be enforced at the operation gateway used by every worker.

---

## 6. LLD: components and interfaces

### 6.1 Suggested Go domain interfaces (illustrative, not copy-paste SDK code)

```go
package sandbox

import (
    "context"
    "io"
    "time"
)

type ID string

type Resources struct {
    CPUsMilli   int64 // 1000 = one CPU worth of quota
    MemoryBytes int64
    PIDsMax     int64
}

type Spec struct {
    ImageDigest string
    Resources   Resources
    NetworkMode string // "none" initially
    WorkspaceID string
}

type ExecSpec struct {
    Argv       []string
    WorkDir    string
    Env        map[string]string // explicitly allowlisted keys
    Timeout    time.Duration
    MaxOutput  int64
}

type ExecResult struct {
    ExitCode        int
    TimedOut        bool
    Cancelled       bool
    Stdout          []byte
    Stderr          []byte
    OutputTruncated bool
}

type Runtime interface {
    Create(ctx context.Context, spec Spec) (ID, error)
    Start(ctx context.Context, id ID) error
    Exec(ctx context.Context, id ID, spec ExecSpec) (ExecResult, error)
    ReadFile(ctx context.Context, id ID, path string, maxBytes int64) ([]byte, error)
    WriteFile(ctx context.Context, id ID, path string, r io.Reader, size int64) error
    Stop(ctx context.Context, id ID, grace time.Duration) error
    Destroy(ctx context.Context, id ID) error
    Inspect(ctx context.Context, id ID) (RuntimeState, error)
}
```

`Runtime` is an AgentBox-owned interface. `DockerRuntime` is one implementation. `FakeRuntime` supports deterministic unit tests.

### 6.2 Internal modules

| Package | Important types | Responsibility |
|---|---|---|
| `internal/api` | `Handler`, `ErrorResponse` | HTTP validation, limits, correlation IDs |
| `internal/sandbox` | `Manager`, `Runtime`, `Sandbox` | Create/start/release/destroy lifecycle |
| `internal/runtime/docker` | `DockerRuntime` | Docker Engine SDK adapter |
| `internal/exec` | `Executor`, `Command` | Output streaming, deadlines, cancellation |
| `internal/files` | `WorkspaceService` | Scoped file operations, import/export |
| `internal/policy` | `Policy`, `Validator` | Image, resource, network, path rules |
| `internal/lease` | `LeaseService` | Issuance, token/generation, renewal, revocation |
| `internal/task` | `TaskService` | Job status and artifact references |
| `internal/scheduler` | `Queue`, `Admitter` | Resource admission and fairness |
| `internal/pool` | `PoolManager` | Ready instances and replenishment |
| `internal/checkpoint` | `SnapshotService` | Quiesce/snapshot/restore manifests |
| `internal/branch` | `BranchService` | Fork, lineage and branch cleanup |
| `internal/verify` | `Verifier` | Run/evaluate tests and benchmarks |
| `internal/store` | `Repository` | SQLite transactions and metadata |
| `internal/observability` | `Metrics`, `Tracer` | IDs, metrics, logs, spans |

### 6.3 Concurrency ownership

- `Sandbox.Manager` owns the in-memory lock for each sandbox **and** durable state transitions.
- At most one mutating operation (`exec`, file write, restore, checkpoint) executes per leased sandbox. Multiple read-only operations may be enabled later if they cannot race with writes.
- `Scheduler` uses bounded channels only as wake-up signals; the SQLite task record is authoritative so tasks survive process restart.
- `Worker` never calls an LLM and cannot accept an arbitrary Docker socket address from the client.
- `CheckpointService` calls a `Quiesce` operation; the manager rejects new mutations while snapshotting.

### 6.4 Runtime-to-control-plane contract

```text
Manager.Create(spec)
  -> validate image digest + policy
  -> persist CREATING row
  -> DockerRuntime.Create/Start
  -> inspect effective limits
  -> persist READY / LEASED

Manager.Exec(id, lease, argv)
  -> auth + lease + generation
  -> serialize per-sandbox mutation
  -> validate deadline/output budget
  -> DockerRuntime.Exec
  -> persist command outcome
  -> return bounded stdout/stderr
```

Design invariant: **Docker-specific object names and IDs never become the public identity of a sandbox.** Use AgentBox IDs (e.g. `sbx_...`) and store Docker IDs internally. Label containers with `agentbox.managed=true`, `agentbox.sandbox_id=...`, and `agentbox.generation=...` to support reconciliation.

---

## 7. LLD: HTTP API contracts

Prefix: `/v1`. JSON for metadata; binary request/response or multipart for large files. No endpoint exposes raw host paths or Docker credentials. All sandbox-scoped calls require `Authorization: Bearer <lease-token>` (local development arrangement); add authenticated principal/owner resolution before multi-user service.

### 7.1 Create sandbox

```http
POST /v1/sandboxes
Content-Type: application/json

{
  "image": "agentbox-cpp@sha256:<approved-digest>",
  "resources": { "cpu_millis": 1000, "memory_mb": 1024, "pids": 128 },
  "network": "none",
  "ttl_seconds": 1800
}
```

```json
{
  "sandbox_id": "sbx_01HXEXAMPLE",
  "state": "LEASED",
  "generation": 1,
  "lease_token": "opaque-secret-returned-once",
  "expires_at": "2026-10-14T18:00:00Z"
}
```

`lease_token` is returned **once** and stored only as a cryptographic hash on the server. A real multi-user system would use short-lived scoped credentials and a server-side authenticated principal.

### 7.2 Execute (initial synchronous form)

```http
POST /v1/sandboxes/sbx_01HXEXAMPLE/exec
Authorization: Bearer <lease-token>
Content-Type: application/json

{
  "argv": ["ctest", "--output-on-failure"],
  "cwd": "/workspace",
  "timeout_ms": 120000,
  "max_output_bytes": 262144
}
```

```json
{
  "exec_id": "exe_01HXEXAMPLE",
  "status": "EXITED",
  "exit_code": 8,
  "timed_out": false,
  "cancelled": false,
  "output_truncated": false,
  "stdout": "The following tests FAILED...",
  "stderr": "",
  "duration_ms": 2915
}
```

**Exit codes are application results, not HTTP transport failures:** a test returning exit code 8 is normally an HTTP `200` with `status=EXITED`. Runtime errors use an appropriate HTTP error. The `status` field distinguishes `EXITED`, `TIMED_OUT`, `CANCELLED`, and `INFRA_FAILED`.

For shell features, explicitly call `argv: ["/bin/sh", "-lc", "command ..."]`. The shell is executed **inside** the sandbox, never by the server. Prohibit arbitrary workdirs outside `/workspace` except explicitly configured safe workdirs.

**After Phase 1:** for long operations, add `POST /execs` returning `202 + exec_id`, `GET /execs/{id}`, `GET /execs/{id}/events` (SSE), and `POST /execs/{id}:cancel`. Avoid tying a multi-minute process to an HTTP request lifecycle.

### 7.3 File operations

```text
GET    /v1/sandboxes/{id}/files?path=src/main.cpp
PUT    /v1/sandboxes/{id}/files?path=src/main.cpp
POST   /v1/sandboxes/{id}/files:import   (archive upload)
GET    /v1/sandboxes/{id}/files:export   (archive download)
GET    /v1/sandboxes/{id}/diff
```

`path` is a **workspace-relative** path (no leading `/`, no `..`, no symlink escape). `PUT` takes a binary body and optional `If-Match` content hash for optimistic concurrency. `GET` returns bytes, content type and `ETag` hash. `import` enforces a maximum archive size, entries count, extracted byte count, path validation, and rejects escaping links and device nodes.

`diff` computes changes against the imported baseline and includes untracked file additions if requested. It must not silently omit untracked files or assume every workspace is already a Git repository.

### 7.4 Lease, task, checkpoint, branch and verification APIs

| Method / path | Phase | Meaning |
|---|---:|---|
| `GET /v1/sandboxes/{id}` | 1 | State and usage summary |
| `POST /v1/sandboxes/{id}:renew` | 2/3 | Extend valid lease |
| `DELETE /v1/sandboxes/{id}` | 1 | Release + destroy; idempotent |
| `POST /v1/tasks` | 3 | Enqueue task with resource class |
| `GET /v1/tasks/{id}` | 3 | Status, timestamps, sandbox assignment |
| `POST /v1/tasks/{id}:cancel` | 3 | Cancel queued/running task |
| `POST /v1/sandboxes/{id}/checkpoints` | 4 | Create workspace snapshot |
| `POST /v1/sandboxes/{id}:restore` | 4 | Restore checkpoint, new generation |
| `POST /v1/checkpoints/{id}:branch` | 5 | Create independent sandbox branch |
| `POST /v1/experiments` | 5 | Launch candidate branches and verifier |
| `GET /v1/experiments/{id}` | 5 | Evidence, rankings, selected artifact |

Checkpoint example:

```json
{
  "label": "before-refactor",
  "agent_session_ref": "pi-session-identifier-or-position"
}
```

Response:

```json
{
  "checkpoint_id": "cp_001",
  "workspace_manifest_sha256": "...",
  "sandbox_generation": 4,
  "agent_session_ref": "pi-session-identifier-or-position",
  "created_at": "2026-10-14T18:00:00Z"
}
```

Restore example:

```json
{
  "checkpoint_id": "cp_001",
  "expected_generation": 4
}
```

Restore must invalidate old lease/tool-context ownership and return a **new sandbox generation** and updated credentials/lease binding. Exactly how the Pi runner restores its session is handled by the agent adapter, not the Go sandbox manager.

### 7.5 Error model

```json
{
  "error": {
    "code": "LEASE_EXPIRED",
    "message": "Sandbox lease is no longer valid",
    "retryable": false,
    "request_id": "req_123"
  }
}
```

| HTTP | Example machine code | Behavior |
|---|---|---|
| `400` | `INVALID_PATH` / `INVALID_ARGV` | Fix request |
| `401/403` | `MISSING_CREDENTIALS` / `LEASE_SCOPE_DENIED` | Do not retry unchanged |
| `404` | `SANDBOX_NOT_FOUND` | Handle deleted/invalid ID |
| `409` | `STATE_CONFLICT` / `GENERATION_MISMATCH` | Refresh state |
| `410` | `LEASE_EXPIRED` | Acquire a fresh sandbox |
| `413` | `OUTPUT_OR_FILE_TOO_LARGE` | Reduce size / stream |
| `429` | `CAPACITY_EXCEEDED` | Bounded retry with backoff |
| `500/503` | `RUNTIME_UNAVAILABLE` | Retry only if operation idempotent/safely reconciled |

All mutating creates should support an `Idempotency-Key` (scoped to caller + endpoint + request hash). Record completed responses in SQLite; replay returns the same logical result. Never blindly retry shell commands after losing the response: the command may have executed.

---

## 8. LLD: data model and persistence

SQLite with WAL mode and foreign keys is sufficient for the single-process/host MVP. Persist metadata, **not** stdout blobs or workspace trees. Store large artifacts on disk under content-addressed paths; metadata contains SHA-256, size and ownership.

### 8.1 Proposed tables

```sql
CREATE TABLE sandboxes (
  id TEXT PRIMARY KEY,
  runtime_id TEXT UNIQUE,
  image_digest TEXT NOT NULL,
  state TEXT NOT NULL,
  generation INTEGER NOT NULL DEFAULT 1,
  owner_id TEXT,
  resource_cpu_millis INTEGER NOT NULL,
  resource_memory_bytes INTEGER NOT NULL,
  resource_pids INTEGER NOT NULL,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE TABLE leases (
  sandbox_id TEXT PRIMARY KEY REFERENCES sandboxes(id),
  token_hash TEXT NOT NULL,
  generation INTEGER NOT NULL,
  expires_at TEXT NOT NULL,
  revoked_at TEXT
);

CREATE TABLE tasks (
  id TEXT PRIMARY KEY,
  state TEXT NOT NULL,
  resource_class TEXT NOT NULL,
  sandbox_id TEXT REFERENCES sandboxes(id),
  created_at TEXT NOT NULL,
  started_at TEXT,
  finished_at TEXT,
  error_code TEXT
);

CREATE TABLE executions (
  id TEXT PRIMARY KEY,
  sandbox_id TEXT NOT NULL REFERENCES sandboxes(id),
  task_id TEXT REFERENCES tasks(id),
  status TEXT NOT NULL,
  exit_code INTEGER,
  deadline_at TEXT,
  started_at TEXT,
  finished_at TEXT,
  stdout_artifact_id TEXT,
  stderr_artifact_id TEXT
);

CREATE TABLE artifacts (
  id TEXT PRIMARY KEY,
  sha256 TEXT NOT NULL,
  byte_length INTEGER NOT NULL,
  media_type TEXT NOT NULL,
  storage_key TEXT NOT NULL
);

CREATE TABLE checkpoints (
  id TEXT PRIMARY KEY,
  source_sandbox_id TEXT NOT NULL REFERENCES sandboxes(id),
  workspace_manifest_id TEXT NOT NULL,
  baseline_git_commit TEXT,
  agent_session_ref TEXT,
  source_generation INTEGER NOT NULL,
  created_at TEXT NOT NULL
);

CREATE TABLE branches (
  id TEXT PRIMARY KEY,
  checkpoint_id TEXT NOT NULL REFERENCES checkpoints(id),
  sandbox_id TEXT REFERENCES sandboxes(id),
  strategy_label TEXT NOT NULL,
  state TEXT NOT NULL,
  result_artifact_id TEXT
);
```

Additional tables later: `idempotency_keys`, `task_events`, `experiment_results`, `worker_heartbeats`, `schema_migrations`.

### 8.2 Transaction boundaries

- Reserve capacity + mark task `ASSIGNED` atomically under scheduler control; if container creation fails, release capacity and requeue/fail the task.
- Lease issue/revoke and sandbox generation updates are one transaction.
- Snapshot is two-phase: mark `CHECKPOINTING`, create temporary artifact, verify checksum, atomically publish manifest and mark checkpoint `READY`.
- Branch creation has a durable intent record; if the process crashes after creating a container, startup reconciliation destroys or adopts only the correctly labeled instance.

### 8.3 Artifact layout (example)

```text
.agentbox-state/
  agentbox.db
  artifacts/sha256/ab/cd/<digest>
  snapshots/<checkpoint-id>/manifest.json
  task-logs/<task-id>/<exec-id>.jsonl
  imports/<task-id>/...
```

Private directory permissions (`0700`) and atomic rename for completed blobs. Implement retention and garbage collection with reachability from active tasks/checkpoints/branches; cap disk usage.

---

## 9. LLD: sandbox lifecycle and execution

### 9.1 Docker provisioning sequence

1. Validate requested image against **allowlisted immutable digest** and bounded resource class.
2. Reserve a workspace directory/volume owned by AgentBox; never mount arbitrary caller-provided host paths.
3. Create container with restricted security configuration and a long-lived passive PID 1 (e.g. an init/wait process) so future commands use Docker exec.
4. Apply `CPUQuota/CPUPeriod` or `NanoCPUs`, memory hard limit, PIDs limit and optional cpuset. A CPU quota such as 1 CPU worth of time **does not pin execution to one physical core**.
5. Set working directory `/workspace`, read-only base filesystem where feasible, writable workspace, limited `/tmp` (tmpfs), non-root UID/GID, no privileges, dropped capabilities, security profile, `network=none`.
6. Start, inspect **effective** limits and health; mark `READY` or lease immediately.
7. Capture immutable base image digest in metadata.

Use an API-managed workspace mount. For checkpoints and branching, the workspace should have its own independent storage lifecycle rather than hiding essential task data solely in the container writable layer.

### 9.2 Command execution algorithm

```text
Exec(sandbox_id, token, argv, timeout)
  validate principal / lease / generation
  lock sandbox mutations
  verify RUNNING/LEASED state, relative paths, budgets
  set state RUNNING
  create Docker exec with argv and restricted user
  attach stream (non-TTY) and demultiplex stdout/stderr
  enforce output-byte cap while draining/truncating safely
  wait for completion / timeout / cancellation
  inspect exit status; persist outcome
  on clean exit: return to LEASED
  on unrecoverable interruption: mark DIRTY/BROKEN and destroy
  unlock
```

**Cancellation caveat:** cancelling an HTTP request does **not** guarantee Docker exec kills a command and all its descendants. For the first version, implement a small in-sandbox process wrapper that owns a process group and terminates it (TERM, bounded grace, KILL), plus a fail-closed fallback that stops/destroys the sandbox if cleanup cannot be proven. Record that fallback as an interrupted task rather than pretending an exit code was observed. A more sophisticated daemon can be considered later only if measurement justifies it.

**Output control:** keep draining stdout/stderr while retaining only up to `max_output_bytes` per stream or combined policy. Otherwise a chatty child can block on a full pipe. Store a bounded artifact or truncated summary; never print unlimited tool output into Pi's context.

### 9.3 File operation algorithm

- Interpret all file paths relative to `/workspace`; reject absolute paths, NULs and `..` traversal.
- Prevent symlink and race-based escape. For high assurance use directory-FD-relative operations with Linux `openat2()` and `RESOLVE_BENEATH | RESOLVE_NO_MAGICLINKS` (or equivalent verified in-sandbox operation); **string normalization alone is insufficient**.
- Avoid following user-controlled links while importing an archive; reject hardlinks/device nodes and suspicious extracted size ratios.
- Write to a same-directory temporary file, `fsync` if needed, then atomic rename. Support content hash preconditions for `edit` and `write`.
- Bound read bytes, file count, total upload size and paths. Do not expose a generic arbitrary-host-file copy endpoint.

### 9.4 Artifacts and baseline

On project import, record the immutable initial tree (or Git commit) and its integrity hash. A `diff` against this baseline should include changes to existing tracked files and newly added files. `git diff` alone does not include untracked files; generate a patch including `--no-index` additions, stage in an isolated temporary index, or export a complete changed-file manifest.

---

## 10. LLD: isolation and security

### 10.1 Threat model

Assume an agent or repository can attempt to:

- Exhaust CPU, RAM, PIDs or storage; spawn descendants; run indefinitely.
- Read host secrets, Docker socket, user files, SSH keys or environment variables.
- Abuse symlinks/archive extraction to escape the workspace.
- Reach metadata services or exfiltrate data over the network.
- Exploit a kernel/container runtime vulnerability; poison warm sandboxes.
- Forge task IDs, reuse expired tokens or replay write requests.
- Produce fake test success output or malicious benchmark scripts.

### 10.2 Security policy and enforcement layers

| Boundary | Control | Validation |
|---|---|---|
| API access | Scoped lease token + owner check + expiry/generation | Wrong/expired token rejected |
| Image supply | Allowlisted, immutable image digests | Unknown image rejected |
| Container privilege | Non-root, no privileged mode, drop capabilities, no-new-privileges | Inspect effective runtime config |
| Syscalls | Default/modified seccomp + AppArmor/SELinux where available | Attempt blocked syscalls safely |
| Network | `network=none` for default sandboxes | Outbound connection attempt fails |
| CPU | Cgroup CPU quota | Stress test, measured quota |
| Memory | Hard limit with no unbounded swap reliance | OOM contained to sandbox |
| Processes | Cgroup PIDs limit | Fork-stress bounded |
| Files | Restricted workspace; read-only base; limited tmpfs | Escape/path tests |
| Disk | Quota when supported; otherwise bounded storage and GC | Fill-space test and documented result |
| Time | Command deadline, process-group kill, sandbox teardown | Hanging command cancelled |
| Secrets | No host credentials/Docker socket mounts | Inspect mounts/env |
| Logs | Redact tokens; bound output; avoid secrets in traces | Secret scanning in test logs |

**Rootless Docker caution:** some cgroup limits are ignored unless cgroup v2/systemd support and delegation exist. At startup, inspect the environment and **fail policy validation** if a requested mandatory limit cannot be enforced. Do not merely assume Docker accepted it.

**Network restriction nuance:** `network=none` is straightforward; a selective external host allowlist is substantially harder (DNS, redirects, IP changes, IPv6, proxies) and must not be faked with application-side URL checks. Defer selective egress until it can be enforced at the network boundary.

**Pi runner caution:** Pi extensions and resource loaders run in the trusted Pi process. Disable arbitrary project-discovered extensions/skills/tools and expose only explicit AgentBox remote tools. An untrusted repository must never gain execution in the runner by being treated as a trusted Pi project.

### 10.3 Security-test acceptance

Phase 2 must show that CPU loops, memory over-allocation, process exhaustion, infinite loops, forbidden network requests, symlink traversal and zip-slip archives are **contained**. Tests should run on a disposable host/VM, use bounded payloads and stop on missing enforcement. Never claim "malicious workloads cannot affect the host" based only on configuring `--memory`.

---

## 11. LLD: warm pool and scheduling

### 11.1 Queueing model

Let:

- \(\lambda\): accepted task arrival rate (tasks/second).
- \(\mu\): mean completion rate of one active sandbox (tasks/second).
- \(c\): simultaneous active sandboxes.

A crude stability requirement for a homogeneous workload is:

\[
\lambda < c\mu
\]

because aggregate completion capacity is approximately \(c\mu\). At or above capacity, backlog grows over time. This assumes steady-state averages and is **not** a tail-latency guarantee. Measure burst behavior and service-time variance.

Using Little's law for a stable system:

\[
L_q = \lambda W_q
\]

where \(L_q\) is mean queued task count and \(W_q\) is mean queue wait time. Record both to check whether real measurements are consistent.

### 11.2 Admission control

For memory, if \(M_{\mathrm{total}}\) is reservable memory, \(M_{\mathrm{host}}\) host headroom and \(M_i\) each active sandbox's reserved memory:

\[
\sum_i M_i \le M_{\mathrm{total}} - M_{\mathrm{host}}
\]

For identical sandbox sizes \(M_s\), maximum memory-budgeted concurrency is:

\[
C_{\mathrm{memory}} =
\left\lfloor\frac{M_{\mathrm{total}}-M_{\mathrm{host}}}{M_s}\right\rfloor
\]

Also gate CPU admission, PID budget, disk reservation and max active sandbox count. A CPU quota allows sharing; admission should still prevent destructive contention and latency collapse.

### 11.3 Scheduler LLD

Initial algorithm: **FIFO within one resource class**, bounded waiting queue, explicit cancel and deadline.

```go
type Scheduler interface {
    Submit(ctx context.Context, task TaskRequest) (TaskID, error)
    Cancel(ctx context.Context, id TaskID) error
    AssignReady(ctx context.Context, worker WorkerCapacity) ([]Assignment, error)
}
```

- Admit only an available task whose resource class fits available capacity.
- If no capacity, retain in `QUEUED` until capacity returns or queue bound is exceeded.
- Reserve resources **before** changing to `ASSIGNED`; release exactly once on terminal state.
- On worker crash, reconcile task, lease, sandbox and reservation rather than allocating duplicates.
- Record `queued_at`, `assigned_at`, `started_at`, `finished_at` for latency decomposition.
- Later improvements: aging, priority and per-owner fairness; **not** needed initially.

### 11.4 Warm pool controller

Let `warm_min` and `warm_max` bound ready containers per image/resource class.

```text
periodically:
  count clean READY by class
  if READY < warm_min and spare reserved capacity: create fresh containers
  if READY > warm_max or idle TTL exceeded: destroy oldest READY

on task:
  lease READY container if available
  else create cold container if capacity permits
  else queue request

on release:
  mark DIRTY -> collect artifacts -> destroy
  replenish READY asynchronously
```

**Do not scrub and reuse arbitrary dirty containers** in the first version. Destroying them avoids left-behind credentials, processes, mounts and corrupted filesystem state. There is a measurable trade-off between prewarming and wasted idle memory; benchmark several pool sizes.

---

## 12. LLD: checkpoints and rollback

### 12.1 Define snapshot semantics narrowly

**Phase 4 guarantees:** a consistent snapshot of `/workspace` files and metadata required to reconstruct the code environment with the same approved base image. It **does not** capture running processes, sockets, loaded libraries outside `/workspace`, package changes to the container's root filesystem, or arbitrary kernel state.

To keep this promise accurate, dependencies must be either preinstalled in the immutable image or installed under `/workspace` and included in the snapshot. A `pip install` into global site-packages is **not** automatically part of a workspace checkpoint.

### 12.2 Why Git alone is insufficient

`git commit` records tracked (and explicitly added) content, but ignores untracked/ignored files. Many coding agents create build outputs, generated files and temporary fixtures. These may influence tests. Therefore choose one of two **explicit** modes:

1. **`git-source` mode:** restore only versioned source/worktree baseline and declare build artifacts disposable. Fast and suitable for first C++ demo.
2. **`workspace-full` mode:** snapshot every permitted file in `/workspace` (including untracked/ignored files), with quotas, ownership/mode metadata, symlink validation and a manifest. Use for the general checkpoint API.

Recommended implementation: start `git-source` for a tiny demo, then implement **complete workspace archive with manifest** before claiming generic checkpoint support. OverlayFS/reflinks can optimize storage later, but depend on filesystem support and careful mount coordination.

### 12.3 Consistent checkpoint algorithm

```text
1. Validate sandbox lease and expected generation.
2. Acquire mutation lock; set CHECKPOINTING.
3. Stop admitting commands; wait for active operation or cancel it.
4. Ensure no allowed background process is writing /workspace.
5. Snapshot file tree to temporary archive/directory.
6. Verify traversal policy, byte limit, manifest hashes and metadata.
7. Store content-addressed blobs and atomically publish manifest.
8. Record checkpoint ID + source generation + Pi session reference.
9. Set sandbox state LEASED; release mutation lock.
```

Snapshot manifest example:

```json
{
  "checkpoint_id": "cp_001",
  "base_image_digest": "sha256:...",
  "source_sandbox_id": "sbx_001",
  "source_generation": 4,
  "mode": "workspace-full",
  "files": [
    {"path":"src/main.cpp","sha256":"...","bytes":317,"mode":"0644"}
  ],
  "agent_session_ref": "sessionA:message-27",
  "created_at": "2026-10-14T18:00:00Z"
}
```

### 12.4 Restore algorithm

Prefer **reconstruct a clean sandbox** from image + snapshot over mutating the live container in place:

1. Lock the logical sandbox and reject further calls under the old generation.
2. Stop/destroy its old execution container after recording artifacts.
3. Create fresh container from exactly the checkpoint's image digest and policy.
4. Restore snapshot to a newly allocated workspace; verify tree hash.
5. Increment sandbox generation; return a new lease binding.
6. Ask agent integration to switch/fork its session to checkpoint-aligned history.
7. Resume commands only after both state transitions are acknowledged.

If agent session restoration fails, report `ENVIRONMENT_RESTORED_AGENT_NOT_RESTORED` (recoverable mismatch) and **do not automatically continue model execution**. We must avoid mixing post-checkpoint observations with pre-checkpoint files.

### 12.5 Agent state and environmental state

Define a logical checkpoint as:

\[
C = (S_{\mathrm{workspace}}, S_{\mathrm{agent}}, I, P)
\]

where \(S_{\mathrm{workspace}}\) is the workspace snapshot, \(S_{\mathrm{agent}}\) is a reference to the agent conversation position, \(I\) is the immutable image digest, and \(P\) is execution policy/metadata. Pi conversation histories are stored by the Pi integration, **not** inside Docker snapshots. The checkpoint manager only persists an opaque agent-session reference.

---

## 13. LLD: branching and verification

### 13.1 Branch creation from checkpoint

```mermaid
flowchart TD
  C[Checkpoint C0: files + agent ref] --> A[Branch A sandbox + session A]
  C --> B[Branch B sandbox + session B]
  C --> D[Branch C sandbox + session C]
  A --> TA[Tests and benchmark A]
  B --> TB[Tests and benchmark B]
  D --> TD[Tests and benchmark C]
  TA --> V[Verifier]
  TB --> V
  TD --> V
  V --> WIN[Winner + patch + evidence]
```

**Isolation invariant:** branches get separate writable workspaces, containers, lease IDs and Pi session forks. They can share **immutable** base artifacts and image layers, not writable execution state. Git worktrees may be an optimization for trusted orchestration, but they share repository metadata and do not by themselves create a security boundary. For untrusted branches prefer independent workspace materialization.

### 13.2 Branch endpoint (conceptual)

```http
POST /v1/checkpoints/cp_001:branch
Content-Type: application/json

{
  "strategy_label": "lock-free-queue",
  "resource_class": "cpp-medium"
}
```

Response provides `branch_id`, `sandbox_id`, its own lease credentials, and checkpoint's `agent_session_ref`. The Pi adapter forks history as a separate step, associates the resulting session ID with the branch and starts executing strategy-specific instructions.

### 13.3 Verification rules

**Correctness is a hard gate.** Only candidates passing all required deterministic checks can compete on performance. A suggested experiment contract:

```json
{
  "baseline_checkpoint_id": "cp_001",
  "strategies": ["mutex", "lock-free", "batching"],
  "verification": {
    "build_argv": ["cmake", "--build", "build"],
    "test_argv": ["ctest", "--test-dir", "build", "--output-on-failure"],
    "benchmark_argv": ["./build/bench"],
    "warmups": 2,
    "repetitions": 5,
    "score_metric": "median_runtime_ms",
    "lower_is_better": true
  }
}
```

The verifier is a trusted Go service that invokes **the same** commands and restrictions in each sandbox, independently captures test statuses and parses an agreed machine-readable benchmark result. Untrusted output is evidence to validate, not a source of authority. For fair performance comparisons, avoid running competing benchmark branches simultaneously on one CPU-constrained host; serialize benchmark measurements or provide dedicated pinned resources. Parallelize **build/search**, not noisy shared-host timing measurements.

Suggested winner logic:

```text
eligible = branches where build exit==0 AND tests all pass
if eligible empty: fail experiment with all evidence
otherwise select lowest median benchmark runtime among eligible
if difference within noise threshold: report tie, not false precision
return chosen patch, test report, benchmark samples, runner image digest
```

### 13.4 Cost accounting

Track candidate count \(B\), tool calls per branch, tokens, branch compute-seconds and result quality. Branching may improve solution quality while increasing cost. The goal is not to claim that branching always reduces wall-clock time.

---

## 14. Pi SDK integration

### 14.1 Why Pi instead of a new agent (initially)

Pi handles the model/tool loop and session mechanics so AgentBox development can focus on isolation, resource scheduling and state management. The Pi integration is a **thin TypeScript adapter**. Later, a minimal custom agent can implement the same API to compare latency, tokens and task success fairly.

At the time of writing, Pi's SDK documents `createAgentSession`, a controllable tool set, `customTools`, session managers and resource loaders; its TypeScript package is `@earendil-works/pi-coding-agent`. **Pin a tested version** and validate exact APIs against the installed version. Do not assume internal Pi APIs are stable.

Official docs: https://pi.dev/docs/latest/sdk and https://pi.dev/docs/latest/extensions

### 14.2 Pi tool adapter

Expose only remote AgentBox tools:

```text
agentbox_exec(argv, cwd, timeout_ms)
agentbox_read(path, max_bytes)
agentbox_write(path, content, expected_sha256?)
agentbox_edit(path, old_text, new_text, expected_sha256?)
agentbox_checkpoint(label)
agentbox_restore(checkpoint_id)              # Phase 4
agentbox_branch(checkpoint_id, strategy)      # Phase 5
```

Build `agentbox_edit` by reading and applying an exact, conflict-checked replacement (or a validated patch) **inside the sandbox**. Avoid race-prone host-side edit logic.

**Do not enable Pi's default local `bash`, `read`, `write`, or `edit` tools for untrusted work.** Explicitly select only custom tools. Disable untrusted resource/extension discovery; supply only trusted project-agnostic instructions.

Illustrative SDK-shaped code (check actual type/signature against pinned package):

```ts
import { createAgentSession, SessionManager, defineTool } from "@earendil-works/pi-coding-agent";
import { Type } from "typebox";

const remoteExec = defineTool({
  name: "agentbox_exec",
  label: "Execute in AgentBox",
  description: "Execute argv inside the leased AgentBox sandbox, not on the host",
  parameters: Type.Object({ argv: Type.Array(Type.String()) }),
  execute: async (_id, args) => {
    const outcome = await agentboxClient.exec({ argv: args.argv });
    return {
      content: [{ type: "text", text: JSON.stringify(outcome) }],
      details: { execId: outcome.exec_id },
    };
  },
});

const { session } = await createAgentSession({
  sessionManager: SessionManager.inMemory(),
  noTools: "builtin",
  customTools: [remoteExec /* , read, write, edit */],
  // supply a trusted resourceLoader, model credentials and other configuration
});

try {
  await session.prompt("Fix failing tests using the AgentBox tools.");
} finally {
  session.dispose();
}
```

`agentboxClient` above is **ours**, not part of Pi. Do not pass a host shell or mounted Docker socket to it. Verify `noTools` and resource-loader behavior with an integration test that attempts local file/tool access.

### 14.3 Session management for checkpoints

- Associate each run with `agent_session_id`, `sandbox_id`, `generation`, and `task_id`.
- Before a checkpoint, wait for Pi to settle and capture a stable session position; never snapshot while the model is launching more tools.
- On restore, **recreate or fork** a Pi session at the referenced state and attach the restored sandbox generation.
- On branch, fork **both** the environment and conversation. Branch-local tool results must not leak into sibling histories.
- Verify Pi's selected version supports the required session operations; otherwise persist transcript checkpoints through a wrapper rather than reaching into undocumented Pi internals.

### 14.4 Performance experiment: Pi versus custom agent

After Phase 3, implement an optional **minimal** custom agent only as a controlled benchmark. Fix model, prompt, tool schemas, task dataset, termination limits, and temperature. Compare task success, tool calls, tokens, context size, memory and latency. Keep the custom agent only if it provides measurable research/engineering value.

---

## 15. Failure handling and recovery

| Failure | Detection | Recovery / policy |
|---|---|---|
| Container create fails | Docker API error | Roll back reservation; fail or requeue boundedly |
| Container exits unexpectedly | Runtime inspection/event | Mark BROKEN; fail active command; destroy |
| Tool execution times out | Deadline + process monitor | Kill process group; if uncertain stop/destroy sandbox |
| Client disconnects | HTTP cancellation | Async exec persists; sync exec follows configured cancellation semantics |
| Pi process crashes | Missing runner heartbeat | Sandbox held until bounded lease expiry; task resumes only with restored session |
| AgentBox server restarts | Startup reconciliation | Inspect labeled containers and DB states; clean or adopt matching generations |
| Lease expires during command | Time + heartbeat check | Stop admitting calls, terminate command per policy, revoke and cleanup |
| Disk fills | Filesystem alerts/quota | Stop admissions; preserve diagnostic metadata; bounded cleanup |
| Checkpoint writes partially | Manifest absent/invalid | Delete temp blob; checkpoint not visible as READY |
| Restore partly succeeds | Missing verified state | Keep branch quarantined; never expose as LEASED |
| Network/API retry duplicates command | Idempotency lookup | Return previous operation status; never rerun unconfirmed mutating exec blindly |

### Startup reconciliation algorithm

1. Read DB records in nonterminal sandbox/task states.
2. List Docker containers labeled `agentbox.managed=true`.
3. Compare expected runtime ID, sandbox ID, generation and image digest.
4. If a valid lease and policy remain, adopt the instance only after validation; otherwise revoke and destroy it.
5. Identify orphaned labeled containers with no matching DB record; destroy safely.
6. Repair leaked capacity reservations and transition interrupted executions to `UNKNOWN_INTERRUPTED` or another explicit terminal status.

No "exactly once" claim is made for shell command execution. Infrastructure retries may leave an **unknown outcome**; clients must handle that explicitly.

---

## 16. Observability, performance and benchmarks

### 16.1 Core metrics

```text
agentbox_sandbox_create_seconds{image,resource_class}
agentbox_sandbox_destroy_seconds
agentbox_sandbox_ready{resource_class}
agentbox_sandbox_leased{resource_class}
agentbox_sandbox_broken_total{reason}
agentbox_queue_depth{resource_class}
agentbox_queue_wait_seconds{resource_class}
agentbox_exec_duration_seconds{image,command_class}
agentbox_exec_errors_total{reason}
agentbox_exec_output_truncated_total
agentbox_lease_expirations_total
agentbox_checkpoint_duration_seconds{mode}
agentbox_checkpoint_bytes{mode}
agentbox_restore_duration_seconds
agentbox_branch_create_seconds
agentbox_task_duration_seconds{result}
agentbox_task_cancel_total
```

Avoid task IDs and sandbox IDs as Prometheus label values (high-cardinality); include them in logs/traces instead. Track CPU/memory peak from cgroups and container statistics.

### 16.2 Structured event trace

Example JSON log:

```json
{
  "time": "2026-10-14T18:00:00Z",
  "level": "info",
  "component": "worker",
  "request_id": "req_019",
  "task_id": "task_009",
  "sandbox_id": "sbx_001",
  "exec_id": "exe_051",
  "event": "exec_finished",
  "exit_code": 0,
  "duration_ms": 642
}
```

Mask secret values and sensitive command arguments; do not log file content by default. Collect Pi model usage and tool call counts **in the agent runner**, not in the sandbox core.

### 16.3 Benchmark matrix

| Experiment | Baseline | AgentBox variant | Questions |
|---|---|---|---|
| Empty command | Host-native `true` | Docker exec; AgentBox exec | Per-call overhead |
| File read/write | Host filesystem | AgentBox file API | RPC and safety-validation overhead |
| Compile/test | Native container exec | AgentBox exec | Does overhead matter for real commands? |
| Cold/warm | Create-on-demand | Prewarmed container | p50/p95 allocation gain vs idle cost |
| Concurrency | 1 task | 2, 4, 8 tasks (as capacity permits) | Throughput saturation; memory pressure |
| Queue overload | Below capacity | Above admission capacity | Bounded queue and fair cancellation |
| Checkpoint/restore | Small workspace | Large workspace | Latency, bytes, dedup, consistency |
| Branch evaluation | Sequential candidates | Concurrent search; serialized benchmark | Quality, cost, timing fairness |

Record distribution (`p50`, `p95`, `p99` when sample counts justify it), host CPU state, Docker version, image digest, limits, number of iterations and confidence/noise. **Targets are hypotheses, not existing measurements.** Establish baseline numbers in Phase 1 before setting strict SLOs.

### 16.4 Example benchmark commands

```bash
# host/runtime versions
uname -a
docker version
docker info

# simple test (use an AgentBox CLI wrapper when available)
time agentbox sandbox create --image cpp-base
agentbox exec sbx_123 -- /bin/true
agentbox exec sbx_123 -- ctest --test-dir build
agentbox sandbox destroy sbx_123
```

Benchmark results should be stored as machine-readable JSON/CSV and summarized in `benchmarks/results/README.md` with hardware metadata.

---

## 17. Repository layout and development workflow

```text
agentbox/
├── README.md
├── plan.md
├── go.mod
├── cmd/
│   ├── agentbox-server/main.go
│   ├── agentbox-cli/main.go
│   └── agentbox-worker/main.go           # optional separate process later
├── internal/
│   ├── api/
│   ├── sandbox/
│   ├── runtime/docker/
│   ├── exec/
│   ├── files/
│   ├── policy/
│   ├── lease/
│   ├── task/
│   ├── scheduler/
│   ├── pool/
│   ├── checkpoint/
│   ├── branch/
│   ├── verify/
│   ├── store/
│   └── observability/
├── agent/
│   └── pi-runner/
│       ├── package.json
│       ├── src/main.ts
│       ├── src/agentbox-client.ts
│       └── src/tools.ts
├── images/
│   ├── base/Dockerfile
│   ├── cpp/Dockerfile
│   └── python/Dockerfile
├── migrations/
├── examples/
│   ├── broken-calculator/
│   └── optimization-task/
├── test/
│   ├── integration/
│   ├── isolation/
│   └── fault-injection/
├── benchmarks/
│   ├── workloads/
│   └── results/
├── docs/
│   ├── api.md
│   ├── threat-model.md
│   ├── decisions/
│   └── runbooks/
└── Makefile
```

### Local development setup

- Go release compatible with current Docker SDK; pin dependencies with `go.mod/go.sum`.
- Node.js + TypeScript only for `agent/pi-runner`; pin Pi and TypeBox versions in lockfile.
- Docker Engine running in Linux/WSL; verify cgroup controllers via `docker info` and `/sys/fs/cgroup`.
- C++ and Python **inside immutable base images**, not installed by the agent at host level.
- `make test-unit`, `make test-integration`, `make test-isolation`, `make bench`, `make demo`.
- A single developer should be able to run the Phase 1 demo without Kubernetes, Redis, Postgres or cloud resources.

### Team division (if working with friends)

| Person | Primary work | Collaboration point |
|---|---|---|
| A | Runtime, Docker adapter, file/exec safety | Runtime interface + errors |
| B | API, state store, scheduler, warm pool | Task/lease semantics |
| C | Pi adapter, test workloads, verifier and benchmark harness | AgentBox HTTP contract |

Agree on API/error format and state transitions before parallel implementation; avoid three modules with incompatible lifecycle assumptions.

---

## 18. Phase-by-phase implementation plan

### Phase 1 — Basic sandbox and reference agent

**Purpose:** Prove a real agent can solve a code task only through AgentBox.

**Work packages**

1. Go server skeleton, health endpoint, structured logs, config validation.
2. Docker runtime adapter with `Create/Start/Exec/Stop/Destroy/Inspect`.
3. Workspace import, read, write, edit and diff.
4. Command deadlines, bounded output, clear exit/error distinctions.
5. Sandbox state persistence and cleanup after ordinary crashes.
6. TypeScript Pi runner with custom remote-only tools.
7. C++ broken-calculator sample, tests and deterministic demo script.

**Acceptance gates**

- CLI creates sandbox and imports repository.
- Pi reads/modifies/tests code; output returned from **sandbox**, not host.
- Tests pass; returned patch includes added files.
- Stop/destroy is idempotent; no leaked labeled containers after normal test.
- `go test ./...` and one Docker integration suite pass.
- Native, Docker-exec and AgentBox-exec latency baselines recorded.

**Definition of milestone:** `make demo` produces a passing test report and Git diff from a deliberately broken sample.

### Phase 2 — Resource and security isolation

**Work packages**

1. Resource specs and cgroup enforcement checks.
2. Non-root, capability drop, security profiles, read-only root and safe mounts.
3. Network-disabled mode and startup rejection if policy not enforceable.
4. Process tree cancellation + hard-stop fallback.
5. Workspace path traversal, symlink, archive and output-size defenses.
6. Scope/lease authorization and token redaction.
7. Repeatable isolation/fault tests with bounded stress workloads.

**Acceptance gates**

- CPU quota, memory and PID stress are bounded (measure effective usage and exit reason).
- Network attempts blocked with `network=none`.
- A timed-out process cannot remain uncontrolled; otherwise sandbox is destroyed.
- Escape, symlink and malicious archive tests are rejected.
- No Docker socket, host home directory or LLM credentials in containers.
- Any unenforceable requested mandatory limit causes startup/admission failure.

### Phase 3 — Scheduler, warm pool and observability

**Work packages**

1. `tasks` and `leases` state persistence.
2. FIFO bounded queue with request cancellation and safe retries.
3. CPU/memory capacity reservations; max active sandbox count.
4. Warm pool (`warm_min`, `warm_max`, idle TTL) by image/resource class.
5. Lease expiry, recovery, stale token/generation rejection.
6. Prometheus metrics and benchmark driver.
7. Reconciler on worker/API restart.

**Acceptance gates**

- Example load: **50 jobs through 4–8 slots** on sufficiently provisioned hardware (scale down slots on a laptop; keep semantics identical).
- Never exceed admission-control resource reservations.
- Every task ends terminally or remains inspectably queued; no silent loss.
- Cold vs warm p50/p95 allocation measured with repeatable runs.
- Reuse only clean READY sandboxes; DIRTY instances are destroyed.
- Forced restart leaves no permanent leaked leases/capacity.

### Phase 4 — Workspace checkpoint and rollback

**Work packages**

1. Define `git-source` and `workspace-full` snapshot formats.
2. Exclusive quiesce/snapshot barrier and immutable manifest.
3. Content hashing, archival limits, atomic publication and garbage collection.
4. Restore by new sandbox + verified workspace + generation bump.
5. Pi session checkpoint reference and agent rewind/fork adapter.
6. End-to-end experiment: break tests, restore, try another fix.

**Acceptance gates**

- Snapshot/restore reproduces file tree hashes (including permitted untracked files in full mode).
- Checkpoint requests cannot race active writes.
- Existing lease/generation is rejected after restore.
- Agent session matches restored workspace position before execution resumes.
- Missing/partial artifacts are detected; no corrupted checkpoint marked usable.

### Phase 5 — Branching and verification

**Work packages**

1. Fork workspace snapshot into independent writable containers.
2. Clone/fork Pi agent session per branch.
3. Parallel candidate execution with separate logs, budgets and limits.
4. Shared verifier contract: compile, tests, benchmark repetitions.
5. Deterministic winner rules and artifact/diff packaging.
6. Compare improvement versus single-path baseline, including extra cost.

**Acceptance gates**

- Three candidate fixes can run independently from the same checkpoint.
- One branch cannot read or mutate another's writable workspace.
- All candidates are tested under identical policy/toolchain.
- Correctness gate excludes failed candidates; benchmark handles noise/ties.
- Winner is accompanied by patch, tests, benchmark samples and lineage.
- Cancelling experiment stops child branches and cleans their resources.

---

## 19. End-to-end test plan

| ID | Test | Expected result | Phase |
|---|---|---|---:|
| T01 | Create/run/destroy basic container | Valid lifecycle and exit code | 1 |
| T02 | Fix broken C++ calculator via Pi | Passing tests + valid diff | 1 |
| T03 | `stdout`/`stderr` huge output | Bounded, truncation signaled, no deadlock | 1 |
| T04 | Command returns nonzero | HTTP success with nonzero process exit | 1 |
| T05 | Timeout/hung child and descendants | Terminated or fail-closed sandbox teardown | 2 |
| T06 | Memory exhaustion | Sandbox OOM; host remains responsive | 2 |
| T07 | CPU loop / many processes | Effective cgroup enforcement | 2 |
| T08 | Network request | Denied under network-none policy | 2 |
| T09 | Path `../`, symlink and archive escape | Rejected, no host file touched | 2 |
| T10 | Concurrent 50 jobs through bounded slots | No over-admission, eventual terminal states | 3 |
| T11 | Reuse clean warm pool, then dirty finish | Clean acquisition; DIRTY destroyed | 3 |
| T12 | Lease expiry/reassignment | Stale token/generation rejected | 3 |
| T13 | Kill server during active task | Reconciliation, no orphan capacity | 3 |
| T14 | Snapshot and restore changed/untracked files | Exact manifest hash equality | 4 |
| T15 | Restore while command is writing | Quiesce or fail safely, never partial READY | 4 |
| T16 | Restore Pi session + workspace together | No stale tool observations used | 4 |
| T17 | Three branches from same checkpoint | Independent writable states | 5 |
| T18 | One wrong, two valid candidate fixes | Verifier excludes wrong candidate | 5 |
| T19 | Repeated noisy benchmarks | Fair ordering or report inconclusive | 5 |
| T20 | Cancel experiment | Branches terminate; artifacts retained per policy | 5 |

**Testing hierarchy:** pure unit tests with fake runtime -> Docker integration tests -> bounded isolation tests on disposable environment -> end-to-end Pi demo -> controlled performance benchmarks.

---

## 20. Risks, trade-offs and unresolved questions

### 20.1 Key risks

| Risk | Impact | Mitigation |
|---|---|---|
| Docker escape / daemon privilege | Critical host compromise | Dedicated worker privileges, hardened containers, disposable dev VM, future microVM adapter |
| Pi exposes unintended local tools | Host filesystem/command access | Explicit remote-only tools, trusted loader, runner isolation tests |
| Commands survive cancellation | Resource leak / poisoned state | Process-group supervisor + destroy-on-uncertainty |
| File traversal / archive escape | Workspace break-out | Dirfd-based safe file access and secure extraction |
| Dirty warm reuse | Cross-task state leakage | Never return DIRTY to READY; destroy/replenish |
| Snapshot omits important state | Incorrect replay | Explicit snapshot modes; immutable image and complete workspace manifests |
| Agent history diverges after restore | Incorrect reasoning/tool use | Paired agent-session refs + restore barrier |
| Shared-host benchmark noise | Wrong winner | Serialize final benchmarks, repeat, report uncertainty |
| SQLite + storage crash | Dangling metadata/containers | Transactional intent + container-label reconciliation |
| Excessive branch fan-out | CPU/memory exhaustion | Per-task max branches and resource reservations |

### 20.2 Open decisions to resolve at the phase indicated

1. **Phase 1:** What is the smallest approved toolchain image (C++, Python, or both) for the demo?
2. **Phase 1:** Is `workspace` implemented as a managed Docker volume or managed host directory mount? Prefer whichever offers simpler verified snapshot and safe cleanup on local Linux.
3. **Phase 2:** Is rootless Docker feasible with CPU and memory controllers on the development host? If not, run in a disposable VM and document the stronger-limits approach.
4. **Phase 3:** When should queued tasks acquire a lease: on assignment only (recommended), or at task submission?
5. **Phase 4:** What maximum snapshot size and retention policy balances usability and disk headroom?
6. **Phase 5:** Which benchmark is sufficiently deterministic for selecting C++ optimizations on shared hardware?

These are **tracked design decisions**, not reasons to block Phase 1. Use conservative defaults and revise through ADRs after measurement.

---

## 21. Implementation backlog and definition of done

### Sprint 0 — Contracts and development harness

- [ ] Initialize Go module, config, logger and Makefile.
- [ ] Define `Runtime` interface and error taxonomy.
- [ ] Document public JSON contracts and lifecycle invariants.
- [ ] Build pinned C++ image and broken-calculator fixture.
- [ ] Check local Docker/cgroup capabilities.

### Sprint 1 — Runtime without an agent

- [ ] Docker lifecycle and cleanup.
- [ ] File import/read/write and `diff`.
- [ ] `argv` exec with stdout/stderr/exit code.
- [ ] Timeouts, bounds, request IDs and integration tests.
- [ ] Benchmark zero-work command overhead.

### Sprint 2 — Pi adapter and demo

- [ ] Pi SDK runner with trusted resources, remote-only tools.
- [ ] Lease-aware HTTP client and `read/write/edit/exec` tools.
- [ ] Automated "fix repository" task.
- [ ] Test results, final diff and sanitized agent trace.

### Sprint 3 — Safety

- [ ] Enforced limits, process-group termination, file safety.
- [ ] Network isolation and security smoke tests.
- [ ] Lease/revocation design complete.

### Sprint 4 — Scheduling

- [ ] Queue, reservation, clean warm pool, reconciliation.
- [ ] Load testing, Prometheus dashboard and latency comparisons.

### Sprint 5 — State and search

- [ ] Workspace checkpoint + verified restore.
- [ ] Paired Pi session checkpoint/recovery.
- [ ] Branch creation and evidence-based verifier.
- [ ] Final 3-candidate optimization demo and report.

### Definition of done for the full five-phase project

**AgentBox is complete for this scope when:** a user can submit a real coding task, the reference Pi agent can act only through AgentBox's isolated API, task resource use is bounded, scheduling is observable, a reproducible checkpoint can be restored with consistent agent state, and multiple independent strategies can be executed and fairly compared with the final patch and test evidence returned. All of this must work on a single development machine without building a cloud orchestration product.

---

## 22. References

**Original project basis:** the supplied "AgentBox — AI Agent Sandbox Runtime" proposal, including its five-phase roadmap, broken C++ repository example, resource-isolation tests, warm pool, checkpoint/rollback and branching demonstration. This document refines that plan; the detailed API, lease model and separation of Pi from AgentBox are **proposed engineering decisions**, not facts claimed by the original proposal.

**Implementation references (verify against pinned versions):**

- Pi SDK: https://pi.dev/docs/latest/sdk
- Pi extensions/security considerations: https://pi.dev/docs/latest/extensions
- Docker Engine SDKs: https://docs.docker.com/reference/api/engine/sdk/
- Docker Go SDK examples: https://docs.docker.com/reference/api/engine/sdk/examples/
- Docker rootless cgroup caveats: https://docs.docker.com/engine/security/rootless/tips/
- Go Docker SDK API (current public import): https://pkg.go.dev/github.com/moby/moby/client
- Git worktree semantics: https://git-scm.com/docs/git-worktree

**Project rule:** optimize based on AgentBox benchmark data, not unverified estimates. Security restrictions must be tested at the kernel/runtime boundary rather than assumed from configuration alone.
