# Application integration

[Project overview](../README.md)

Commands assume the repository root unless a different working directory is shown.

## Use AgentBox from your application

Build the sandbox image and start the server using the
[local setup guide](operations.md#run-locally).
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

See [application_demo.py](../examples/application_demo.py) for the complete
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
[Workspace checkpoints and restoration](checkpoints.md#workspace-checkpoints-and-restoration).
