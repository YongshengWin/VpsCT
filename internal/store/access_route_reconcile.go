package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"ctlvps/internal/domain"
)

func routeServerApplied(ctx context.Context, q querier, id int64) bool {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agents a JOIN server_network_generations g ON g.server_id=a.server_id JOIN desired_states d ON d.server_id=a.server_id AND d.revision=a.applied_revision AND d.hash=a.applied_hash WHERE a.server_id=? AND a.apply_error='' AND g.generation=g.published_generation AND d.revision=(SELECT MAX(revision) FROM desired_states WHERE server_id=a.server_id))`, id).Scan(&ok)
	return err == nil && ok
}
func (s *Store) routeSource(ctx context.Context, q querier, r AccessRoute) (domain.Node, bool, error) {
	n, err := s.scanNode(q.QueryRowContext(ctx, `SELECT `+nodeCols+` FROM nodes WHERE id=?`, r.Request.LandingNodeID))
	if isNoRows(err) {
		return n, false, nil
	}
	if err != nil {
		return n, false, err
	}
	if !routeSourceValid(n, r.Request) {
		return n, false, nil
	}
	if n.Network != nil && n.Network.EgressProfileID != 0 {
		var active bool
		if err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM egress_profiles WHERE id=? AND enabled=1)`, n.Network.EgressProfileID).Scan(&active); err != nil {
			return n, false, err
		}
		if !active {
			return n, false, nil
		}
	}
	if n.ShareID != nil {
		sh, e := scanShare(q.QueryRowContext(ctx, `SELECT `+shareCols+` FROM shares WHERE id=?`, *n.ShareID))
		if e != nil {
			return n, false, e
		}
		if sh.NodeExhausted(n) || sh.Status != domain.ShareActive || (sh.ExpiresAt != nil && !s.Now().Before(*sh.ExpiresAt)) || (sh.QuotaBytes > 0 && domain.QuotaBilled(sh.BillingMode, sh.UsedUpload, sh.UsedDownload) >= sh.QuotaBytes) {
			return n, false, nil
		}
	}
	return s.appliedSubscriptionNode(ctx, q, n)
}
func (s *Store) setRouteMessage(ctx context.Context, q querier, r AccessRoute, stage, message string) error {
	if r.Stage == stage && r.Message == message {
		return nil
	}
	if stage == "retired" {
		if _, err := q.ExecContext(ctx, `UPDATE access_routes SET entry_server_id=NULL,ix_server_id=NULL,landing_node_id=NULL WHERE id=? AND revision=?`, r.ID, r.Revision); err != nil {
			return err
		}
	}
	_, err := q.ExecContext(ctx, `UPDATE access_routes SET stage=?,message=?,revision=revision+1,updated_at=? WHERE id=? AND revision=?`, stage, message, fmtTime(s.Now()), r.ID, r.Revision)
	return err
}
func (s *Store) routeForwardReady(ctx context.Context, q querier, f domain.PortForward) bool {
	v, err := s.previewPortForward(ctx, q, f, PortForwardRequest{Action: "update", ForwardID: f.ID, ExpectedRevision: f.Revision, Enabled: true, Name: f.Name, Config: &f.Config})
	if err != nil {
		return false
	}
	// Liveness loss alone does not prove that an already-applied data path
	// stopped. Local guard leases remain authoritative. Fresh observations
	// are still mandatory for every enable or configuration change.
	for _, check := range v.Checks {
		if check.Ready {
			continue
		}
		switch check.Code {
		case "agent_online", "inventory", "maintenance":
			continue
		}
		return false
	}
	return true
}

func (s *Store) routeSetEnabled(ctx context.Context, tx *sql.Tx, f domain.PortForward, enabled bool) error {
	if f.Enabled == enabled {
		return nil
	}
	if err := networkMaintenance(ctx, tx, f.ServerID); err != nil {
		return err
	}
	if enabled {
		v, e := s.previewPortForward(ctx, tx, f, PortForwardRequest{Action: "update", ForwardID: f.ID, ExpectedRevision: f.Revision, Enabled: true, Name: f.Name, Config: &f.Config})
		if e != nil {
			return e
		}
		if !v.Ready {
			return ErrNetworkNotReady
		}
	}
	_, err := s.updatePortForward(ctx, tx, f.ID, f.Revision, f.Name, enabled, f.Config)
	return err
}

