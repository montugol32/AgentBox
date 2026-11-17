interface SignalSource {
  on(signal: "SIGINT" | "SIGTERM", listener: () => void): unknown;
  off(signal: "SIGINT" | "SIGTERM", listener: () => void): unknown;
}

export function createRunnerShutdown(source: SignalSource = process) {
  const controller = new AbortController();

  const onInterrupt = () => {
    controller.abort(new DOMException("Received SIGINT", "AbortError"));
  };
  const onTerminate = () => {
    controller.abort(new DOMException("Received SIGTERM", "AbortError"));
  };

  source.on("SIGINT", onInterrupt);
  source.on("SIGTERM", onTerminate);

  return {
    signal: controller.signal,
    dispose() {
      source.off("SIGINT", onInterrupt);
      source.off("SIGTERM", onTerminate);
    },
  };
}
