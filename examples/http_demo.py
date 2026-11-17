import json
import urllib.error
import urllib.request

BASE_URL = "http://127.0.0.1:8080"


def request_with_headers(method, path, body=None):
    data = None if body is None else json.dumps(body).encode()

    req = urllib.request.Request(
        BASE_URL + path,
        data=data,
        method=method,
        headers={"Content-Type": "application/json"},
    )

    try:
        response = urllib.request.urlopen(req, timeout=30)
    except urllib.error.HTTPError as error:
        response = error

    with response:
        headers = {
            name.lower(): value
            for name, value in response.headers.items()
        }
        return response.status, response.read(), headers


def request(method, path, body=None):
    status, response_body, _ = request_with_headers(method, path, body)
    return status, response_body


def check(condition, message):
    if not condition:
        raise RuntimeError(message)


def execute(sandbox_id, argv):
    status, body = request(
        "POST",
        f"/sandboxes/{sandbox_id}/exec",
        {"argv": argv},
    )
    check(status == 200, f"execution failed: HTTP {status}: {body!r}")
    return json.loads(body)


def main():
    status, body = request("POST", "/sandboxes")
    check(status == 201, f"creation failed: HTTP {status}: {body!r}")

    sandbox_id = json.loads(body)["id"]
    print("Created:", sandbox_id)

    try:
        # Separate executions share the same container filesystem.
        result = execute(sandbox_id, [
            "sh", "-c", "printf 'persistent data' > /tmp/demo.txt",
        ])
        check(result["exit_code"] == 0, "file write failed")

        result = execute(sandbox_id, ["cat", "/tmp/demo.txt"])
        check(result["exit_code"] == 0, "file read failed")
        check(result["stdout"] == "persistent data", "file content differs")
        print("PASS: files persist between executions")

        # A nonzero command exit is still an HTTP success.
        result = execute(sandbox_id, [
            "sh", "-c", "echo problem >&2; exit 7",
        ])
        check(result["exit_code"] == 7, "wrong command exit code")
        check(result["stderr"] == "problem\n", "stderr was not captured")
        print("PASS: stderr and nonzero exit code")

        # Retain only the configured output limit.
        result = execute(sandbox_id, [
            "head", "-c", "1048577", "/dev/zero",
        ])
        check(len(result["stdout"]) == 1048576, "wrong output limit")
        check(result["stdout_truncated"] is True, "missing truncation flag")
        check(result["exit_code"] == 0, "output command failed")
        print("PASS: output truncation")

        # Invalid input must not destroy the sandbox.
        status, _ = request(
            "POST",
            f"/sandboxes/{sandbox_id}/exec",
            {"argv": []},
        )
        check(status == 400, f"invalid input returned HTTP {status}")

        result = execute(sandbox_id, ["cat", "/tmp/demo.txt"])
        check(result["stdout"] == "persistent data", "sandbox was not preserved")
        print("PASS: validation preserves sandbox")

        # A real deadline should retire the sandbox.
        print("Testing execution timeout; this takes about ten seconds...")
        status, body = request(
            "POST",
            f"/sandboxes/{sandbox_id}/exec",
            {"argv": ["sleep", "30"]},
        )
        check(status == 504, f"expected timeout, got HTTP {status}: {body!r}")

        status, _ = request(
            "POST",
            f"/sandboxes/{sandbox_id}/exec",
            {"argv": ["echo", "still here?"]},
        )
        check(status == 404, f"timed-out sandbox still accessible: HTTP {status}")
        print("PASS: timeout retires sandbox")

    finally:
        status, body = request("DELETE", f"/sandboxes/{sandbox_id}")
        check(
            status in (204, 404),
            f"cleanup failed: HTTP {status}: {body!r}",
        )

    print("All end-to-end checks passed.")


if __name__ == "__main__":
    main()
