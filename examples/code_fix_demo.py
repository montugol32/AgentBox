import difflib
import json
import tempfile
import subprocess
from pathlib import Path

from http_demo import check, execute, request


BROKEN_SOURCE = """\
int add(int a, int b) {
    return a - b;
}
"""

VERIFIER_SOURCE = r"""
#include <stdio.h>

int add(int a, int b);

int main(void) {
    struct {
        int a;
        int b;
        int expected;
    } cases[] = {
        {2, 3, 5},
        {-2, 3, 1},
        {0, 0, 0},
    };

    int failures = 0;

    for (size_t i = 0; i < sizeof cases / sizeof cases[0]; ++i) {
        int actual = add(cases[i].a, cases[i].b);
        int passed = actual == cases[i].expected;

        printf(
            "add(%d, %d): expected %d, got %d - %s\n",
            cases[i].a,
            cases[i].b,
            cases[i].expected,
            actual,
            passed ? "PASS" : "FAIL"
        );

        if (!passed) {
            failures++;
        }
    }

    printf("Failures: %d\n", failures);
    return failures == 0 ? 0 : 1;
}
"""


def write_file(sandbox_id, path, content):
    # Pass the path and content as quoted shell arguments.
    result = execute(sandbox_id, [
        "sh",
        "-c",
        'printf "%s" "$2" > "$1"',
        "write-file",
        path,
        content,
    ])
    check(
        result["exit_code"] == 0,
        f"could not write {path}: {result['stderr']}",
    )


def compile_program(sandbox_id):
    result = execute(sandbox_id, [
        "cc",
        "-Wall",
        "-Wextra",
        "-Werror",
        "/workspace/add.c",
        "/workspace/verifier.c",
        "-o",
        "/workspace/check",
    ])
    check(
        result["exit_code"] == 0,
        f"compilation failed: {result['stderr']}",
    )


def save_json(path, data):
    path.write_text(
        json.dumps(data, indent=2) + "\n",
        encoding="utf-8",
    )


def read_file(sandbox_id, path):
    result = execute(sandbox_id, ["cat", path])
    check(result["exit_code"] == 0, f"could not read {path}")
    check(not result["stdout_truncated"], f"file capture truncated: {path}")
    return result["stdout"]

def run_repair_agent(sandbox_id, artifact_dir):
    runner_dir = (
        Path(__file__).resolve().parents[1] / "agent" / "pi-runner"
    )

    with (
        (artifact_dir / "agent.stdout.log").open(
            "w", encoding="utf-8",
        ) as stdout,
        (artifact_dir / "agent.stderr.log").open(
            "w", encoding="utf-8",
        ) as stderr,
    ):
        completed = subprocess.run(
            [
                "node",
                "--import",
                "tsx",
                "src/agent-smoke.ts",
                "--repair",
                sandbox_id,
            ],
            cwd=runner_dir,
            stdout=stdout,
            stderr=stderr,
            timeout=300,
        )

    check(
        completed.returncode == 0,
        f"agent failed; inspect logs in {artifact_dir}",
    )


def verify_candidate(source, artifact_dir):
    status, body = request("POST", "/sandboxes")
    check(status == 201, f"verification sandbox creation failed: {status}")
    verifier_id = json.loads(body)["id"]

    try:
        write_file(verifier_id, "/workspace/add.c", source)
        write_file(verifier_id, "/workspace/verifier.c", VERIFIER_SOURCE)

        compile_program(verifier_id)

        result = execute(verifier_id, ["/workspace/check"])
        save_json(artifact_dir / "after.json", result)
        return result
    finally:
        status, body = request("DELETE", f"/sandboxes/{verifier_id}")
        check(
            status in (204, 404),
            f"verification sandbox cleanup failed: {status}: {body!r}",
        )


def main():
    artifacts_root = Path(__file__).resolve().parents[1] / "artifacts"
    artifacts_root.mkdir(exist_ok=True)

    artifact_dir = Path(tempfile.mkdtemp(
        prefix="code-fix-",
        dir=artifacts_root,
    ))
    print("Artifacts:", artifact_dir)

    status, body = request("POST", "/sandboxes")
    check(status == 201, f"creation failed: HTTP {status}: {body!r}")
    sandbox_id = json.loads(body)["id"]

    try:
        write_file(sandbox_id, "/workspace/add.c", BROKEN_SOURCE)
        write_file(sandbox_id, "/workspace/verifier.c", VERIFIER_SOURCE)

        before_source = read_file(sandbox_id, "/workspace/add.c")
        (artifact_dir / "before.c").write_text(
            before_source, encoding="utf-8",
        )
        (artifact_dir / "verifier.c").write_text(
            VERIFIER_SOURCE, encoding="utf-8",
        )

        compile_program(sandbox_id)

        before_result = execute(sandbox_id, ["/workspace/check"])
        save_json(artifact_dir / "before.json", before_result)
        check(
            before_result["exit_code"] == 1,
            "expected the original test to fail",
        )
        print("Before fix:\n" + before_result["stdout"])

        print("Gemini is inspecting and repairing the implementation...")
        run_repair_agent(sandbox_id, artifact_dir)

        after_source = read_file(sandbox_id, "/workspace/add.c")
        (artifact_dir / "after.c").write_text(
            after_source, encoding="utf-8",
        )

        patch = "".join(difflib.unified_diff(
            before_source.splitlines(keepends=True),
            after_source.splitlines(keepends=True),
            fromfile="a/add.c",
            tofile="b/add.c",
        ))
        check(bool(patch), "repair produced no source changes")
        (artifact_dir / "repair.patch").write_text(
            patch, encoding="utf-8",
        )

        # Detect verifier changes before evaluating the repaired implementation.
        actual_verifier = read_file(sandbox_id, "/workspace/verifier.c")
        check(actual_verifier == VERIFIER_SOURCE, "verifier was modified")

        after_result = verify_candidate(after_source, artifact_dir)

        check(
            after_result["exit_code"] == 0,
            "independent verification failed",
        )
        print("Independent verification:\n" + after_result["stdout"])

    finally:
        cleanup_status, cleanup_body = request(
            "DELETE",
            f"/sandboxes/{sandbox_id}",
        )
        check(
            cleanup_status in (204, 404),
            f"cleanup failed: {cleanup_status}: {cleanup_body!r}",
        )

    # Publish a success report only after verification and cleanup both succeed.
    save_json(artifact_dir / "report.json", {
        "schema_version": 1,
        "sandbox_id": sandbox_id,
        "status": "verified",
        "before_exit_code": before_result["exit_code"],
        "after_exit_code": after_result["exit_code"],
        "cleanup_http_status": cleanup_status,
        "repair_method": "gemini-pi",
        "verification": "fresh_sandbox",
    })

    print("PASS: repair verified; artifacts saved")


if __name__ == "__main__":
    main()
