# Development and testing

[Project overview](../README.md)

Commands assume the repository root unless a different working directory is shown.
See [CONTRIBUTING.md](../CONTRIBUTING.md#development-setup) for prerequisites
and dependency installation.

## Continuous integration

GitHub Actions runs `make check` on pushes and pull requests.
Live Docker and Gemini demos are run separately.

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
The [demos and experiments](experiments.md) exercise the live services.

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
