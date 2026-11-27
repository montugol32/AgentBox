# Verified repair example

This example records a completed AgentBox repair experiment from a fresh-clone
onboarding run. Candidates were **scripted**; the run made no model requests.
The baseline and each saved candidate were compiled and tested in separate
fresh verification containers using the same host-controlled harness.

The task was to make `add(a, b)` return the sum whenever that sum fits in `int`.

| Implementation | Behavior | Compile exit | Test exit | Result |
| --- | --- | --- | --- | --- |
| Baseline | Subtracts the inputs | 0 | 1 | Failed |
| Candidate A | Multiplies the inputs | 0 | 1 | Rejected |
| Candidate B | Adds the inputs | 0 | 0 | Selected; ten cases passed |

Selection used the first passing candidate in input order. Sandbox cleanup
completed before the success report was published. Passing these tests does
not prove correctness for every implementation or provide tamper-proof grading
of adversarial programs.

## Files

- [before.c](before.c): the broken baseline.
- [rejected.c](rejected.c): candidate A.
- [after.c](after.c): selected candidate B.
- [selected.patch](selected.patch): changes from the baseline to candidate B.
- [trusted-verifier.c](trusted-verifier.c): the ten-case verification harness.
- [verification-summary.json](verification-summary.json): results and source hashes
  derived from the completed experiment report.

The public sources were checked against their original hash-addressed workspace
archives. The harness hash matches the original report. The summary omits local
filesystem paths, sandbox IDs, checkpoint references, and conversation sessions.
It is a portable example of the code and results, not a resumable agent bundle.

## Reproduce the workflow

From the repository root, with Docker running:

```bash
make image
make server
```

In another terminal, from the repository root:

```bash
npm --prefix agent/pi-runner ci
make demo-c
```

The demo creates its own baseline, evaluates both candidates, and writes a new
report under `artifacts/c-repair-experiment-*`. It does not need these original
run artifacts or a Gemini key. See the [experiment guide](../../experiments.md#c-repair-branching-demo)
for details.

## Check the saved repair locally

With a C compiler installed, run this from the repository root:

```bash
(
  set -eu
  SAMPLE_DIR="docs/examples/verified-repair"
  BUILD_DIR=$(mktemp -d)
  trap 'rm -rf "$BUILD_DIR"' EXIT

  cc -std=c11 -Wall -Wextra -Werror \
    "$SAMPLE_DIR/after.c" "$SAMPLE_DIR/trusted-verifier.c" \
    -o "$BUILD_DIR/check"
  "$BUILD_DIR/check"
)
```

Expected output is `PASS: 10 cases`. This optional host check verifies the saved
source and harness; the original experiment results came from fresh containers.

C keeps this example small. AgentBox executes command argument arrays inside
its sandbox image; other workloads use images with their required toolchains.
See [language support](../../operations.md#runtime-images-and-language-support).
