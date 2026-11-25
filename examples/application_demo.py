"""Minimal application integration using only Python's standard library."""

import json
import urllib.error
import urllib.request


BASE_URL = "http://127.0.0.1:8080"


class AgentBoxError(RuntimeError):
    """The server returned an unexpected HTTP status."""


def request(method, path, expected_statuses, body=None):
    data = None if body is None else json.dumps(body).encode("utf-8")
    req = urllib.request.Request(
        BASE_URL + path,
        data=data,
        method=method,
        headers={} if body is None else {"Content-Type": "application/json"},
    )
    try:
        response = urllib.request.urlopen(req, timeout=30)
    except urllib.error.HTTPError as error:
        response = error

    with response:
        payload = response.read()
        if response.status not in expected_statuses:
            message = payload.decode("utf-8", errors="replace")
            raise AgentBoxError(
                f"{method} {path}: HTTP {response.status}: {message.strip()}"
            )
        # DELETE may return either 204 or an accepted 404 with a text body.
        if method == "DELETE":
            return None
        return json.loads(payload)


def main():
    sandbox = request("POST", "/sandboxes", {201})
    sandbox_id = sandbox["id"]
    print("Created:", sandbox_id)

    try:
        result = request(
            "POST", f"/sandboxes/{sandbox_id}/exec", {200},
            {"argv": ["printf", "hello-from-my-application\n"]},
        )
        print(json.dumps(result, indent=2))
        if result["exit_code"] != 0:
            raise RuntimeError(f"Command failed: {result['stderr']}")

        # HTTP 200 means execution completed, even when the command exits 7.
        result = request(
            "POST", f"/sandboxes/{sandbox_id}/exec", {200},
            {"argv": ["sh", "-c", "printf 'example-error\\n' >&2; exit 7"]},
        )
        print(json.dumps(result, indent=2))
        print(f"Command returned {result['exit_code']}; API call succeeded")
    finally:
        # Use a new request so cleanup also runs after execution errors.
        request("DELETE", f"/sandboxes/{sandbox_id}", {204, 404})
        print("Sandbox cleanup completed")


if __name__ == "__main__":
    main()
