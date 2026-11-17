import assert from "node:assert/strict";
import type { ChildProcess } from "node:child_process";
import { EventEmitter, getEventListeners } from "node:events";
import test from "node:test";

import { waitForRunner } from "./wait-for-runner.js";

function fakeChild() {
  const events = new EventEmitter();
  const signals: string[] = [];
  const child = Object.assign(events, {
    kill(signal = "SIGTERM") {
      signals.push(signal);
      return true;
    },
  });
  return {
    events,
    signals,
    // The helper reads only event methods and kill().
    child: child as unknown as ChildProcess,
  };
}

test("normal exit succeeds and nonzero or signal exits fail", async () => {
  for (const [code, signal] of [[0, null], [7, null], [null, "SIGTERM"]] as const) {
    const fake = fakeChild();
    const waiting = waitForRunner(fake.child);
    fake.events.emit("close", code, signal);
    if (code === 0) await waiting;
    else await assert.rejects(waiting, /Candidate runner failed/);
    assert.deepEqual(fake.signals, []);
  }
});

test("cancellation sends SIGTERM but waits for child close", async () => {
  const fake = fakeChild();
  const controller = new AbortController();
  const reason = new DOMException("Experiment canceled", "AbortError");
  const waiting = waitForRunner(fake.child, controller.signal);
  let settled = false;
  void waiting.then(
    () => { settled = true; },
    () => { settled = true; },
  );

  controller.abort(reason);
  await Promise.resolve();
  assert.deepEqual(fake.signals, ["SIGTERM"]);
  assert.equal(settled, false, "Parent returned before child cleanup finished");

  // A zero exit must not make a canceled candidate acceptable.
  fake.events.emit("close", 0, null);
  await assert.rejects(waiting, (error: unknown) => error === reason);
});

test("already canceled signals still terminate and wait for the child", async () => {
  const fake = fakeChild();
  const controller = new AbortController();
  const reason = new Error("Already canceled");
  controller.abort(reason);
  const waiting = waitForRunner(fake.child, controller.signal);
  assert.deepEqual(fake.signals, ["SIGTERM"]);
  fake.events.emit("close", null, "SIGTERM");
  await assert.rejects(waiting, (error: unknown) => error === reason);
});

test("process errors are preserved after waiting for close", async () => {
  const fake = fakeChild();
  const failure = new Error("Spawn failed");
  const waiting = waitForRunner(fake.child);
  let settled = false;
  void waiting.catch(() => { settled = true; });

  fake.events.emit("error", failure);
  await Promise.resolve();
  assert.equal(settled, false);
  fake.events.emit("close", -1, null);
  await assert.rejects(waiting, (error: unknown) => error === failure);
});

test("cancellation and process errors are both preserved", async () => {
  const fake = fakeChild();
  const controller = new AbortController();
  const reason = new Error("Canceled");
  const failure = new Error("Process error");
  const waiting = waitForRunner(fake.child, controller.signal);

  controller.abort(reason);
  fake.events.emit("error", failure);
  fake.events.emit("close", 1, null);
  await assert.rejects(waiting, (error: unknown) => {
    assert.ok(error instanceof AggregateError);
    assert.deepEqual(error.errors, [reason, failure]);
    return true;
  });
});

test("close removes owned listeners and late cancellation does not kill", async () => {
  const fake = fakeChild();
  const controller = new AbortController();
  const unrelated = () => {};
  fake.events.on("error", unrelated);
  controller.signal.addEventListener("abort", unrelated);

  const waiting = waitForRunner(fake.child, controller.signal);
  fake.events.emit("close", 0, null);
  await waiting;

  assert.deepEqual(fake.events.listeners("error"), [unrelated]);
  assert.equal(fake.events.listenerCount("close"), 0);
  assert.deepEqual(getEventListeners(controller.signal, "abort"), [unrelated]);
  controller.abort();
  assert.deepEqual(fake.signals, []);
});

test("signal delivery errors are preserved without returning before close", async () => {
  const fake = fakeChild();
  const controller = new AbortController();
  const reason = new Error("Canceled");
  const deliveryError = new Error("Signal delivery failed");
  fake.child.kill = () => { throw deliveryError; };
  const waiting = waitForRunner(fake.child, controller.signal);
  let settled = false;
  void waiting.then(() => { settled = true; }, () => { settled = true; });
  controller.abort(reason);
  await Promise.resolve();
  assert.equal(settled, false);
  fake.events.emit("close", 1, null);
  await assert.rejects(waiting, (error: unknown) => {
    assert.ok(error instanceof AggregateError);
    assert.deepEqual(error.errors, [reason, deliveryError]);
    return true;
  });
});

test("an exit racing signal delivery still waits for close and rejects cancellation", async () => {
  const fake = fakeChild();
  const controller = new AbortController();
  const reason = new Error("Canceled");
  fake.child.kill = () => false;
  const waiting = waitForRunner(fake.child, controller.signal);
  controller.abort(reason);
  fake.events.emit("close", 0, null);
  await assert.rejects(waiting, (error: unknown) => error === reason);
});

test("multiple process errors remain available after child closure", async () => {
  const fake = fakeChild();
  const first = new Error("First process error");
  const second = new Error("Second process error");
  const waiting = waitForRunner(fake.child);
  fake.events.emit("error", first);
  fake.events.emit("error", second);
  fake.events.emit("close", 1, null);
  await assert.rejects(waiting, (error: unknown) => {
    assert.ok(error instanceof AggregateError);
    assert.deepEqual(error.errors, [first, second]);
    return true;
  });
});