// ReconcileAccessRoute is one durable, restartable stage transition. It rechecks
// exact current receipts and dependency authority inside its write transaction.
func (s *Store) ReconcileAccessRoute(ctx context.Context, id string) error {
	return s.Tx(ctx, func(tx *sql.Tx) error {
		r, err := scanAccessRoute(tx.QueryRowContext(ctx, `SELECT `+accessRouteCols+` FROM access_routes WHERE id=?`, id))
		if err != nil {
			return err
		}
		if r.Stage == "retired" {
			return nil
		}
		ef, ee := scanForward(tx.QueryRowContext(ctx, `SELECT `+forwardCols+` FROM port_forwards WHERE id=?`, r.EntryForwardID))
		var xf domain.PortForward
		var xe error = ErrNotFound
		if r.IXForwardID != 0 {
			xf, xe = scanForward(tx.QueryRowContext(ctx, `SELECT `+forwardCols+` FROM port_forwards WHERE id=?`, r.IXForwardID))
		}
		if r.Stage == "stopping_entry" {
			if ee != nil && !errors.Is(ee, ErrNotFound) {
				return ee
			}
			if ee == nil {
				return nil
			}
			if r.IXForwardID == 0 {
				msg := "已清理入口转发"
				if r.Request.LandingNodeID > 0 {
					msg = "已清理入口转发，落地节点保留"
				}
				return s.setRouteMessage(ctx, tx, r, "retired", msg)
			}
			if xe != nil && !errors.Is(xe, ErrNotFound) {
				return xe
			}
			if xe == nil && !xf.Retired {
				if err = networkMaintenance(ctx, tx, xf.ServerID); err != nil {
					return err
				}
				if _, err = s.retirePortForward(ctx, tx, xf.ID, xf.Revision); err != nil {
					return err
				}
			}
			return s.setRouteMessage(ctx, tx, r, "stopping_ix", "入口已清理，等待中转 清理与流量结算")
		}
		if r.Stage == "stopping_ix" {
			if errors.Is(xe, ErrNotFound) {
				msg := "已清理两段转发"
				if r.Request.LandingNodeID > 0 {
					msg = "已清理两段转发，落地节点保留"
				}
				return s.setRouteMessage(ctx, tx, r, "retired", msg)
			}
			return xe
		}
		if ee != nil {
			return ee
		}
		if r.IXForwardID != 0 && xe != nil {
			return xe
		}
		if routeHash(ef.Config) != routeHash(routeForward(r.Request, false)) || (r.IXForwardID != 0 && routeHash(xf.Config) != routeHash(routeForward(r.Request, true))) {
			return ErrNetworkConflict
		}
		if r.Request.LandingNodeID > 0 {
			_, valid, err := s.routeSource(ctx, tx, r)
			if err != nil {
				return err
			}
			if !valid {
				if err = s.routeSetEnabled(ctx, tx, ef, false); err != nil {
					return err
				}
				return s.setRouteMessage(ctx, tx, r, "blocked", "落地节点未应用、已停用、端点已变化或分享失效，入口配置已关闭；请检查源节点后重新配置")
			}
		}
		// Downstream is made ready before the public entry. A missing private grant
		// parks the route here; the local authority remains the only grant issuer.
		if r.IXForwardID != 0 {
			if !xf.Enabled {
				if err = s.routeSetEnabled(ctx, tx, xf, true); err != nil {
					if errors.Is(err, ErrNetworkNotReady) {
						return s.setRouteMessage(ctx, tx, r, "pending_landing", "中转到落地尚未满足条件，请检查该段诊断或本机私网授权")
					}
					return err
				}
				return s.setRouteMessage(ctx, tx, r, "pending_ix", "正在配置中转到落地")
			}
			if !s.routeForwardReady(ctx, tx, xf) {
				if err = s.routeSetEnabled(ctx, tx, ef, false); err != nil {
					return err
				}
				return s.setRouteMessage(ctx, tx, r, "pending_ix", "中转到落地条件已变化，入口关闭；请检查中转诊断、出口或私网授权")
			}
			if !routeServerApplied(ctx, tx, xf.ServerID) {
				if ef.Enabled {
					if err = s.routeSetEnabled(ctx, tx, ef, false); err != nil {
						return err
					}
				}
				return s.setRouteMessage(ctx, tx, r, "pending_ix", "等待中转最新配置应用；入口保持关闭")
			}
		}
		entryPath := "入口到落地"
		if r.IXForwardID != 0 {
			entryPath = "入口到中转"
		}
		if !ef.Enabled {
			if err = s.routeSetEnabled(ctx, tx, ef, true); err != nil {
				if errors.Is(err, ErrNetworkNotReady) {
					return s.setRouteMessage(ctx, tx, r, "pending_entry", entryPath+"尚未满足条件，请检查该段诊断或本机私网授权")
				}
				return err
			}
			return s.setRouteMessage(ctx, tx, r, "pending_entry", "正在配置"+entryPath)
		}
		if !s.routeForwardReady(ctx, tx, ef) {
			if err = s.routeSetEnabled(ctx, tx, ef, false); err != nil {
				return err
			}
			return s.setRouteMessage(ctx, tx, r, "pending_entry", entryPath+"条件已变化，入口关闭；请检查诊断、出口或私网授权")
		}
		if !routeServerApplied(ctx, tx, ef.ServerID) {
			return s.setRouteMessage(ctx, tx, r, "pending_entry", "等待入口最新配置应用")
		}
		return s.setRouteMessage(ctx, tx, r, "applied", "线路配置已应用，请从客户端验证实际线路")
	})
}

// Route failures are reported without storing raw compiler/SQL errors, which
// can originate in credential-bearing configuration builders.
func (s *Store) AccessRouteReconcileFailed(ctx context.Context, id string) error {
	return s.Tx(ctx, func(tx *sql.Tx) error {
		r, err := scanAccessRoute(tx.QueryRowContext(ctx, `SELECT `+accessRouteCols+` FROM access_routes WHERE id=?`, id))
		if err != nil {
			return err
		}
		if r.Stage == "retired" {
			return nil
		}
		stage := r.Stage
		if !strings.HasPrefix(stage, "stopping_") {
			stage = "blocked"
			if f, e := scanForward(tx.QueryRowContext(ctx, `SELECT `+forwardCols+` FROM port_forwards WHERE id=?`, r.EntryForwardID)); e == nil {
				if e = s.routeSetEnabled(ctx, tx, f, false); e != nil {
					stage = r.Stage
				}
			}
		}
		return s.setRouteMessage(ctx, tx, r, stage, "线路协调暂未完成，请检查线路服务器诊断或维护状态，再重试配置")
	})
}
