package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"ctlvps/internal/domain"
	"ctlvps/internal/networkconfig"
)

const nodeCols = `id, name, protocol, server, port, params, server_params, source, server_id, listen_port, core, share_id, external_sub_id, chain_front_node_id, enabled, owner_user_id, tags, sort_order, revoked, created_at, updated_at,
 (SELECT policy FROM node_networks WHERE node_id=nodes.id),
 (SELECT revision FROM node_networks WHERE node_id=nodes.id), original_name, exit_region, resolve_strategy`

func (s *Store) scanNode(sc interface{ Scan(...any) error }) (domain.Node, error) {
	var n domain.Node
	var params, serverParams, tags, created, updated string
	var serverID, shareID, extID, chainID sql.NullInt64
	var enabled, revoked int
	var network sql.NullString
	var networkRevision sql.NullInt64
	if err := sc.Scan(&n.ID, &n.Name, &n.Protocol, &n.Server, &n.Port, s.scanSecret("nodes.params", &params), s.scanSecret("nodes.server_params", &serverParams), &n.Source, &serverID, &n.ListenPort, &n.Core,
		&shareID, &extID, &chainID, &enabled, &n.OwnerUserID, &tags, &n.SortOrder, &revoked, &created, &updated, &network, &networkRevision, &n.OriginalName, &n.ExitRegion, &n.ResolveStrategy); err != nil {
		return n, err
	}
	n.Params = rawOrEmpty(params)
	n.ServerParams = rawOrEmpty(serverParams)
	n.ServerID = intPtr(serverID)
	n.ShareID = intPtr(shareID)
	n.ExternalSubID = intPtr(extID)
	n.ChainFrontNodeID = intPtr(chainID)
	n.Enabled = enabled == 1
	n.Revoked = revoked == 1
	n.Tags = jsonList[string](tags)
	n.CreatedAt = parseTime(created)
	n.UpdatedAt = parseTime(updated)
	n.NetworkRevision = networkRevision.Int64
	if network.Valid && network.String != "null" {
		n.Network = &networkconfig.Node{}
		if err := json.Unmarshal([]byte(network.String), n.Network); err != nil {
			return n, err
		}
		if err := n.Network.Validate(); err != nil {
			return n, err
		}
	}
	return n, nil
}

// SetNodeExitRegion changes subscription metadata only, leaving the running
// node and its independently versioned network policy untouched.
func (s *Store) SetNodeExitRegion(ctx context.Context, id int64, region string) error {
	result, err := s.db.ExecContext(ctx, `UPDATE nodes SET exit_region=?,updated_at=? WHERE id=?`, region, fmtTime(s.Now()), id)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return ErrNotFound
	}
	return nil
}

