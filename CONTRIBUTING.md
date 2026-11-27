# Contributing to AgentBox

AgentBox is an experimental local sandbox service for AI agents. Contributions
should keep its resource limits, container ownership, cancellation, and cleanup
behavior explicit. See the [README](README.md) for architecture and limitations.

## Development setup

Use Go 1.25.6 or a compatible newer version, Node.js 24 with npm, Python 3,
GNU Make, a C compiler for Go's race detector, and the `patch` command. Run
these commands from the repository root:

```bash
npm --prefix agent/pi-runner ci
make check
```

`make check` runs Go tests with the race detector, TypeScript type checking
and tests, and Python artifact exporter tests. It does not require a Docker
daemon, a Gemini API key, or existing checkpoint artifacts.

## Live checks

Docker must be running and accessible to your user. In one terminal:

```bash
make image
make server
```

In another terminal, from the repository root:

```bash
python3 examples/application_demo.py
make demo-c
```

These checks use real containers but make no model requests. The README also
describes HTTP, concurrency, checkpoint, capacity, and Gemini experiments.
Model-powered demos require your own locally exported API key and may incur
provider charges. Generated artifacts remain under the ignored `artifacts/`
directory; review anything you intend to share.

Run only one AgentBox server per Docker daemon. Existing managed containers
count toward admission capacity, including stopped containers. Do not delete
containers or artifacts belonging to someone else to make a demo pass.

## Preparing a change

1. Create a branch from `main` and keep the change focused.
2. Explain the expected behavior and relevant failure paths.
3. Add meaningful tests for behavior that changes, especially concurrency,
   ownership, checkpoints, cancellation, or cleanup.
4. Format changed Go files with `gofmt` and update relevant documentation.
5. Run `make check` and `git diff --check` before submitting a pull request.

The pull request should describe the problem, the resulting behavior, and
validation performed. Identify live checks separately from automated tests.
If using AI assistance, review the result and be able to explain the change.

## Dependencies and the vendored patch

Go dependencies are vendored. The Moby client includes a local archive-response
cleanup fix documented in the development guide's
[dependency patch](docs/development.md#dependency-patch) section. Do not
regenerate `vendor/` without preserving or replacing that fix
and running its regression coverage. Preserve third-party license notices.

For intentional npm dependency updates, include both `package.json` and
`package-lock.json`. Avoid unrelated dependency churn.

## Reporting bugs

Open a [GitHub issue](https://github.com/montugol32/AgentBox/issues) with:

- The commit or release, operating system, and relevant tool versions.
- Minimal reproduction commands and expected versus actual behavior.
- Relevant HTTP status, command exit code, and redacted server output.
- Execution, warm-pool, and sandbox-capacity settings when relevant.

Never include API keys, environment dumps, private source code, or unreviewed
agent transcripts. Follow [SECURITY.md](SECURITY.md) for suspected vulnerabilities
instead of posting exploit details in a public issue.

## License

Project contributions are under the [MIT License](LICENSE). Third-party
dependencies retain their own licenses and notices.
