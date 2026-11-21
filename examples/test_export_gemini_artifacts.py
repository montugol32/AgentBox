import copy
import hashlib
import io
import json
from pathlib import Path
import subprocess
import tarfile
import tempfile
import unittest
from unittest.mock import patch

import export_gemini_artifacts as exporter


class ExportTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)

        self.root = Path(temporary.name)
        self.checkpoints = self.root / "artifacts" / "checkpoints"
        self.checkpoints.mkdir(parents=True)

        root_patch = patch.object(exporter, "ROOT", self.root)
        root_patch.start()
        self.addCleanup(root_patch.stop)

    def save_source(self, source):
        content = source.encode("utf-8")
        entry = tarfile.TarInfo("workspace/add.c")
        entry.size = len(content)
        return self.save_archive([(entry, content)])

    def save_archive(self, entries):
        buffer = io.BytesIO()
        with tarfile.open(fileobj=buffer, mode="w") as archive:
            for entry, content in entries:
                archive.addfile(entry, io.BytesIO(content))

        archive_bytes = buffer.getvalue()
        checkpoint_id = hashlib.sha256(archive_bytes).hexdigest()

        path = self.checkpoints / f"{checkpoint_id}.tar"
        path.write_bytes(archive_bytes)
        return checkpoint_id

    def valid_report(self):
        self.before = "int add(int a, int b) { return a - b; }\n"
        self.sources = [
            "int add(int a, int b) { return a * b; }\n",
            "int add(int a, int b) { return a + b; }\n",
        ]
        outcomes = []
        for name, source in zip(("A", "B"), self.sources):
            checkpoint = {"workspaceCheckpointId": self.save_source(source)}
            outcomes.append({
                "name": name,
                "generation": {"checkpoint": checkpoint},
                "verification": {
                    "workspaceCheckpointId": checkpoint["workspaceCheckpointId"],
                    "passed": name == "B",
                },
            })
        return {
            "status": "verified",
            "cleanupCompleted": True,
            "baselineCheckpointId": self.save_source(self.before),
            "outcomes": outcomes,
            "selectedCandidate": "B",
            "selectedCheckpoint": copy.deepcopy(outcomes[1]["generation"]["checkpoint"]),
        }

    def run_export(self, report):
        report_path = self.root / "report.json"
        report_path.write_text(json.dumps(report) + "\n", encoding="utf-8")
        with patch.object(exporter.sys, "argv", ["export_gemini_artifacts.py", str(report_path)]):
            with patch("builtins.print"):
                exporter.main()
        return report_path

    def assert_rejected(self, report, message):
        with self.assertRaisesRegex(RuntimeError, message):
            self.run_export(report)
        self.assertEqual(list((self.root / "artifacts").glob("gemini-export-*")), [])

    def assert_patch_applies(self, before, after, patch_text):
        # Applying the patch tests its actual behavior, not just its formatting.
        with tempfile.TemporaryDirectory(dir=self.root) as directory:
            source = Path(directory) / "add.c"
            source.write_bytes(before.encode("utf-8"))
            result = subprocess.run(
                ["patch", "--batch", "--forward", "--posix", "-p1"],
                input=patch_text.encode("utf-8"), cwd=directory,
                capture_output=True, timeout=10,
            )
            self.assertEqual(result.returncode, 0, (result.stdout, result.stderr))
            self.assertEqual(source.read_bytes(), after.encode("utf-8"))

    def test_reads_source_from_matching_checkpoint(self):
        source = "int add(int a, int b) { return a + b; }\n"
        checkpoint_id = self.save_source(source)

        self.assertEqual(exporter.read_source(checkpoint_id), source)

    def test_rejects_modified_checkpoint(self):
        checkpoint_id = self.save_source("original\n")
        path = self.checkpoints / f"{checkpoint_id}.tar"
        path.write_bytes(b"modified")

        with self.assertRaisesRegex(RuntimeError, "hash mismatch"):
            exporter.read_source(checkpoint_id)

    def test_rejects_invalid_checkpoint_ids(self):
        for checkpoint_id in (None, 42, "", "a" * 63, "A" * 64, "../add.c"):
            with self.subTest(checkpoint_id=checkpoint_id):
                with self.assertRaisesRegex(RuntimeError, "Invalid checkpoint ID"):
                    exporter.read_source(checkpoint_id)

    def test_rejects_missing_source(self):
        checkpoint_id = self.save_archive([])
        with self.assertRaisesRegex(RuntimeError, "exactly one workspace/add.c"):
            exporter.read_source(checkpoint_id)

    def test_rejects_duplicate_sources(self):
        entries = []
        for content in (b"first", b"second"):
            entry = tarfile.TarInfo("workspace/add.c")
            entry.size = len(content)
            entries.append((entry, content))
        checkpoint_id = self.save_archive(entries)
        with self.assertRaisesRegex(RuntimeError, "exactly one workspace/add.c"):
            exporter.read_source(checkpoint_id)

    def test_rejects_nonregular_source(self):
        for kind in (tarfile.SYMTYPE, tarfile.LNKTYPE, tarfile.DIRTYPE):
            with self.subTest(kind=kind):
                entry = tarfile.TarInfo("workspace/add.c")
                entry.type = kind
                entry.linkname = "outside.c"
                checkpoint_id = self.save_archive([(entry, b"")])
                with self.assertRaisesRegex(RuntimeError, "must be a regular file"):
                    exporter.read_source(checkpoint_id)

    def test_exports_verified_sources_patches_and_evidence(self):
        report = self.valid_report()
        report_path = self.run_export(report)
        packages = list((self.root / "artifacts").glob("gemini-export-*"))
        self.assertEqual(len(packages), 1)
        directory = packages[0]
        self.assertEqual((directory / "before.c").read_bytes(), self.before.encode())
        self.assertEqual((directory / "verification-report.json").read_bytes(), report_path.read_bytes())
        manifest = json.loads((directory / "manifest.json").read_text())
        self.assertEqual(manifest["schemaVersion"], 1)
        self.assertEqual(manifest["sourceReport"], str(report_path))
        self.assertEqual(manifest["baselineCheckpointId"], report["baselineCheckpointId"])
        self.assertEqual(manifest["selectedCandidate"], "B")
        self.assertEqual(len(manifest["candidates"]), 2)
        for index, (outcome, source) in enumerate(zip(report["outcomes"], self.sources), 1):
            with self.subTest(candidate=outcome["name"]):
                source_file = f"candidate-{index}.c"
                patch_file = f"candidate-{index}.patch"
                self.assertEqual((directory / source_file).read_bytes(), source.encode())
                self.assertEqual(manifest["candidates"][index - 1], {
                    "name": outcome["name"],
                    "sourceFile": source_file,
                    "patchFile": patch_file,
                    "sourceSha256": hashlib.sha256(source.encode()).hexdigest(),
                    "workspaceCheckpointId": outcome["generation"]["checkpoint"]["workspaceCheckpointId"],
                    "passed": outcome["verification"]["passed"],
                })
                self.assert_patch_applies(self.before, source, (directory / patch_file).read_text())
        self.assertEqual((directory / "selected.c").read_bytes(), self.sources[1].encode())
        self.assertEqual(json.loads((directory / "selected-checkpoint.json").read_text()),
                         report["selectedCheckpoint"])
        self.assert_patch_applies(self.before, self.sources[1], (directory / "selected.patch").read_text())

    def test_rejects_unverified_reports(self):
        for status in ("failed", "canceled"):
            with self.subTest(status=status):
                report = self.valid_report()
                report["status"] = status
                self.assert_rejected(report, "Experiment is not verified")

    def test_rejects_incomplete_cleanup(self):
        report = self.valid_report()
        report["cleanupCompleted"] = False
        self.assert_rejected(report, "cleanup is incomplete")

    def test_rejects_verification_for_another_checkpoint(self):
        report = self.valid_report()
        report["outcomes"][1]["verification"]["workspaceCheckpointId"] = report["baselineCheckpointId"]
        self.assert_rejected(report, "Verification does not match")

    def test_rejects_missing_selected_candidate(self):
        report = self.valid_report()
        report["selectedCandidate"] = "missing"
        self.assert_rejected(report, "Selected candidate is missing or ambiguous")

    def test_rejects_ambiguous_selected_candidate(self):
        report = self.valid_report()
        report["outcomes"].append(copy.deepcopy(report["outcomes"][1]))
        self.assert_rejected(report, "Selected candidate is missing or ambiguous")

    def test_rejects_failed_selected_candidate(self):
        report = self.valid_report()
        report["outcomes"][1]["verification"]["passed"] = False
        self.assert_rejected(report, "Selected candidate failed")

    def test_rejects_mismatched_selected_reference(self):
        report = self.valid_report()
        report["selectedCheckpoint"] = report["outcomes"][0]["generation"]["checkpoint"]
        self.assert_rejected(report, "Selected checkpoint does not match")

    def test_modified_candidate_archive_prevents_export(self):
        report = self.valid_report()
        checkpoint_id = report["selectedCheckpoint"]["workspaceCheckpointId"]
        (self.checkpoints / f"{checkpoint_id}.tar").write_bytes(b"tampered")
        self.assert_rejected(report, "hash mismatch")

    def test_patches_preserve_source_bytes(self):
        cases = [
            ("old\n", "new\n"),
            ("old", "new"),
            ("same", "same\n"),
            ("same\n", "same"),
            ("", "new\n"),
            ("old\n", ""),
            ("unchanged\n", "unchanged\n"),
            ("", ""),
        ]
        for before, after in cases:
            with self.subTest(before=before, after=after):
                self.assert_patch_applies(before, after, exporter.make_patch(before, after))


if __name__ == "__main__":
    unittest.main()
