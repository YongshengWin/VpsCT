import test from 'node:test';
import assert from 'node:assert/strict';
import { fmtLatency, reachabilityView, sparkGeometry, sparkSummary } from '../src/lib/reachability.ts';

test('only a measured reachable state is shown as success', () => {
  assert.deepEqual(reachabilityView({ state: 'reachable', message: 'ok' }), { label: '可达', tone: 'success', detail: 'ok' });
  assert.equal(reachabilityView({ state: 'unreachable' }).tone, 'destructive');
  assert.equal(reachabilityView({ state: 'degraded' }).tone, 'warning');
  for (const state of ['unsupported', 'unknown', 'something-new']) {
    assert.equal(reachabilityView({ state }).tone, 'muted', state);
    assert.notEqual(reachabilityView({ state }).label, '可达');
  }
  assert.equal(reachabilityView(undefined).tone, 'muted');
  assert.equal(reachabilityView({ state: 'unsupported' }).label, '不支持探测');
});

test('an old agent is named instead of looking like an outage', () => {
  const view = reachabilityView({ state: 'unknown', reason: 'agent_upgrade_required', message: '需要新版 agent 才能探测' });
  assert.equal(view.label, '需要新版 agent');
  assert.equal(view.tone, 'muted');
});

test('latency is formatted for reading at a glance', () => {
  assert.equal(fmtLatency(undefined), '');
  assert.equal(fmtLatency(null), '');
  assert.equal(fmtLatency(Number.NaN), '');
  assert.equal(fmtLatency(0.4), '<1 ms');
  assert.equal(fmtLatency(4.25), '4.3 ms');
  assert.equal(fmtLatency(18.5), '19 ms');
  assert.equal(fmtLatency(1530), '1.53 s');
});

test('sparkline keeps a fixed time axis and breaks on gaps', () => {
  const now = Date.parse('2026-03-01T12:00:00Z');
  const at = minutes => new Date(now - minutes * 60000).toISOString();
  const points = [
    { bucket: at(400), ok: 9, fail: 0, latency_ms: 500 }, // outside the window
    { bucket: at(120), ok: 10, fail: 0, latency_ms: 10 },
    { bucket: at(110), ok: 9, fail: 1, latency_ms: 20 },
    { bucket: at(100), ok: 0, fail: 4 }, // outage: no latency
    { bucket: at(90), ok: 10, fail: 0, latency_ms: 10 },
    { bucket: at(30), ok: 10, fail: 0, latency_ms: 12 }, // after a reporting gap
    { bucket: at(20), ok: 10, fail: 0, latency_ms: 12 },
  ];
  const g = sparkGeometry(points, 72, 18, now);
  assert.equal(g.maxMS, 20);
  assert.equal(g.samples, 54);
  assert.equal(g.lines.length, 2);
  assert.equal(g.dots.length, 1);
  assert.equal(g.failures.length, 2);
  for (const line of g.lines) for (const pair of line.split(' ')) {
    const [x, y] = pair.split(',').map(Number);
    assert.ok(x >= 0 && x <= 72 && y >= 0 && y <= 18, pair);
  }
  // The newest bucket is not stretched to the right edge.
  const lastX = Number(g.lines[1].split(' ').at(-1).split(',')[0]);
  assert.ok(lastX < 70 && lastX > 60, String(lastX));
  assert.deepEqual(sparkGeometry([], 72, 18, now), { lines: [], failures: [], dots: [], maxMS: 0, samples: 0 });
  assert.equal(sparkGeometry(undefined, 72, 18, now).samples, 0);
  assert.equal(sparkGeometry([{ bucket: 'bad', ok: 1, fail: 0, latency_ms: 1 }], 72, 18, now).samples, 0);
});

test('sparkline summary counts probes', () => {
  assert.equal(sparkSummary([]), '近 6 小时没有探测记录');
  assert.equal(sparkSummary([{ bucket: '', ok: 9, fail: 1 }, { bucket: '', ok: 10, fail: 0 }]), '近 6 小时探测 20 次，失败 1 次');
});
