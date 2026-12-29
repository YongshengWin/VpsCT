package store

// Reachability probes are observations. They live in their own tables, which
// no trigger watches: a probe result never advances a server's network
// generation and is never an input of desired state.
//
// forward_probe_states holds the latest derived state per subject. A subject
// is a forward (probed at its own target) or a node (probed at the endpoint of
// its tunnel egress, one hop of a managed transit). forward_probe_history is
// downsampled into fixed buckets and pruned by retention.
const forwardProbeSchema = `
CREATE TABLE forward_probe_states (
 subject_kind TEXT NOT NULL CHECK(subject_kind IN ('forward','node')),
 subject_id INTEGER NOT NULL CHECK(subject_id>0),
 server_id INTEGER NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
 revision INTEGER NOT NULL DEFAULT 0,
 state TEXT NOT NULL CHECK(state IN ('unknown','reachable','degraded','unreachable','unsupported')),
 reason TEXT NOT NULL DEFAULT '',
 since TEXT NOT NULL,
 checked_at TEXT NOT NULL,
 latency_us INTEGER NOT NULL DEFAULT 0 CHECK(latency_us>=0),
 failures INTEGER NOT NULL DEFAULT 0 CHECK(failures>=0),
 successes INTEGER NOT NULL DEFAULT 0 CHECK(successes>=0),
 failing_since TEXT NOT NULL DEFAULT '',
 last_ok_at TEXT NOT NULL DEFAULT '',
 PRIMARY KEY(subject_kind,subject_id)
) WITHOUT ROWID;
CREATE INDEX idx_forward_probe_states_server ON forward_probe_states(server_id);
CREATE TABLE forward_probe_history (
 subject_kind TEXT NOT NULL CHECK(subject_kind IN ('forward','node')),
 subject_id INTEGER NOT NULL CHECK(subject_id>0),
 bucket INTEGER NOT NULL,
 ok INTEGER NOT NULL DEFAULT 0 CHECK(ok>=0),
 fail INTEGER NOT NULL DEFAULT 0 CHECK(fail>=0),
 latency_sum_us INTEGER NOT NULL DEFAULT 0 CHECK(latency_sum_us>=0),
 latency_min_us INTEGER NOT NULL DEFAULT 0 CHECK(latency_min_us>=0),
 latency_max_us INTEGER NOT NULL DEFAULT 0 CHECK(latency_max_us>=0),
 PRIMARY KEY(subject_kind,subject_id,bucket)
) WITHOUT ROWID;
CREATE INDEX idx_forward_probe_history_bucket ON forward_probe_history(bucket);
CREATE TABLE forward_probe_requests (
 id TEXT PRIMARY KEY CHECK(length(id)=32),
 subject_kind TEXT NOT NULL CHECK(subject_kind IN ('forward','node')),
 subject_id INTEGER NOT NULL CHECK(subject_id>0),
 server_id INTEGER NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
 status TEXT NOT NULL CHECK(status IN ('queued','sent','done','expired')),
 created_at TEXT NOT NULL,
 sent_at TEXT NOT NULL DEFAULT '',
 finished_at TEXT NOT NULL DEFAULT '',
 result TEXT NOT NULL DEFAULT ''
);
CREATE INDEX idx_forward_probe_requests_server ON forward_probe_requests(server_id,status);
`
