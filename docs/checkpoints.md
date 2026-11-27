# Workspace and agent checkpoints

[Project overview](../README.md)

Commands assume the repository root unless a different working directory is shown.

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
