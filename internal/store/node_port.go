package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"ctlvps/internal/domain"
	"ctlvps/internal/natconfig"
	"ctlvps/internal/networkconfig"
	"ctlvps/internal/provision"
)

var ErrNodePortRequest = errors.New("端口必须为 1–65535；mieru 端口须大于 1024，仅支持未撤销的受管部署节点")
var ErrNodePortUnchanged = errors.New("新端口不能与当前端口相同")

type NodePortChangeRequest struct {
	ID                 string `json:"operation_id"`
	NodeID             int64  `json:"node_id"`
	ExpectedRevision   int64  `json:"expected_revision"`
	Port               int    `json:"port"` // 0 = 自动分配可用端口
	MarkOldUnavailable bool   `json:"mark_old_unavailable"`
	UnavailableNetwork string `json:"unavailable_network,omitempty"`
	UnavailableReason  string `json:"unavailable_reason,omitempty"`
}

type NodePortChangeOutcome struct {
	Node              domain.Node
	OldPort           int
	NewPort           int
	MarkedUnavailable bool
	Operation         NetworkOperation
}

func (in NodePortChangeRequest) normalized() (NodePortChangeRequest, string, error) {
	in.UnavailableNetwork = strings.TrimSpace(in.UnavailableNetwork)
	in.UnavailableReason = strings.TrimSpace(in.UnavailableReason)
	if !networkconfig.ValidIdentity(in.ID) || in.NodeID < 1 || in.NodeID > 1<<53-1 || in.ExpectedRevision < 0 || in.ExpectedRevision >= 1<<53-1 {
		return in, "", errors.New("网络操作编号或版本无效")
	}
	if in.Port < 0 || in.Port > 65535 {
		return in, "", ErrNodePortRequest
	}
	if len(in.UnavailableNetwork) > 120 || len(in.UnavailableReason) > 500 || strings.ContainsRune(in.UnavailableNetwork+in.UnavailableReason, '\x00') {
		return in, "", ErrUnavailablePort
	}
	b, err := json.Marshal(struct {
		Kind               string `json:"kind"`
		NodeID             int64  `json:"node_id"`
		ExpectedRevision   int64  `json:"expected_revision"`
		Port               int    `json:"port"`
		MarkOldUnavailable bool   `json:"mark_old_unavailable"`
		UnavailableNetwork string `json:"unavailable_network,omitempty"`
		UnavailableReason  string `json:"unavailable_reason,omitempty"`
	}{"node_port_change", in.NodeID, in.ExpectedRevision, in.Port, in.MarkOldUnavailable, in.UnavailableNetwork, in.UnavailableReason})
	if err != nil {
		return in, "", err
	}
	sum := sha256.Sum256(b)
	return in, hex.EncodeToString(sum[:]), nil
}

func nodeTransportParams(n domain.Node) map[string]any {
	out := map[string]any{}
	var client, srv map[string]any
	_ = json.Unmarshal(n.Params, &client)
	_ = json.Unmarshal(n.ServerParams, &srv)
	if v, ok := srv["network"]; ok {
		out["network"] = v
	} else if v, ok := client["udp"]; ok {
		if udp, ok := v.(bool); ok && !udp {
			out["network"] = "tcp"
		}
	}
	if v, ok := srv["transport"]; ok {
		out["transport"] = v
	} else if v, ok := client["transport"]; ok {
		out["transport"] = v
	}
	return out
}

