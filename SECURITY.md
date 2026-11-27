# Security policy

## Project scope

AgentBox is an experimental service for trusted local development. Security
fixes are developed on `main`; there is no published maintenance schedule for
older versions. Review the README's [current limitations](README.md#current-limitations)
before using the project.

The HTTP API binds to `127.0.0.1:8080` and has no authentication. Do not expose
it through a public listener, port forward, or shared-host service without
designing the additional access controls and isolation that deployment needs.

## Boundaries and limitations

- Containers run as a non-root user with no network, dropped capabilities,
  no-new-privileges, and resource limits. They still share the Docker host's
  kernel. AgentBox is not a hardened service for hostile multi-tenant workloads.
- Execution and container limits serve different purposes. Container admission
  assumes one server per daemon; it is not coordinated with other creators.
- Workspace checkpoints are validated file archives, not process snapshots.
  Background processes can still modify files during capture.
- Checkpoints do not pin an immutable image digest. Disk limits and checkpoint
  retention are not implemented.
- Cancellation and normal shutdown attempt cleanup. Forced termination can
  bypass cleanup; recovery does not cover every orphan state. Uncertain Docker
  outcomes can keep capacity reserved until reconciled.
- Independent verification checks a task against its supplied tests. It does
  not prove general correctness or provide tamper-proof grading of adversarial
  programs.
- Local logs, checkpoints, and agent sessions can contain source code and
  sensitive context. Keep API keys on the host runner and review artifacts
  before sharing them.

## Reporting a vulnerability

Do not publish credentials, exploit instructions, or sensitive artifacts in a
public issue or pull request.

If the repository's [Security advisories page](https://github.com/montugol32/AgentBox/security/advisories)
offers **Report a vulnerability**, use that private reporting form. This policy
does not imply that private reporting has already been enabled.

If the private form is unavailable, open a public issue titled
**Request private security contact**, without vulnerability details, affected
private data, or a proof of concept. Wait for the maintainer to establish a
private channel before sending those details. Ordinary bugs can use the normal
[issue tracker](https://github.com/montugol32/AgentBox/issues).

Once a private channel is established, include the affected commit or version,
environment, impact, and a minimal reproduction using synthetic data. Redact
keys and private code. Coordinate public disclosure with the maintainer while
the report is assessed; no response-time guarantee is currently published.

GitHub documents private reporting configuration
[here](https://docs.github.com/en/code-security/how-tos/report-and-fix-vulnerabilities/configure-vulnerability-reporting/configure-for-a-repository).