// SetNodeResolveStrategy stores a deployed node's override of the server
// strategy; an empty value inherits again. It changes how the node resolves
// business targets, never its credentials, endpoint or network policy.
func (s *Store) SetNodeResolveStrategy(ctx context.Context, id int64, strategy string) (domain.Node, error) {
	var out domain.Node
	err := s.Tx(ctx, func(tx *sql.Tx) error {
		n, err := s.scanNode(tx.QueryRowContext(ctx, `SELECT `+nodeCols+` FROM nodes WHERE id=?`, id))
		if isNoRows(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if _, err := s.checkNodeResolveStrategy(ctx, tx, n, strategy); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE nodes SET resolve_strategy=?,updated_at=? WHERE id=?`, strategy, fmtTime(s.Now()), id); err != nil {
			return err
		}
		n.ResolveStrategy = strategy
		out = n
		return nil
	})
	return out, err
}

// checkNodeResolveStrategy holds the rules for a node's override and returns
// the server they were checked against.
func (s *Store) checkNodeResolveStrategy(ctx context.Context, q querier, n domain.Node, strategy string) (domain.Server, error) {
	if n.Source != domain.NodeDeployed || n.ServerID == nil || n.Revoked {
		return domain.Server{}, ErrResolveStrategyUnsupported
	}
	if strategy != "" && !networkconfig.ValidResolveStrategy(strategy) {
		return domain.Server{}, ErrResolveStrategy
	}
	sv, err := scanServer(q.QueryRowContext(ctx, `SELECT `+serverCols+` FROM servers WHERE id=?`, *n.ServerID))
	if err != nil {
		return sv, err
	}
	if strategy != "" {
		if sv.IPv4Only {
			return sv, ErrResolveStrategyRestricted
		}
		// Snell can only switch IPv6 off.
		if n.Core == domain.CoreSnell && strategy != networkconfig.IPv4Only && strategy != networkconfig.PreferIPv4 {
			return sv, ErrResolveStrategyUnsupported
		}
	}
	return sv, nil
}

func (s *Store) nodeArgs(n *domain.Node) []any {
	if n.Tags == nil {
		n.Tags = []string{}
	}
	if len(n.Params) == 0 {
		n.Params = []byte("{}")
	}
	if len(n.ServerParams) == 0 {
		n.ServerParams = []byte("{}")
	}
	if n.Source == "" {
		n.Source = domain.NodeManual
	}
	return []any{n.Name, n.Protocol, n.Server, n.Port, s.seal("nodes.params", string(n.Params)), s.seal("nodes.server_params", string(n.ServerParams)), n.Source, nullInt(n.ServerID), n.ListenPort, n.Core,
		nullInt(n.ShareID), nullInt(n.ExternalSubID), nullInt(n.ChainFrontNodeID), b2i(n.Enabled), n.OwnerUserID, jsonStr(n.Tags), n.SortOrder, b2i(n.Revoked)}
}

// CreateNode inserts a node.
func (s *Store) CreateNode(ctx context.Context, n *domain.Node) error {
	if n.Network != nil || n.Source == domain.NodeDeployed {
		return s.Tx(ctx, func(tx *sql.Tx) error { return s.createNode(ctx, tx, n) })
	}
	return s.createNode(ctx, s.db, n)
}

func (s *Store) createNode(ctx context.Context, q querier, n *domain.Node) error {
	if err := s.admitTLSTransport(ctx, q, *n); err != nil {
		return err
	}
	if err := s.validateDedicatedCore(ctx, q, *n); err != nil {
		return err
	}
	if err := s.validateNATNode(ctx, q, *n); err != nil {
		return err
	}
	if n.Protocol == domain.ProtocolWireGuard && n.Source == domain.NodeDeployed {
		if n.ServerID == nil {
			return errors.New("WireGuard 接入缺少服务器")
		}
		var raw string
		if err := q.QueryRowContext(ctx, `SELECT diagnostics FROM agents WHERE server_id=?`, *n.ServerID).Scan(&raw); err != nil {
			return err
		}
		var capabilities struct {
			WireGuard int `json:"network_wireguard_version"`
		}
		if json.Unmarshal([]byte(raw), &capabilities) != nil || capabilities.WireGuard != 1 {
			return errors.New("请先升级并等待 agent 上报 WireGuard 能力")
		}
		if err := s.checkBindingCoreVersion(ctx, q, domain.CoreSingBox); err != nil {
			return err
		}
	}
	if n.Core == domain.CoreMita && n.Source == domain.NodeDeployed {
		if n.ServerID == nil {
			return errors.New("mita 节点缺少服务器")
		}
		var raw string
		if err := q.QueryRowContext(ctx, `SELECT diagnostics FROM agents WHERE server_id=?`, *n.ServerID).Scan(&raw); err != nil {
			return err
		}
		var capabilities struct {
			MitaVersion int `json:"mita_version"`
		}
		if json.Unmarshal([]byte(raw), &capabilities) != nil || capabilities.MitaVersion != 1 {
			return errors.New("请先升级并等待 agent 上报 mita 部署能力")
		}
	}
	if n.SortOrder <= 0 {
		nextOrder, err := s.nextNodeSortOrder(ctx, q)
		if err != nil {
			return err
		}
		n.SortOrder = nextOrder
	}
	now := s.Now()
	args := append(s.nodeArgs(n), fmtTime(now), fmtTime(now))
	res, err := q.ExecContext(ctx, `INSERT INTO nodes(name,protocol,server,port,params,server_params,source,server_id,listen_port,core,share_id,external_sub_id,chain_front_node_id,enabled,owner_user_id,tags,sort_order,revoked,created_at,updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, args...)
	if err != nil {
		return err
	}
	n.ID, _ = res.LastInsertId()
	n.CreatedAt, n.UpdatedAt = now, now
	if n.Network != nil {
		updated, err := s.setNodeNetwork(ctx, q, n.ID, 0, n.Network, nil)
		if err != nil {
			return err
		}
		n.NetworkRevision = updated.NetworkRevision
	}
	return nil
}

// UpdateNode saves all editable fields.
func (s *Store) UpdateNode(ctx context.Context, n *domain.Node) error {
	return s.Tx(ctx, func(tx *sql.Tx) error { return s.updateNode(ctx, tx, n) })
}

func (s *Store) updateNode(ctx context.Context, q querier, n *domain.Node) error {
	old, err := s.scanNode(q.QueryRowContext(ctx, `SELECT `+nodeCols+` FROM nodes WHERE id=?`, n.ID))
	if err != nil {
		return err
	}
	// Capture the upstream identity once, before the first local rename.
	n.OriginalName = old.OriginalName
	if old.Source == domain.NodeImported && old.Name != n.Name && n.OriginalName == "" {
		n.OriginalName = old.Name
		if _, err := q.ExecContext(ctx, `UPDATE nodes SET original_name=? WHERE id=?`, n.OriginalName, n.ID); err != nil {
			return err
		}
	}
	candidate := *n
	candidate.Network = old.Network
	if old.Network != nil {
		candidate.Server = old.Server
	}
	if old.Source == domain.NodeDeployed && (old.Core == domain.CoreXray || candidate.Core == domain.CoreXray) && candidate.Core != old.Core {
		return fmt.Errorf("%w: 不能改写已有节点的内核", ErrCoreModeInUse)
	}
	serverChanged := (old.ServerID == nil) != (candidate.ServerID == nil) || old.ServerID != nil && candidate.ServerID != nil && *old.ServerID != *candidate.ServerID
	needsAdmission := (!old.Enabled && candidate.Enabled) || old.Revoked || string(old.ServerParams) != string(candidate.ServerParams)
	if !candidate.Revoked && (needsAdmission || old.Core != candidate.Core || old.Protocol != candidate.Protocol || old.Source != candidate.Source || serverChanged) {
		if err := s.admitTLSTransport(ctx, q, candidate); err != nil {
			return err
		}
	}
	if !candidate.Revoked && needsAdmission {
		if err := s.validateDedicatedCore(ctx, q, candidate); err != nil {
			return err
		}
	}
	if candidate.Enabled && !candidate.Revoked && (!old.Enabled || old.Revoked || old.Source != candidate.Source || old.ListenPort != candidate.ListenPort || old.Protocol != candidate.Protocol || !natNodeTransportsEqual(old, candidate) || old.Server != candidate.Server || serverChanged) {
		if err := s.validateNATNode(ctx, q, candidate); err != nil {
			return err
		}
	}
	now := s.Now()
	args := append(s.nodeArgs(n), fmtTime(now), n.ID)
	// Ordinary edits never write independently versioned network policy or address.
	_, err = q.ExecContext(ctx, `UPDATE nodes SET name=?,protocol=?,server=CASE WHEN EXISTS(SELECT 1 FROM node_networks WHERE node_id=nodes.id AND policy<>'null') THEN server ELSE ? END,port=?,params=?,server_params=?,source=?,server_id=?,listen_port=?,core=?,share_id=?,external_sub_id=?,chain_front_node_id=?,enabled=?,owner_user_id=?,tags=?,sort_order=?,revoked=?,updated_at=? WHERE id=?`, args...)
	n.UpdatedAt = now
	return err
}

// DeleteNode removes a node.
func (s *Store) DeleteNode(ctx context.Context, id int64) error {
	return s.Tx(ctx, func(tx *sql.Tx) error {
		if err := requireNoAccessRoutes(ctx, tx, id, false); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM nodes WHERE id=?`, id)
		return err
	})
}

// PruneOrphanChains repairs historical deletions that left a virtual chain
// referencing a missing front. A missing/ambiguous landing origin alone is not
// enough evidence: historical chains may only retain their copied endpoint.
func (s *Store) PruneOrphanChains(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `WITH RECURSIVE removed(id) AS (
		SELECT chain.id FROM nodes chain
		WHERE chain.source='chain' AND chain.chain_front_node_id IS NOT NULL
		AND chain.chain_front_node_id<>0 AND NOT EXISTS (
			SELECT 1 FROM nodes front WHERE front.id=chain.chain_front_node_id
		)
		UNION
		SELECT chain.id FROM nodes chain JOIN removed ON chain.chain_front_node_id=removed.id
		WHERE chain.source='chain'
		UNION
		SELECT origin.chain_id FROM node_chain_origins origin JOIN removed ON origin.landing_id=removed.id
	) DELETE FROM nodes WHERE id IN (SELECT id FROM removed)`)
	return err
}

// GetNode fetches one node.
func (s *Store) GetNode(ctx context.Context, id int64) (domain.Node, error) {
	n, err := s.scanNode(s.db.QueryRowContext(ctx, `SELECT `+nodeCols+` FROM nodes WHERE id=? AND source<>'transit'`, id))
	if isNoRows(err) {
		return n, ErrNotFound
	}
	return n, err
}

// NodeFilter narrows ListNodes.
type NodeFilter struct {
	Source         domain.NodeSource
	ServerID       *int64
	ExternalSubID  *int64
	ShareID        *int64
	IDs            []int64
	OnlyEnabled    bool
	IncludeRevoked bool
}

// ListNodes returns nodes matching f ordered by sort_order, id.
func (s *Store) ListNodes(ctx context.Context, f NodeFilter) ([]domain.Node, error) {
	where := []string{"source<>'transit'"}
	var args []any
	if f.Source != "" {
		where = append(where, "source=?")
		args = append(args, f.Source)
	}
	if f.ServerID != nil {
		where = append(where, "server_id=?")
		args = append(args, *f.ServerID)
	}
	if f.ExternalSubID != nil {
		where = append(where, "external_sub_id=?")
		args = append(args, *f.ExternalSubID)
	}
	if f.ShareID != nil {
		where = append(where, "share_id=?")
		args = append(args, *f.ShareID)
	}
	if f.OnlyEnabled {
		where = append(where, "enabled=1")
	}
	if !f.IncludeRevoked {
		where = append(where, "revoked=0")
	}
	if len(f.IDs) > 0 {
		ph := make([]string, len(f.IDs))
		for i, id := range f.IDs {
			ph[i] = "?"
			args = append(args, id)
		}
		where = append(where, fmt.Sprintf("id IN (%s)", strings.Join(ph, ",")))
	}
	q := `SELECT ` + nodeCols + ` FROM nodes`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += " ORDER BY sort_order, id"
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Node{}
	for rows.Next() {
		n, err := s.scanNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// ReplaceExternalNodes atomically swaps the imported node set of one
// external subscription, matching upstream names independently of local names so
// that generated subscriptions referencing them keep working.
func (s *Store) ReplaceExternalNodes(ctx context.Context, extID int64, fresh []domain.Node) (added, updated, removed int, err error) {
	err = s.Tx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT `+nodeCols+` FROM nodes WHERE external_sub_id=?`, extID)
		if err != nil {
			return err
		}
		existing := map[string]domain.Node{}
		for rows.Next() {
			n, err := s.scanNode(rows)
			if err != nil {
				rows.Close()
				return err
			}
			key := n.OriginalName
			if key == "" {
				key = n.Name
			}
			existing[key] = n
		}
		rows.Close()
		now := fmtTime(s.Now())
		nextOrder, err := s.nextNodeSortOrder(ctx, tx)
		if err != nil {
			return err
		}
		seen := map[string]bool{}
		for i := range fresh {
			n := &fresh[i]
			n.ExternalSubID = &extID
			n.Source = domain.NodeImported
			if seen[n.Name] {
				continue // duplicate names within a feed: keep first
			}
			seen[n.Name] = true
			if old, ok := existing[n.Name]; ok {
				n.ID = old.ID
				if old.OriginalName != "" {
					n.Name = old.Name
					n.OriginalName = old.OriginalName
				}
				n.Tags = old.Tags
				n.SortOrder = old.SortOrder
				n.Enabled = old.Enabled
				n.OwnerUserID = old.OwnerUserID
				args := append(s.nodeArgs(n), now, n.ID)
				if _, err := tx.ExecContext(ctx, `UPDATE nodes SET name=?,protocol=?,server=?,port=?,params=?,server_params=?,source=?,server_id=?,listen_port=?,core=?,share_id=?,external_sub_id=?,chain_front_node_id=?,enabled=?,owner_user_id=?,tags=?,sort_order=?,revoked=?,updated_at=? WHERE id=?`, args...); err != nil {
					return err
				}
				updated++
				continue
			}
			n.Enabled = true
			n.SortOrder = nextOrder
			nextOrder++
			if err := s.createNode(ctx, tx, n); err != nil {
				return err
			}
			added++
		}
		for name, old := range existing {
			if !seen[name] {
				// A referenced external landing cannot be deleted while its entry is
				// live. Retain a revoked tombstone so the whole feed can still
				// synchronize and the reconciler can close that entry safely.
				var referenced bool
				if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM access_routes WHERE landing_node_id=? AND stage<>'retired')`, old.ID).Scan(&referenced); err != nil {
					return err
				}
				if referenced {
					if _, err := tx.ExecContext(ctx, `UPDATE nodes SET enabled=0,revoked=1,updated_at=? WHERE id=?`, now, old.ID); err != nil {
						return err
					}
				} else if _, err := tx.ExecContext(ctx, `DELETE FROM nodes WHERE id=?`, old.ID); err != nil {
					return err
				}
				removed++
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE external_subscriptions SET node_count=? WHERE id=?`, len(seen), extID)
		return err
	})
	return
}

// UsedListenPorts returns ports already allocated on a server.
func (s *Store) UsedListenPorts(ctx context.Context, serverID int64) (map[int]bool, error) {
	return s.usedListenPorts(ctx, s.db, serverID)
}

func (s *Store) usedListenPorts(ctx context.Context, q querier, serverID int64) (map[int]bool, error) {
	rows, err := q.QueryContext(ctx, `SELECT listen_port FROM server_listener_reservations WHERE server_id=?`, serverID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int]bool{}
	for rows.Next() {
		var p int
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out[p] = true
	}
	return out, rows.Err()
}

// nextNodeSortOrder 返回全局下一个递增排序号（从 1 开始），避免不同来源或新增节点全落在 0 导致交叉洗牌。
func (s *Store) nextNodeSortOrder(ctx context.Context, q querier) (int, error) {
	var maxOrder sql.NullInt64
	if err := q.QueryRowContext(ctx, `SELECT MAX(sort_order) FROM nodes`).Scan(&maxOrder); err != nil {
		return 0, err
	}
	if !maxOrder.Valid || maxOrder.Int64 < 0 {
		return 1, nil
	}
	return int(maxOrder.Int64) + 1, nil
}

// ReorderNodes 为给定节点 ID 列表写入新的排序顺序：
// 若这批节点原有的 sort_order 槽位均大于 0 且互不冲突，则复用原有槽位池，避免在子分类中重排时与其他来源节点撞号；
// 若存在历史遗留的 0 或重复值，则分配一段连续递增区间。
func (s *Store) ReorderNodes(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	return s.Tx(ctx, func(tx *sql.Tx) error {
		slots := make([]int, 0, len(ids))
		validIDs := make([]int64, 0, len(ids))
		seen := make(map[int64]bool, len(ids))
		for _, id := range ids {
			if seen[id] {
				continue
			}
			seen[id] = true
			var so int
			if err := tx.QueryRowContext(ctx, `SELECT sort_order FROM nodes WHERE id=?`, id).Scan(&so); err != nil {
				if isNoRows(err) {
					continue
				}
				return err
			}
			validIDs = append(validIDs, id)
			slots = append(slots, so)
		}
		if len(validIDs) == 0 {
			return nil
		}
		sort.Ints(slots)
		reuseSlots := slots[0] > 0
		if reuseSlots {
			for i := 1; i < len(slots); i++ {
				if slots[i] <= slots[i-1] {
					reuseSlots = false
					break
				}
			}
		}
		if !reuseSlots {
			var total int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM nodes`).Scan(&total); err != nil {
				return err
			}
			base := 1
			if len(validIDs) < total {
				var err error
				base, err = s.nextNodeSortOrder(ctx, tx)
				if err != nil {
					return err
				}
			}
			for i := range slots {
				slots[i] = base + i
			}
		}
		for i, id := range validIDs {
			if _, err := tx.ExecContext(ctx, `UPDATE nodes SET sort_order=? WHERE id=?`, slots[i], id); err != nil {
				return err
			}
		}
		return nil
	})
}

// FindChainNode returns the virtual chain node for a front + landing endpoint.
func (s *Store) FindChainNode(ctx context.Context, frontID int64, server string, port int) (domain.Node, error) {
	n, err := s.scanNode(s.db.QueryRowContext(ctx, `SELECT `+nodeCols+` FROM nodes WHERE source=? AND chain_front_node_id=? AND server=? AND port=? AND revoked=0`,
		domain.NodeChain, frontID, server, port))
	if isNoRows(err) {
		return n, ErrNotFound
	}
	return n, err
}

// SplitInlineChains turns leftover "landing.chain_front = front" marks into
// standalone chain nodes so the original landing stays a normal node.
func (s *Store) SplitInlineChains(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT `+nodeCols+` FROM nodes WHERE source<>? AND chain_front_node_id IS NOT NULL AND chain_front_node_id<>0`, domain.NodeChain)
	if err != nil {
		if strings.Contains(err.Error(), "no such column") {
			return nil
		}
		return err
	}
	defer rows.Close()
	var marked []domain.Node
	for rows.Next() {
		n, err := s.scanNode(rows)
		if err != nil {
			return err
		}
		marked = append(marked, n)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, landing := range marked {
		if landing.ChainFrontNodeID == nil {
			continue
		}
		front, err := s.GetNode(ctx, *landing.ChainFrontNodeID)
		if err == nil {
			if _, err := s.FindChainNode(ctx, front.ID, landing.Server, landing.Port); err != nil {
				ch := domain.Node{
					Name:             front.Name + " → " + landing.Name,
					Protocol:         landing.Protocol,
					Server:           landing.Server,
					Port:             landing.Port,
					Params:           landing.Params,
					Source:           domain.NodeChain,
					ChainFrontNodeID: landing.ChainFrontNodeID,
					Enabled:          landing.Enabled,
					OwnerUserID:      landing.OwnerUserID,
					Tags:             []string{},
				}
				if err := s.CreateNode(ctx, &ch); err != nil {
					return err
				}
			}
		}
		landing.ChainFrontNodeID = nil
		if err := s.UpdateNode(ctx, &landing); err != nil {
			return err
		}
	}
	return nil
}

// UpdateNodeCredentials also refreshes virtual copies of this landing endpoint.
// Keep identity, ordering and enabled/revoked state unchanged.
func (s *Store) UpdateNodeCredentials(ctx context.Context, n *domain.Node) error {
	now := fmtTime(s.Now())
	return s.Tx(ctx, func(tx *sql.Tx) error {
		old, err := s.scanNode(tx.QueryRowContext(ctx, `SELECT `+nodeCols+` FROM nodes WHERE id=?`, n.ID))
		if err != nil {
			return err
		}
		candidate := old
		candidate.ServerParams = n.ServerParams
		candidate.Core = n.Core
		if err := s.admitTLSTransport(ctx, tx, candidate); err != nil {
			return err
		}
		if old.Core == domain.CoreXray || n.Core == domain.CoreXray {
			if old.Core != n.Core {
				return ErrCoreModeInUse
			}
			if err := s.validateDedicatedCore(ctx, tx, candidate); err != nil {
				return err
			}
		}
		if old.Enabled && !old.Revoked && !natNodeTransportsEqual(old, candidate) {
			if err := s.validateNATNode(ctx, tx, candidate); err != nil {
				return err
			}
		}
		res, err := tx.ExecContext(ctx, `UPDATE nodes SET params=?,server_params=?,core=?,updated_at=? WHERE id=?`,
			s.seal("nodes.params", string(n.Params)), s.seal("nodes.server_params", string(n.ServerParams)), n.Core, now, n.ID)
		if err != nil {
			return err
		}
		count, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if count != 1 {
			return ErrNotFound
		}
		_, err = tx.ExecContext(ctx, `UPDATE nodes SET params=?,updated_at=? WHERE source=? AND server=? AND port=? AND protocol=?`,
			s.seal("nodes.params", string(n.Params)), now, domain.NodeChain, n.Server, n.Port, n.Protocol)
		return err
	})
}
