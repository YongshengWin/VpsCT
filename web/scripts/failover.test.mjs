import test from 'node:test';
import assert from 'node:assert/strict';
import { failoverDraft, failoverDraftProblem, failoverLine, failoverRequest } from '../src/lib/failover.ts';

test('a forward without a backup target never sends the field', () => {
  assert.equal(failoverRequest({ host: '', port: '' }, undefined), undefined);
  assert.equal(failoverRequest({ host: '  ', port: ' ' }, null), undefined);
});

test('clearing both inputs removes the stored backup target', () => {
  const current = { backup_host: '203.0.113.20', backup_port: 8443, active: 'backup' };
  assert.deepEqual(failoverDraft(current), { host: '203.0.113.20', port: '8443' });
  assert.deepEqual(failoverRequest({ host: '', port: '' }, current), {});
  assert.deepEqual(failoverRequest(failoverDraft(current), current), { backup_host: '203.0.113.20', backup_port: 8443 });
  // The target in use is never part of an edit.
  assert.equal('active' in failoverRequest(failoverDraft(current), current), false);
});

test('the form names what it can know before the preview', () => {
  const problem = (host, port) => failoverDraftProblem({ host, port }, '203.0.113.10', 443);
  assert.equal(problem('', ''), '');
  assert.equal(problem('203.0.113.20', '8443'), '');
  assert.equal(problem('2001:db8::20', '443'), '');
  assert.equal(problem('203.0.113.10', '8443'), '');
  assert.match(problem('', '443'), /IP 地址/);
  assert.match(problem('203.0.113.20', ''), /端口/);
  assert.match(problem('203.0.113.20', '70000'), /端口/);
  assert.match(problem('backup.example.com', '443'), /须为 IP 地址/);
  assert.match(problem(' 203.0.113.10 ', '443'), /不能与主目标相同/);
});

test('the card line is quiet on the primary and marked on the backup', () => {
  assert.equal(failoverLine(undefined), null);
  assert.deepEqual(failoverLine({ backup_host: '203.0.113.20', backup_port: 8443, active: 'primary' }), { text: '当前使用主目标 · 备用 203.0.113.20:8443', tone: 'muted' });
  assert.deepEqual(failoverLine({ backup_host: '2001:db8::20', backup_port: 443, active: 'backup' }), { text: '当前使用备用目标 [2001:db8::20]:443', tone: 'warning' });
});
