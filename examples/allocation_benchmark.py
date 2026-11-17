import json
import statistics
import tempfile
import time
from datetime import datetime, timezone
from pathlib import Path

from http_demo import check, execute, request, request_with_headers


def main():
    samples = {"warm": [], "cold": []}

    for index in range(10):
        started = time.monotonic()
        status, body, headers = request_with_headers("POST", "/sandboxes")
        elapsed_ms = (time.monotonic() - started) * 1000

        check(
            status == 201,
            f"creation failed: HTTP {status}: {body!r}",
        )
        sandbox_id = json.loads(body)["id"]

        try:
            source = headers.get("x-agentbox-allocation-source")
            check(
                source in samples,
                f"missing or invalid allocation source: {source!r}",
            )

            # Probe and cleanup remain outside the allocation measurement.
            result = execute(sandbox_id, ["true"])
            check(result["exit_code"] == 0, "readiness probe failed")

            samples[source].append(elapsed_ms)
            print(
                f"Allocation {index + 1}: "
                f"source={source}, latency={elapsed_ms:.2f} ms",
                flush=True,
            )

        finally:
            cleanup_status, cleanup_body = request(
                "DELETE", f"/sandboxes/{sandbox_id}",
            )
            check(
                cleanup_status in (204, 404),
                f"cleanup failed: HTTP {cleanup_status}: "
                f"{cleanup_body!r}",
            )

    for source, values in samples.items():
        print(f"\n{source.upper()} samples: {len(values)}")
        if not values:
            continue

        print(f"Minimum: {min(values):.2f} ms")
        print(f"Median:  {statistics.median(values):.2f} ms")
        print(f"Maximum: {max(values):.2f} ms")

    summary = {}

    for source, values in samples.items():
        summary[source] = {
            "count": len(values),
            "minimum_ms": min(values) if values else None,
            "median_ms": statistics.median(values) if values else None,
            "maximum_ms": max(values) if values else None,
        }

    report = {
        "schema_version": 1,
        "recorded_at_utc": datetime.now(timezone.utc).isoformat(),
        "measurement": "allocation_http_round_trip",
        "classification": "X-AgentBox-Allocation-Source",
        "samples_ms": samples,
        "summary": summary,
    }

    artifact_root = Path(__file__).resolve().parents[1] / "artifacts"
    artifact_root.mkdir(exist_ok=True)

    artifact_dir = Path(tempfile.mkdtemp(
        prefix="allocation-",
        dir=artifact_root,
    ))

    report_path = artifact_dir / "report.json"
    report_path.write_text(
        json.dumps(report, indent=2) + "\n",
        encoding="utf-8",
    )
    print(f"\nReport saved: {report_path}")


if __name__ == "__main__":
    main()
