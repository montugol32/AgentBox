# Changelog

## Unreleased

### Changed

- Rename AgentBox to Rekiln, with the tagline "Recoverable workspaces for AI agents."
- Rename the server command, Go module, TypeScript client, execution tool,
  sandbox image tag, and primary environment variables to Rekiln names.
- Preserve legacy configuration, container ownership, allocation headers, and
  restored conversation tool contracts during migration. See
  [the migration guide](docs/migration.md).

## 0.1.0 — 2026-11-28

### Added

- Go HTTP API for sandbox creation, command execution, deletion, workspace
  checkpoint capture, and restoration into fresh containers.
- Docker restrictions including a non-root user, disabled container networking,
  dropped capabilities, no-new-privileges, and CPU, memory, and PID limits.
- Separate stdout and stderr, command exit codes, bounded output with truncation
  flags, execution deadlines, and cleanup after runtime errors.
- Per-sandbox operation gates and a configurable global execution limit.
- Optional warm-container inventory with readiness checks, replenishment,
  cold allocation fallback, and graceful idle-container cleanup.
- Shared container admission across creation, warm inventory, and restoration;
  startup inventory adoption and conservative accounting after uncertain errors.
- Validated, hash-addressed workspace archives and restore-time file ownership
  and permission normalization.
- Pi and Gemini integration through the remote `agentbox_exec` tool, persistent
  sessions, and paired workspace/conversation branching and continuation.
- Scripted and Gemini-generated repair experiments with fresh-container trusted
  verification and first-passing candidate selection.
- Source, patch, verification-report, and manifest export for verified Gemini
  experiments using local checkpoint archives.
- Graceful runner cancellation, child-process signal forwarding, and recovery
  of stale managed containers left in the created state.
- Application integration, HTTP, concurrency, allocation, checkpoint, repair,
  and capacity demos.
- Go race tests, TypeScript type checking and tests, Python exporter tests,
  shared Makefile checks, and GitHub Actions CI.
- MIT project license, contribution guidance, and security reporting policy.
- Reviewed repair example with baseline, rejected and selected candidates,
  a patch, trusted verifier, and a public verification summary.

### Known limitations

- Trusted local use only; the localhost API has no authentication and containers
  share the host kernel.
- Admission assumes one server per Docker daemon. Existing stopped containers
  count, and uncertain creation or removal can retain capacity.
- Checkpoints preserve workspace files only. They do not pin the image digest,
  freeze background writers, or provide a standalone portable agent environment.
- Checkpoint retention, disk usage limits, and complete crash recovery remain
  unimplemented.
- Verification demonstrates the supplied sample tasks; it is not proof of
  general correctness or tamper-proof grading.
