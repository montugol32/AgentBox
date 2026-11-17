from contextlib import ExitStack
import hashlib
import io
import json
from pathlib import Path
import re
import tarfile

from http_demo import check, execute, request


def remove_sandbox(sandbox_id):
    status, body = request("DELETE", f"/sandboxes/{sandbox_id}")
    check(
        status in (204, 404),
        f"cleanup failed for {sandbox_id}: HTTP {status}: {body!r}",
    )
    print("Removed:", sandbox_id)


def main():
    status, body = request("POST", "/sandboxes")
    check(status == 201, f"creation failed: HTTP {status}: {body!r}")

    sandbox_id = json.loads(body)["id"]
    print("Created:", sandbox_id)

    with ExitStack() as cleanup:
        cleanup.callback(remove_sandbox, sandbox_id)

        result = execute(sandbox_id, [
            "sh", "-c",
            "printf 'version-1\\n' > /workspace/demo.txt",
        ])
        check(result["exit_code"] == 0, f"write failed: {result!r}")

        status, body = request(
            "POST",
            f"/sandboxes/{sandbox_id}/checkpoints",
        )
        check(status == 201, f"checkpoint failed: HTTP {status}: {body!r}")

        checkpoint_id = json.loads(body)["id"]
        check(
            isinstance(checkpoint_id, str)
            and re.fullmatch(r"[0-9a-f]{64}", checkpoint_id) is not None,
            "invalid checkpoint ID",
        )
        print("Checkpoint:", checkpoint_id)

        # Change the live workspace after capturing it.
        result = execute(sandbox_id, [
            "sh", "-c",
            "printf 'version-2\\n' > /workspace/demo.txt",
        ])
        check(result["exit_code"] == 0, f"second write failed: {result!r}")

        result = execute(sandbox_id, ["cat", "/workspace/demo.txt"])
        check(
            result["exit_code"] == 0 and result["stdout"] == "version-2\n",
            f"live workspace content mismatch: {result!r}",
        )

        # This local smoke demo reads the server's checkpoint directory.
        root = Path(__file__).resolve().parents[1]
        checkpoint_path = (
            root / "artifacts" / "checkpoints" / f"{checkpoint_id}.tar"
        )
        archive = checkpoint_path.read_bytes()
        check(
            hashlib.sha256(archive).hexdigest() == checkpoint_id,
            "saved archive hash does not match checkpoint ID",
        )

        # Read the archive without extracting files onto the host.
        with tarfile.open(fileobj=io.BytesIO(archive), mode="r:") as saved:
            member = saved.getmember("workspace/demo.txt")
            check(member.isfile(), "checkpoint entry is not a regular file")

            content = saved.extractfile(member)
            check(content is not None, "checkpoint file cannot be read")
            with content:
                check(
                    content.read() == b"version-1\n",
                    "checkpoint did not preserve version-1",
                )

        print("PASS: saved checkpoint hash matches its ID")
        print("PASS: checkpoint retains version-1; live workspace has version-2")

        status, body = request("POST", f"/checkpoints/{checkpoint_id}/restore")
        check(status == 201, f"restore failed: HTTP {status}: {body!r}")

        restored = json.loads(body)
        restored_id = restored["id"]
        cleanup.callback(remove_sandbox, restored_id)

        check(
            isinstance(restored_id, str)
            and re.fullmatch(r"[0-9a-f]{64}", restored_id) is not None,
            "invalid restored sandbox ID",
        )
        check(restored_id != sandbox_id, "restore reused the original sandbox")
        check(restored["status"] == "running", "restored sandbox is not running")
        print("Restored:", restored_id)

        result = execute(restored_id, ["cat", "/workspace/demo.txt"])
        check(
            result["exit_code"] == 0 and result["stdout"] == "version-1\n",
            f"restored content mismatch: {result!r}",
        )
        print("PASS: HTTP restore recovers version-1")

        # Writing as the normal sandbox user checks restored permissions.
        result = execute(restored_id, [
            "sh", "-c",
            "printf 'restored-only\\n' > /workspace/demo.txt"
            " && cat /workspace/demo.txt",
        ])
        check(
            result["exit_code"] == 0 and result["stdout"] == "restored-only\n",
            f"restored workspace is not writable: {result!r}",
        )

        result = execute(sandbox_id, ["cat", "/workspace/demo.txt"])
        check(
            result["exit_code"] == 0 and result["stdout"] == "version-2\n",
            f"original workspace changed: {result!r}",
        )
        print("PASS: restored workspace is writable and isolated")

    print("PASS: HTTP checkpoint and restore completed; cleanup finished")


if __name__ == "__main__":
    main()
