import assert from "node:assert/strict";
import { EventEmitter } from "node:events";
import test from "node:test";

import { createRunnerShutdown } from "./runner-shutdown.js";

for (const signal of ["SIGINT", "SIGTERM"] as const) {
  test(`${signal} requests cancellation exactly once`, () => {
    const source = new EventEmitter();
    const shutdown = createRunnerShutdown(source);

    try {
      let aborts = 0;
      shutdown.signal.addEventListener("abort", () => aborts++);
      assert.equal(shutdown.signal.aborted, false);

      source.emit(signal);
      const reason = shutdown.signal.reason;

      assert.equal(shutdown.signal.aborted, true);
      assert.ok(reason instanceof DOMException);
      assert.equal(reason.name, "AbortError");
      assert.equal(reason.message, `Received ${signal}`);

      source.emit("SIGINT");
      source.emit("SIGTERM");
      assert.equal(aborts, 1);
      assert.equal(shutdown.signal.reason, reason);
    } finally {
      shutdown.dispose();
    }
  });
}

test("dispose removes only its own listeners and is repeatable", () => {
  const source = new EventEmitter();
  let unrelatedCalls = 0;
  const unrelated = () => unrelatedCalls++;

  source.on("SIGINT", unrelated);
  const shutdown = createRunnerShutdown(source);

  shutdown.dispose();
  shutdown.dispose();

  assert.equal(source.listenerCount("SIGINT"), 1);
  assert.equal(source.listenerCount("SIGTERM"), 0);

  source.emit("SIGINT");
  source.emit("SIGTERM");
  assert.equal(unrelatedCalls, 1);
  assert.equal(shutdown.signal.aborted, false);
});
