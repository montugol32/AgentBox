# Architecture

[Project overview](../README.md)

The Go server owns Docker operations and workspace checkpoint storage. Applications
call the HTTP API directly; the optional TypeScript runner connects Pi and Gemini
through the `agentbox_exec` tool.

```mermaid
flowchart LR
    Client[Application or agent runner] --> API[Go HTTP API]
    API --> Runtime[Docker runtime]
    Runtime --> Sandbox[Sandbox workspace and processes]
    API --> Store[Workspace checkpoint store]
```

The runtime executes an executable and its arguments. Build systems, language
runtimes, and task-specific verifiers come from the workload and sandbox image.
See [runtime images](operations.md#runtime-images-and-language-support) for
using a different toolchain.

## Repair experiment

1. Create a baseline workspace and confirm that it fails the task verification checks.
2. Capture the workspace together with a saved agent conversation position.
3. Restore the same baseline into separate workspace and conversation branches.
4. Generate repair candidates using different instructions.
5. Capture each candidate and verify its saved workspace in a fresh container.
6. Select the first passing candidate in input order.
7. Publish results and references only after successful cleanup.

The Python repair demo provides a simpler repair-and-verification workflow.
The scripted C demo exercises branching and selection without model calls.

## Design decisions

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
