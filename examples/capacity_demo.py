"""Check admission with a known number of free slots and the warm pool disabled."""

import argparse
from contextlib import ExitStack
import json

from http_demo import check, execute, request


def remove(sandbox_id):
    status, body = request("DELETE", f"/sandboxes/{sandbox_id}")
    check(status in (204, 404), f"cleanup failed: HTTP {status}: {body!r}")
    print("Removed:", sandbox_id)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("available_slots", type=int, help="expected free slots, from 1 to 32")
    args = parser.parse_args()
    if not 1 <= args.available_slots <= 32:
        parser.error("available_slots must be from 1 to 32")

    with ExitStack() as cleanup:
        sandboxes = []
        for _ in range(args.available_slots):
            status, body = request("POST", "/sandboxes")
            check(status == 201, f"creation failed: HTTP {status}: {body!r}; check existing inventory")
            sandbox_id = json.loads(body)["id"]
            cleanup.callback(remove, sandbox_id)
            sandboxes.append(sandbox_id)
            print("Created:", sandbox_id)

        status, body = request("POST", "/sandboxes")
        if status == 201:
            cleanup.callback(remove, json.loads(body)["id"])
        check(status == 503, f"expected full capacity, got HTTP {status}: {body!r}")
        print("PASS: creation rejected at capacity")

        result = execute(sandboxes[0], ["printf", "execution-still-works\n"])
        check(result["exit_code"] == 0, "execution failed at capacity")
        check(result["stdout"] == "execution-still-works\n", "unexpected execution output")
        print("PASS: existing sandbox executes at capacity")

        result = execute(sandboxes[0], ["sh", "-c", "exit 7"])
        check(result["exit_code"] == 7, "nonzero exit was not returned")
        status, body = request("POST", "/sandboxes")
        if status == 201:
            cleanup.callback(remove, json.loads(body)["id"])
        check(status == 503, "nonzero exit incorrectly released container capacity")
        print("PASS: nonzero exit preserves its reservation")

        status, body = request("POST", f"/sandboxes/{sandboxes[0]}/checkpoints")
        check(status == 201, f"checkpoint failed: HTTP {status}: {body!r}")
        checkpoint_id = json.loads(body)["id"]

        status, body = request("POST", f"/checkpoints/{checkpoint_id}/restore")
        if status == 201:
            cleanup.callback(remove, json.loads(body)["id"])
        check(status == 503, f"restore bypassed capacity: HTTP {status}: {body!r}")
        print("PASS: restoration rejected at capacity")

        remove(sandboxes[-1])
        status, body = request("POST", f"/checkpoints/{checkpoint_id}/restore")
        check(status == 201, f"restore after removal failed: HTTP {status}: {body!r}")
        restored_id = json.loads(body)["id"]
        cleanup.callback(remove, restored_id)
        print("Restored:", restored_id)
        print("PASS: confirmed removal makes capacity available for restoration")

    print("PASS: capacity checks and sandbox cleanup completed")


if __name__ == "__main__":
    main()
