import test from "node:test";
import assert from "node:assert/strict";
import { GiB } from "../src/lib/traffic-billing.ts";
import { FORWARD_RATE_MAX, FORWARD_RATE_MIN, forwardLimited, forwardLimitsDraft, forwardLimitsError, forwardLimitsPayload, forwardRateBytes, forwardRateLabel } from "../src/lib/forward-limits.ts";

test("an empty form sends no quota and no limit", () => {
  const draft = forwardLimitsDraft(undefined);
  assert.deepEqual(draft, { quota: "", billing: "dual", up: "", down: "" });
  assert.deepEqual(forwardLimitsPayload(draft), { quota_bytes: 0, quota_billing: "dual", rate_up_bytes_per_second: 0, rate_down_bytes_per_second: 0 });
  assert.equal(forwardLimited(forwardLimitsPayload(draft)), false);
  assert.equal(forwardLimited(undefined), false);
});

test("stored limits round-trip through the form", () => {
  const stored = { quota_bytes: 50 * GiB, quota_billing: "max", rate_up_bytes_per_second: 1_250_000, rate_down_bytes_per_second: 12_500_000 };
  const draft = forwardLimitsDraft(stored);
  assert.deepEqual(draft, { quota: "50", billing: "max", up: "10", down: "100" });
  assert.deepEqual(forwardLimitsPayload(draft), stored);
  assert.equal(forwardLimited(stored), true);
  assert.equal(forwardRateLabel(stored.rate_down_bytes_per_second), "100 Mbps");
  assert.equal(forwardRateLabel(0), "不限");
});

test("a rate set through the API survives an untouched edit", () => {
  // 2 MiB/s is 16.777216 Mbps: the list rounds it, the form must not.
  for (const rate of [2 * 1024 * 1024, FORWARD_RATE_MIN, FORWARD_RATE_MAX, 1_234_567]) {
    const stored = { quota_bytes: 0, quota_billing: "dual", rate_up_bytes_per_second: rate, rate_down_bytes_per_second: rate };
    assert.deepEqual(forwardLimitsPayload(forwardLimitsDraft(stored)), stored);
  }
  assert.equal(forwardRateLabel(2 * 1024 * 1024), "16.777 Mbps");
});

test("rates are megabits per second within the range the agent accepts", () => {
  assert.equal(forwardRateBytes(""), 0);
  assert.equal(forwardRateBytes("0"), 0);
  assert.equal(forwardRateBytes("1"), 125_000);
  assert.equal(forwardRateBytes("0.5"), 62_500);
  assert.equal(forwardRateBytes("0.1"), null); // below 16 KiB/s
  assert.equal(forwardRateBytes("-1"), null);
  assert.equal(forwardRateBytes("fast"), null);
  assert.equal(forwardRateBytes("90000"), null);
  assert.ok(forwardRateBytes("0.132") >= FORWARD_RATE_MIN);
  assert.ok(forwardRateBytes("85899") <= FORWARD_RATE_MAX);
});

test("invalid input is refused before any request", () => {
  assert.match(forwardLimitsError({ quota: "-1", billing: "dual", up: "", down: "" }), /配额/);
  assert.match(forwardLimitsError({ quota: "", billing: "dual", up: "0.01", down: "" }), /限速/);
  assert.throws(() => forwardLimitsPayload({ quota: "abc", billing: "dual", up: "", down: "" }));
  assert.equal(forwardLimitsError({ quota: "1.5", billing: "up", up: "20", down: "" }), "");
});
