import type { ChildProcess } from "node:child_process";

export function waitForRunner(
  child: ChildProcess,
  signal?: AbortSignal,
): Promise<void> {
  return new Promise((resolve, reject) => {
    const errors: unknown[] = [];
    let canceled = false;
    let cancellationReason: unknown;

    const onError = (error: Error) => {
      // Keep waiting for close even when the process reports an error.
      errors.push(error);
    };

    const onAbort = () => {
      if (canceled) return;
      canceled = true;
      cancellationReason = signal?.reason ??
        new DOMException("Candidate canceled", "AbortError");
      try {
        child.kill("SIGTERM");
      } catch (error) {
        errors.push(error);
      }
    };

    const onClose = (code: number | null, exitSignal: NodeJS.Signals | null) => {
      child.off("error", onError);
      signal?.removeEventListener("abort", onAbort);

      if (canceled) {
        reject(errors.length > 0
          ? new AggregateError([cancellationReason, ...errors], "Candidate cancellation failed")
          : cancellationReason);
        return;
      }
      if (errors.length > 0) {
        reject(errors.length === 1 ? errors[0] : new AggregateError(errors, "Candidate runner failed"));
        return;
      }
      if (code !== 0) {
        reject(new Error(`Candidate runner failed: code=${code}, signal=${exitSignal}`));
        return;
      }
      resolve();
    };

    child.on("error", onError);
    child.once("close", onClose);
    signal?.addEventListener("abort", onAbort, { once: true });
    if (signal?.aborted) onAbort();
  });
}
