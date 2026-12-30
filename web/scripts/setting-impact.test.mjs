import test from "node:test";
import assert from "node:assert/strict";
import { restartSummary } from "../src/lib/setting-impact.ts";

const node = (id, effect, core = "singbox") => ({ node_id: id, name: `node-${id}`, protocol: "ss", core, listen_port: 21000 + id, effect, restart_possible: effect !== "disable" && effect !== "resume" });
const forward = (id, effect, engine) => ({ forward_id: id, name: `fwd-${id}`, listen_port: 25000 + id, effect, restart_possible: effect === "restart", engine });
const preview = (nodes, forwards, scope = "server_singbox") => ({ changed: true, impact: { server_id: 1, server_enabled: true, runtime_change: nodes.length + forwards.length > 0, restart_count: 0, other_restart_nodes: 0, other_restart_forwards: 0, restart_scope: scope, nodes, forwards } });

test("nothing to confirm when nothing else restarts", () => {
  for (const p of [null, undefined, { changed: false, impact: preview([], [], "").impact }, preview([node(1, "strategy", "mita")], [], ""), preview([node(1, "disable"), node(2, "resume")], [forward(1, "disable", "nftables")], "")]) {
    const s = restartSummary(p);
    assert.equal(s.needsConfirm, false);
    assert.equal(s.headline, "");
  }
});

test("the edited node is not counted among the interrupted ones", () => {
  const s = restartSummary(preview([node(1, "strategy"), node(2, "restart"), node(3, "restart")], [forward(1, "restart")]));
  assert.equal(s.needsConfirm, true);
  assert.equal(s.shared, true);
  assert.deepEqual(s.nodes.map((n) => n.node_id), [2, 3]);
  assert.equal(s.headline, "这台服务器上另外 2 个节点和 1 条转发的连接会断开几秒，随后自动恢复。");
});

test("long lists name the first few and give the total", () => {
  const s = restartSummary(preview([1, 2, 3, 4, 5].map((id) => node(id, "restart")), []));
  assert.equal(s.headline, "这台服务器上另外 5 个节点的连接会断开几秒，随后自动恢复。");
  assert.equal(restartSummary(preview([], [forward(7, "restart")])).headline, "这台服务器上另外 1 条转发的连接会断开几秒，随后自动恢复。");
});