// AllocateAvailableNodePort picks a candidate free port for nodeID without mutating state,
// avoiding active listeners, matching unavailable_ports, and the node's current listen port.
func (s *Store) AllocateAvailableNodePort(ctx context.Context, nodeID int64) (int, string, error) {
	var port int
	var transport string
	err := s.Tx(ctx, func(tx *sql.Tx) error {
		n, err := s.scanNode(tx.QueryRowContext(ctx, `SELECT `+nodeCols+` FROM nodes WHERE id=?`, nodeID))
		if isNoRows(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if n.Source != domain.NodeDeployed || n.ServerID == nil || n.Revoked {
			return ErrNodePortRequest
		}
		if err := requireNoAccessRoutes(ctx, tx, n.ID, false); err != nil {
			return err
		}
		var managed bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM managed_transits WHERE entry_node_id=? AND stage<>'retired')`, n.ID).Scan(&managed); err != nil {
			return err
		}
		if managed {
			return ErrManagedTransit
		}
		params := nodeTransportParams(n)
		transport, _, err = natconfig.NodePortTransport(n.Protocol, params)
		if err != nil {
			return err
		}
		used, err := s.blockedAllocationPorts(ctx, tx, *n.ServerID, n.Protocol, params)
		if err != nil {
			return err
		}
		used[n.ListenPort] = true
		nat, err := s.natPortConfig(ctx, tx, *n.ServerID)
		if err != nil {
			return err
		}
		port, err = provision.AllocateNodePort(used, nat, n.Protocol, params)
		return err
	})
	return port, transport, err
}

// RequestNodePortChange atomically updates a deployed node's port across all supported cores,
// optionally blacklists the old port in unavailable_ports, and queues a versioned NetworkOperation.
func (s *Store) RequestNodePortChange(ctx context.Context, in NodePortChangeRequest, audit domain.AuditEvent) (NodePortChangeOutcome, error) {
	var out NodePortChangeOutcome
	in, hash, err := in.normalized()
	if err != nil {
		return out, err
	}
	err = s.Tx(ctx, func(tx *sql.Tx) error {
		previous, err := scanNetworkOperation(tx.QueryRowContext(ctx, `SELECT `+networkOperationCols+` FROM network_operations WHERE id=?`, in.ID))
		if err == nil {
			if previous.Kind != "node_network" || previous.RequestHash != hash {
				return ErrNetworkOperationConflict
			}
			out.Operation = previous
			if n, e := s.scanNode(tx.QueryRowContext(ctx, `SELECT `+nodeCols+` FROM nodes WHERE id=?`, in.NodeID)); e == nil {
				out.Node = n
				out.NewPort = n.ListenPort
			}
			var rawDetail string
			if e := tx.QueryRowContext(ctx, `SELECT detail FROM audit_log WHERE action='node.port.change' AND target=? ORDER BY id DESC LIMIT 1`, fmt.Sprint(in.NodeID)).Scan(&rawDetail); e == nil {
				var detail struct {
					OperationID       string `json:"operation_id"`
					OldPort           int    `json:"old_port"`
					NewPort           int    `json:"new_port"`
					MarkedUnavailable bool   `json:"marked_unavailable"`
				}
				if json.Unmarshal([]byte(rawDetail), &detail) == nil && detail.OperationID == in.ID {
					out.OldPort = detail.OldPort
					out.NewPort = detail.NewPort
					out.MarkedUnavailable = detail.MarkedUnavailable
				}
			}
			return nil
		}
		if !errors.Is(err, ErrNotFound) {
			return err
		}
		n, err := s.scanNode(tx.QueryRowContext(ctx, `SELECT `+nodeCols+` FROM nodes WHERE id=?`, in.NodeID))
		if isNoRows(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if n.Source != domain.NodeDeployed || n.ServerID == nil || n.Revoked {
			return ErrNodePortRequest
		}
		if n.NetworkRevision != in.ExpectedRevision {
			return ErrNetworkConflict
		}
		if err := networkMaintenance(ctx, tx, *n.ServerID); err != nil {
			return err
		}
		var opCount int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM network_operations WHERE server_id=?`, *n.ServerID).Scan(&opCount); err != nil {
			return err
		}
		if opCount >= MaxNetworkOperations {
			return ErrNetworkOperationCapacity
		}
		params := nodeTransportParams(n)
		transport, _, err := natconfig.NodePortTransport(n.Protocol, params)
		if err != nil {
			return err
		}
		oldPort := n.ListenPort
		targetPort := in.Port
		if targetPort == 0 {
			used, err := s.blockedAllocationPorts(ctx, tx, *n.ServerID, n.Protocol, params)
			if err != nil {
				return err
			}
			used[oldPort] = true
			nat, err := s.natPortConfig(ctx, tx, *n.ServerID)
			if err != nil {
				return err
			}
			targetPort, err = provision.AllocateNodePort(used, nat, n.Protocol, params)
			if err != nil {
				return err
			}
		} else if targetPort == oldPort {
			return ErrNodePortUnchanged
		}
		if err := s.validateNodePort(ctx, tx, n, targetPort); err != nil {
			return err
		}
		now := s.Now()
		nowStr := fmtTime(now)
		var profileID, profileRevision any
		if n.Network != nil && n.Network.EgressProfileID != 0 {
			profileID, profileRevision = n.Network.EgressProfileID, n.Network.EgressRevision
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO node_networks(node_id,server_id,revision,policy,egress_profile_id,egress_revision,updated_at)
 VALUES(?,?,?,?,?,?,?) ON CONFLICT(node_id) DO UPDATE SET revision=excluded.revision,updated_at=excluded.updated_at WHERE node_networks.revision=?`,
			n.ID, *n.ServerID, in.ExpectedRevision+1, jsonStr(n.Network), profileID, profileRevision, nowStr, in.ExpectedRevision)
		if err != nil {
			return err
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if affected != 1 {
			return ErrNetworkConflict
		}
		if err := s.backfillChainOrigins(ctx, tx); err != nil {
			return err
		}
		n.Port, n.ListenPort = targetPort, targetPort
		if err := s.updateNode(ctx, tx, &n); err != nil {
			return forwardStoreError(err)
		}
		n, err = s.scanNode(tx.QueryRowContext(ctx, `SELECT `+nodeCols+` FROM nodes WHERE id=?`, n.ID))
		if err != nil {
			return err
		}
		marked := false
		if in.MarkOldUnavailable && oldPort >= 1 && oldPort <= 65535 && oldPort != targetPort {
			reason := in.UnavailableReason
			if reason == "" {
				reason = "更换节点端口时标记原端口不可用"
			}
			if err := s.saveUnavailablePortWithEviction(ctx, tx, UnavailablePort{
				ServerID:  *n.ServerID,
				Port:      oldPort,
				Transport: transport,
				Network:   in.UnavailableNetwork,
				Reason:    reason,
			}, audit, true); err != nil {
				return err
			}
			marked = true
		}
		generation, err := networkGeneration(ctx, tx, *n.ServerID)
		if err != nil {
			return err
		}
		op := NetworkOperation{
			ID:               in.ID,
			ServerID:         *n.ServerID,
			Kind:             "node_network",
			ResourceID:       n.ID,
			ResourceRevision: n.NetworkRevision,
			Generation:       generation,
			RequestHash:      hash,
			Status:           "queued",
			Message:          "端口变更已保存，等待发布到 agent",
			NextAttemptAt:    now,
			CreatedAt:        now,
			UpdatedAt:        now,
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO network_operations(id,server_id,kind,resource_id,resource_revision,generation,request_hash,status,next_attempt_at,message,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
			op.ID, op.ServerID, op.Kind, op.ResourceID, op.ResourceRevision, op.Generation, hash, op.Status, networkOperationTime(now), op.Message, networkOperationTime(now), networkOperationTime(now)); err != nil {
			return err
		}
		portAudit := audit
		portAudit.Action = "node.port.change"
		portAudit.Target = fmt.Sprint(n.ID)
		portAudit.Detail, _ = json.Marshal(map[string]any{
			"operation_id":       op.ID,
			"node_id":            n.ID,
			"old_port":           oldPort,
			"new_port":           targetPort,
			"marked_unavailable": marked,
			"network_revision":   n.NetworkRevision,
		})
		if err := s.addAudit(ctx, tx, portAudit); err != nil {
			return err
		}
		out = NodePortChangeOutcome{
			Node:              n,
			OldPort:           oldPort,
			NewPort:           targetPort,
			MarkedUnavailable: marked,
			Operation:         op,
		}
		return nil
	})
	if err != nil && (strings.Contains(err.Error(), "SQLITE_BUSY") || strings.Contains(err.Error(), "database is locked")) {
		err = ErrNetworkConflict
	}
	return out, err
}

// Port edits use the existing versioned network operation and publication
// outbox, so subscriptions remain fenced until the agent acknowledges them.
func (s *Store) validateNodePort(ctx context.Context, q querier, n domain.Node, port int) error {
	if port < 1 || port > 65535 || n.Source != domain.NodeDeployed || n.ServerID == nil || n.Revoked || (n.Protocol == "mieru" && port < 1025) {
		return ErrNodePortRequest
	}
	if port == n.ListenPort {
		return nil
	}
	if err := requireNoAccessRoutes(ctx, q, n.ID, false); err != nil {
		return err
	}
	var managed bool
	if err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM managed_transits WHERE entry_node_id=? AND stage<>'retired')`, n.ID).Scan(&managed); err != nil {
		return err
	}
	if managed {
		return ErrManagedTransit
	}
	var reserved bool
	if err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM server_listener_reservations WHERE server_id=? AND listen_port=? AND NOT(resource_kind='node' AND resource_id=?))`, *n.ServerID, port, n.ID).Scan(&reserved); err != nil {
		return err
	}
	if reserved {
		return ErrListenPortConflict
	}
	n.ListenPort, n.Port = port, port
	// Validate paused nodes too: enabling later must not expose an invalid pool.
	return s.validateNATNode(ctx, q, n)
}
