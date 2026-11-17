import json
import time
from concurrent.futures import ThreadPoolExecutor
from contextlib import ExitStack

from http_demo import check, execute, request


def remove_sandbox(sandbox_id):
    status, body = request("DELETE", f"/sandboxes/{sandbox_id}")
    check(
        status in (204, 404),
        f"cleanup failed: HTTP {status}: {body!r}",
    )
    print("Removed:", sandbox_id)


def run_command(sandbox_id, marker):
    # Both sandboxes use the same path but should keep separate contents.
    return execute(sandbox_id, [
        "sh",
        "-c",
        'printf "%s" "$1" > /workspace/marker.txt && '
        'sleep 2 && cat /workspace/marker.txt',
        "concurrency-demo",
        marker,
    ])


def main():
    with ExitStack() as cleanup:
        sandbox_ids = []

        for _ in range(2):
            status, body = request("POST", "/sandboxes")
            check(
                status == 201,
                f"creation failed: HTTP {status}: {body!r}",
            )

            sandbox_id = json.loads(body)["id"]
            cleanup.callback(remove_sandbox, sandbox_id)
            sandbox_ids.append(sandbox_id)
            print("Created:", sandbox_id)

        started = time.monotonic()

        with ThreadPoolExecutor(max_workers=2) as pool:
            future_a = pool.submit(run_command, sandbox_ids[0], "sandbox-A")
            future_b = pool.submit(run_command, sandbox_ids[1], "sandbox-B")

            result_a = future_a.result()
            result_b = future_b.result()

        elapsed = time.monotonic() - started

        for marker, result in [
            ("sandbox-A", result_a),
            ("sandbox-B", result_b),
        ]:
            check(result["exit_code"] == 0, f"{marker}: command failed")
            check(result["stdout"] == marker, f"{marker}: wrong file contents")
            check(result["stderr"] == "", f"{marker}: unexpected stderr")
            print(f"{marker}: {result['stdout']}")

        # Timing is diagnostic rather than a machine-dependent assertion.
        print(f"Concurrent execution elapsed: {elapsed:.2f}s")

    print("PASS: both commands succeeded, files stayed separate, cleanup completed")


if __name__ == "__main__":
    main()
