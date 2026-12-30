import { test } from "node:test";
import assert from "node:assert/strict";
import { api, ApiError, busyDelays } from "../src/lib/api.ts";

const busy = () => new Response(JSON.stringify({ error: { code: "busy", message: "请求繁忙" } }), { status: 429 });
const withFetch = async (answers, run) => {
  const original = globalThis.fetch;
  const calls = [];
  globalThis.fetch = async (path, init) => { calls.push([path, init?.method ?? "GET"]); return answers[Math.min(calls.length, answers.length) - 1](); };
  busyDelays.fill(1);
  try { await run(calls); } finally { globalThis.fetch = original; }
};

test("a read the controller was too busy for is repeated", async () => {
  await withFetch([busy, busy, () => new Response(JSON.stringify({ ok: true }), { status: 200 })], async calls => {
    assert.deepEqual(await api("/api/v1/forwards"), { ok: true });
    assert.equal(calls.length, 3);
  });
});

test("a read which stays busy reports the controller's answer", async () => {
  await withFetch([busy], async calls => {
    await assert.rejects(api("/api/v1/forwards"), error => error instanceof ApiError && error.status === 429 && error.code === "busy");
    assert.equal(calls.length, 1 + busyDelays.length);
  });
});

test("a write is never repeated", async () => {
  await withFetch([() => new Response(JSON.stringify({ token: "t" }), { status: 200 }), busy], async calls => {
    await assert.rejects(api("/api/v1/forwards", { method: "POST", json: {} }), error => error instanceof ApiError && error.status === 429);
    assert.deepEqual(calls.map(c => c[1]), ["GET", "POST"]);
  });
});
