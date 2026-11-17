import difflib
import hashlib
import io
import json
from pathlib import Path
import re
import sys
import tarfile
import tempfile


ROOT = Path(__file__).resolve().parents[1]


def check(condition, message):
    if not condition:
        raise RuntimeError(message)


def read_source(checkpoint_id):
    check(
        isinstance(checkpoint_id, str)
        and re.fullmatch(r"[a-f0-9]{64}", checkpoint_id) is not None,
        "Invalid checkpoint ID",
    )

    path = ROOT / "artifacts" / "checkpoints" / f"{checkpoint_id}.tar"
    archive = path.read_bytes()
    check(
        hashlib.sha256(archive).hexdigest() == checkpoint_id,
        f"Checkpoint hash mismatch: {checkpoint_id}",
    )

    # Read one regular file; never extract archive paths onto the host.
    with tarfile.open(fileobj=io.BytesIO(archive), mode="r:") as saved:
        matches = [
            member for member in saved.getmembers()
            if member.name == "workspace/add.c"
        ]
        check(len(matches) == 1, "Expected exactly one workspace/add.c")
        check(matches[0].isfile(), "add.c must be a regular file")

        content = saved.extractfile(matches[0])
        check(content is not None, "Could not read add.c")
        with content:
            return content.read().decode("utf-8")


def make_patch(before, after):
    lines = difflib.unified_diff(
        before.splitlines(keepends=True),
        after.splitlines(keepends=True),
        fromfile="a/add.c",
        tofile="b/add.c",
    )

    # Preserve whether each file ends with a newline.
    return "".join(
        line if line.endswith("\n")
        else line + "\n\\ No newline at end of file\n"
        for line in lines
    )


def main():
    check(len(sys.argv) == 2, "Usage: export_gemini_artifacts.py <report.json>")
    report_path = Path(sys.argv[1]).resolve()
    report_bytes = report_path.read_bytes()
    report = json.loads(report_bytes)

    check(report["status"] == "verified", "Experiment is not verified")
    check(report["cleanupCompleted"] is True, "Experiment cleanup is incomplete")
    before = read_source(report["baselineCheckpointId"])
    candidates = []

    for outcome in report["outcomes"]:
        checkpoint = outcome["generation"]["checkpoint"]
        checkpoint_id = checkpoint["workspaceCheckpointId"]
        check(
            outcome["verification"]["workspaceCheckpointId"] == checkpoint_id,
            "Verification does not match candidate checkpoint",
        )
        source = read_source(checkpoint_id)
        candidates.append((outcome, source, make_patch(before, source)))

    selected = [
        item for item in candidates
        if item[0]["name"] == report["selectedCandidate"]
    ]
    check(len(selected) == 1, "Selected candidate is missing or ambiguous")
    winner, winner_source, winner_patch = selected[0]
    check(winner["verification"]["passed"] is True, "Selected candidate failed")
    check(
        winner["generation"]["checkpoint"] == report["selectedCheckpoint"],
        "Selected checkpoint does not match the winning candidate",
    )

    directory = Path(tempfile.mkdtemp(prefix="gemini-export-", dir=ROOT / "artifacts"))
    (directory / "before.c").write_text(before, encoding="utf-8")
    (directory / "verification-report.json").write_bytes(report_bytes)

    exported = []
    for index, (outcome, source, patch) in enumerate(candidates, 1):
        prefix = f"candidate-{index}"
        (directory / f"{prefix}.c").write_text(source, encoding="utf-8")
        (directory / f"{prefix}.patch").write_text(patch, encoding="utf-8")
        exported.append({
            "name": outcome["name"],
            "sourceFile": f"{prefix}.c",
            "patchFile": f"{prefix}.patch",
            "sourceSha256": hashlib.sha256(source.encode("utf-8")).hexdigest(),
            "workspaceCheckpointId": outcome["generation"]["checkpoint"]["workspaceCheckpointId"],
            "passed": outcome["verification"]["passed"],
        })

    (directory / "selected.c").write_text(winner_source, encoding="utf-8")
    (directory / "selected.patch").write_text(winner_patch, encoding="utf-8")
    (directory / "selected-checkpoint.json").write_text(
        json.dumps(report["selectedCheckpoint"], indent=2) + "\n", encoding="utf-8",
    )

    # A completed manifest is written only after the package files exist.
    (directory / "manifest.json").write_text(json.dumps({
        "schemaVersion": 1,
        "sourceReport": str(report_path),
        "baselineCheckpointId": report["baselineCheckpointId"],
        "selectedCandidate": report["selectedCandidate"],
        "candidates": exported,
    }, indent=2) + "\n", encoding="utf-8")

    print("PASS: exported checkpoint sources, patches, and verification evidence")
    print("Package:", directory)


if __name__ == "__main__":
    main()
