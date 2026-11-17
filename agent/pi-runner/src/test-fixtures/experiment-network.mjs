import fs from "node:fs/promises";
import { syncBuiltinESMExports } from "node:module";
import { join } from "node:path";
import { notify, waitForSignal } from "./runner-network.mjs";

// Redirect experiment artifacts into the test's temporary directory.
const originalMkdtemp = fs.mkdtemp.bind(fs);
fs.mkdtemp = async (...args) => {
  if (String(args[0]).endsWith("gemini-experiment-")) {
    args[0] = join(process.env.AGENTBOX_TEST_ARTIFACTS_PARENT, "experiment-");
    const result = await originalMkdtemp(...args);
    notify({ type: "experiment-directory", path: result });
    return result;
  }
  return originalMkdtemp(...args);
};

const originalRename = fs.rename.bind(fs);
let pausedReport = false;
fs.rename = async (...args) => {
  const result = await originalRename(...args);
  if (!pausedReport && process.env.AGENTBOX_TEST_PAUSE === "report-publication" &&
      String(args[1]).endsWith("/report.json")) {
    pausedReport = true;
    notify({ type: "report-published" });
    await waitForSignal();
  }
  return result;
};
syncBuiltinESMExports();
