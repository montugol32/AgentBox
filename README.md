# Rekiln

Recoverable workspaces for AI agents.

Rekiln provides a Go HTTP API for running commands, preserving workspace state,
and restoring work into fresh Docker containers. Applications and agents can use
it to build, test, and repair software with the toolchains installed in the
sandbox image.

The execution API is language-agnostic. The optional TypeScript runner integrates
Pi and Gemini for agent workflows, including conversation branching and independent
verification of proposed changes.

## Capabilities

- **Command execution:** separate stdout and stderr, exit codes, output limits,
  deadlines, and cancellation cleanup.
- **Workspace recovery:** validated checkpoints and restoration into fresh containers.
- **Resource control:** per-sandbox serialization, execution limits, container
  admission, and optional warm inventory.
- **Agent continuation:** pair workspace checkpoints with saved conversation
  positions to resume or branch work.
- **Verification workflows:** examples that check candidates in fresh containers
  and save source changes, patches, and verification evidence.

## Quick start

Requires Go 1.25.6 or a compatible newer version, Docker Engine, and GNU Make.
Clone the repository, then run with Docker accessible to your user:

```bash
git clone https://github.com/montugol32/rekiln.git Rekiln
cd Rekiln
make image
make server
```

In another terminal, from the project directory:

```bash
curl -fsS http://127.0.0.1:8080/healthz
python3 examples/application_demo.py
```

The Python 3 example creates a sandbox, executes commands, and deletes it using
`try/finally`. It requires no Gemini key or Node.js dependencies.

The bundled image includes a C toolchain for the repair examples. Other languages
and build systems require an image containing their tools and dependencies. See
[runtime images and language support](docs/operations.md#runtime-images-and-language-support).

## Architecture

```mermaid
flowchart LR
    Client[Application or agent runner] --> API[Go HTTP API]
    API --> Docker[Docker sandboxes]
    API --> Store[Workspace checkpoints]
```

The server manages container lifecycles. Agent orchestration and task verification
run outside the sandbox. See the [architecture guide](docs/architecture.md).

## HTTP API

The server listens on `http://127.0.0.1:8080`.

| Method | Endpoint | Purpose |
| --- | --- | --- |
| GET | `/healthz` | Check server health |
| POST | `/sandboxes` | Create a sandbox |
| POST | `/sandboxes/{id}/exec` | Execute an argument array |
| DELETE | `/sandboxes/{id}` | Remove a sandbox |
| POST | `/sandboxes/{id}/checkpoints` | Capture workspace files |
| POST | `/checkpoints/{id}/restore` | Restore into a new sandbox |

See the [integration guide](docs/api.md) for runnable curl commands, response
formats, cleanup, and error handling.

## Configuration

| Variable | Default | Purpose |
| --- | --- | --- |
| `REKILN_MAX_EXECUTIONS` | `2` | Maximum concurrent command executions |
| `REKILN_MAX_SANDBOXES` | `10` | Managed container budget, including warm inventory |
| `REKILN_WARM_POOL_SIZE` | `0` | Target number of ready, unused containers |

Settings are read at startup. See [operations](docs/operations.md) for validation,
capacity accounting, warm-pool behavior, and shutdown.

## Development

With Node.js 24, npm, Python 3, a host C compiler for Go's race detector, and
`patch` installed:

```bash
npm --prefix agent/pi-runner ci
make check
```

Automated checks do not require Docker or a model API key. GitHub Actions runs
these checks on pushes and pull requests. See [CONTRIBUTING.md](CONTRIBUTING.md).

## Documentation

| Guide | Contents |
| --- | --- |
| [Architecture](docs/architecture.md) | Components, lifecycle decisions, and verification boundaries |
| [Operations](docs/operations.md) | Setup, runtime images, capacity, and cleanup |
| [Application integration](docs/api.md) | Requests, responses, errors, and client examples |
| [Checkpoints](docs/checkpoints.md) | Workspace capture, restoration, and paired agent state |
| [Demos and experiments](docs/experiments.md) | Repair workflows, Gemini setup, branching, and benchmarks |
| [Verified repair example](docs/examples/verified-repair/README.md) | Saved source, patch, trusted harness, and verification results |
| [Development](docs/development.md) | Tests, cancellation coverage, and the vendored dependency patch |
| [Migration](docs/migration.md) | New names and compatibility for existing AgentBox installations |

## Current limitations

Rekiln is an experimental service for trusted local use. The API has no
authentication, and containers share the host kernel. Run one server per Docker
daemon; admission is not coordinated across independent creators.

Checkpoints preserve workspace files rather than process memory. Image digest
pinning, checkpoint retention, disk usage limits, and complete crash recovery are
not implemented. See [SECURITY.md](SECURITY.md) and the
[detailed limitations](docs/architecture.md#current-limitations).

## License and releases

[MIT License](LICENSE). Third-party dependencies retain their respective licenses.
See [CHANGELOG.md](CHANGELOG.md) for release status and planned changes.
