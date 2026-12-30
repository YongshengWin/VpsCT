package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"ctlvps/internal/auth"
	"ctlvps/internal/domain"
)

func (s *Store) UpdateAccessRoute(ctx context.Context, id string, in AccessRouteRequest, audit domain.AuditEvent) (AccessRoute, error) {
	var out AccessRoute
	err := s.Tx(ctx, func(tx *sql.Tx) error {
		existing, e := scanAccessRoute(tx.QueryRowContext(ctx, `SELECT `+accessRouteCols+` FROM access_routes WHERE id=?`, id))
		if e != nil {
			return e
		}
		if existing.Stage == "retired" || strings.HasPrefix(existing.Stage, "stopping_") {
			return ErrNetworkConflict
		}
		if in.ExpectedRevision != existing.Revision {
			return ErrNetworkConflict
		}
		if !validNetworkImpactToken(in.ExpectedImpact) {
			return ErrNetworkImpactRequired
		}
		v, e := s.routePreview(ctx, tx, in, &existing)
		if e != nil {
			return e
		}
		if v.Token != in.ExpectedImpact {
			return ErrNetworkImpactChanged
		}
		if !v.Ready {
			return ErrNetworkNotReady
		}
		candidate := v.Candidate
		for _, sid := range routeServers(candidate) {
			if e = networkMaintenance(ctx, tx, sid); e != nil {
				return e
			}
		}
		ef, e := scanForward(tx.QueryRowContext(ctx, `SELECT `+forwardCols+` FROM port_forwards WHERE id=?`, existing.EntryForwardID))
		if e != nil {
			return e
		}
		var xf domain.PortForward
		if existing.IXForwardID != 0 {
			xf, e = scanForward(tx.QueryRowContext(ctx, `SELECT `+forwardCols+` FROM port_forwards WHERE id=?`, existing.IXForwardID))
			if e != nil {
				return e
			}
		}
		newEF := routeForward(candidate, false)
		newXF := routeForward(candidate, true)
		efChanged := routeHash(ef.Config) != routeHash(newEF)
		xfChanged := existing.IXForwardID != 0 && routeHash(xf.Config) != routeHash(newXF)
		landingChanged := existing.Request.LandingNodeID != candidate.LandingNodeID
		reconfigure := efChanged || xfChanged || landingChanged

		if reconfigure {
			if _, e = s.updatePortForward(ctx, tx, ef.ID, ef.Revision, candidate.Name+" / 入口", false, newEF); e != nil {
				return e
			}
			if existing.IXForwardID != 0 {
				if _, e = s.updatePortForward(ctx, tx, xf.ID, xf.Revision, candidate.Name+" / 中转", xf.Enabled && !xfChanged, newXF); e != nil {
					return e
				}
			}
		} else {
			if _, e = s.updatePortForward(ctx, tx, ef.ID, ef.Revision, candidate.Name+" / 入口", ef.Enabled, newEF); e != nil {
				return e
			}
			if existing.IXForwardID != 0 {
				if _, e = s.updatePortForward(ctx, tx, xf.ID, xf.Revision, candidate.Name+" / 中转", xf.Enabled, newXF); e != nil {
					return e
				}
			}
		}

		now := fmtTime(s.Now())
		if existing.SubscriptionID != nil && existing.Name != candidate.Name {
			if _, e = tx.ExecContext(ctx, `UPDATE subscriptions SET name=?, updated_at=? WHERE id=?`, candidate.Name, now, *existing.SubscriptionID); e != nil {
				return e
			}
		}

		nextStage, nextMsg := existing.Stage, existing.Message
		if reconfigure {
			nextStage = "pending_landing"
			nextMsg = "组网配置已更新，正在重新校验并按顺序下发"
		}
		var landingNode any
		if candidate.LandingNodeID > 0 {
			landingNode = candidate.LandingNodeID
		}
		raw, _ := json.Marshal(candidate)
		newHash := candidate.fingerprint()
		res, e := tx.ExecContext(ctx, `UPDATE access_routes SET name=?,request=?,request_hash=?,landing_node_id=?,stage=?,message=?,revision=revision+1,updated_at=? WHERE id=? AND revision=?`, candidate.Name, string(raw), newHash, landingNode, nextStage, nextMsg, now, existing.ID, existing.Revision)
		if e != nil {
			return e
		}
		affected, _ := res.RowsAffected()
		if affected == 0 {
			return ErrNetworkConflict
		}
		audit.Action, audit.Target = "route.update", existing.ID
		audit.Detail = []byte(`{}`)
		if e = s.addAudit(ctx, tx, audit); e != nil {
			return e
		}
		out, e = scanAccessRoute(tx.QueryRowContext(ctx, `SELECT `+accessRouteCols+` FROM access_routes WHERE id=?`, existing.ID))
		return e
	})
	return out, err
}

func (s *Store) CreateAccessRoute(ctx context.Context, in AccessRouteRequest, audit domain.AuditEvent) (AccessRoute, error) {
	var out AccessRoute
	hash := in.fingerprint()
	err := s.Tx(ctx, func(tx *sql.Tx) error {
		old, e := scanAccessRoute(tx.QueryRowContext(ctx, `SELECT `+accessRouteCols+` FROM access_routes WHERE id=?`, in.ID))
		if e == nil {
			if old.requestHash != hash {
				return ErrNetworkOperationConflict
			}
			out = old
			return nil
		}
		if !errors.Is(e, ErrNotFound) {
			return e
		}
		if !validNetworkImpactToken(in.ExpectedImpact) {
			return ErrNetworkImpactRequired
		}
		v, e := s.routePreview(ctx, tx, in, nil)
		if e != nil {
			return e
		}
		if v.Token != in.ExpectedImpact {
			return ErrNetworkImpactChanged
		}
		if !v.Ready {
			return ErrNetworkNotReady
		}
		// Persist the exact candidate used by the preview, not browser defaults.
		candidate := v.Candidate
		var count int
		if e = tx.QueryRowContext(ctx, `SELECT count(*) FROM access_routes`).Scan(&count); e != nil {
			return e
		}
		if count >= 256 {
			return ErrForwardCapacity
		}
		ef, e := s.createPortForward(ctx, tx, domain.PortForward{ServerID: in.EntryServerID, Name: in.Name + " / 入口", Config: routeForward(candidate, false), Enabled: false})
		if e != nil {
			return e
		}
		var ixServer, ixForward any
		if in.IXServerID != 0 {
			xf, e := s.createPortForward(ctx, tx, domain.PortForward{ServerID: in.IXServerID, Name: in.Name + " / 中转", Config: routeForward(candidate, true), Enabled: false})
			if e != nil {
				return e
			}
			ixServer, ixForward = in.IXServerID, xf.ID
		}
		var landingNode, subID any
		stageMsg := "等待转发条件确认"
		if candidate.LandingNodeID > 0 {
			token := auth.NewSubscriptionToken()
			sub := domain.Subscription{Name: in.Name, Kind: domain.SubGenerated, Token: token, TokenHash: auth.HashToken(token), TokenHint: auth.TokenHint(token), Enabled: true, OwnerUserID: 0, NodeSelection: domain.NodeSelection{RouteIDs: []string{in.ID}}}
			if audit.UserID != nil {
				sub.OwnerUserID = *audit.UserID
			}
			if e = s.createSubscription(ctx, tx, &sub); e != nil {
				return e
			}
			landingNode = candidate.LandingNodeID
			subID = sub.ID
			stageMsg = "等待落地节点及转发条件确认"
		}
		now := fmtTime(s.Now())
		raw, _ := json.Marshal(candidate)
		_, e = tx.ExecContext(ctx, `INSERT INTO access_routes(id,request_hash,name,request,entry_server_id,ix_server_id,landing_node_id,entry_forward_id,ix_forward_id,subscription_id,stage,message,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,'pending_landing',?,?,?)`, in.ID, hash, in.Name, string(raw), in.EntryServerID, ixServer, landingNode, ef.ID, ixForward, subID, stageMsg, now, now)
		if e != nil {
			return e
		}
		audit.Action, audit.Target = "route.create", in.ID
		audit.Detail = []byte(`{}`)
		if e = s.addAudit(ctx, tx, audit); e != nil {
			return e
		}
		out, e = scanAccessRoute(tx.QueryRowContext(ctx, `SELECT `+accessRouteCols+` FROM access_routes WHERE id=?`, in.ID))
		return e
	})
	return out, err
}

func (s *Store) RequireUnmanagedForward(ctx context.Context, q querier, id int64) error {
	var owned bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM access_routes WHERE entry_forward_id=? OR ix_forward_id=?)`, id, id).Scan(&owned)
	if err != nil {
		return err
	}
	if owned {
		return ErrRouteOwned
	}
	return nil
}

func (s *Store) StopAccessRoute(ctx context.Context, id string, revision int64, audit domain.AuditEvent) error {
	return s.Tx(ctx, func(tx *sql.Tx) error {
		r, err := scanAccessRoute(tx.QueryRowContext(ctx, `SELECT `+accessRouteCols+` FROM access_routes WHERE id=?`, id))
		if err != nil {
			return err
		}
		if r.Stage == "retired" || strings.HasPrefix(r.Stage, "stopping_") {
			return nil
		}
		if r.Revision != revision {
			return ErrNetworkConflict
		}
		f, err := scanForward(tx.QueryRowContext(ctx, `SELECT `+forwardCols+` FROM port_forwards WHERE id=?`, r.EntryForwardID))
		if err != nil {
			return err
		}
		if err = networkMaintenance(ctx, tx, f.ServerID); err != nil {
			return err
		}
		if _, err = s.retirePortForward(ctx, tx, f.ID, f.Revision); err != nil {
			return err
		}
		if err = s.setRouteMessage(ctx, tx, r, "stopping_entry", "正在关闭入口，等待清理与最终计量"); err != nil {
			return err
		}
		audit.Action, audit.Target = "route.stop", id
		audit.Detail = []byte(`{}`)
		return s.addAudit(ctx, tx, audit)
	})
}
func (s *Store) RetryAccessRoute(ctx context.Context, id string, revision int64, audit domain.AuditEvent) error {
	return s.Tx(ctx, func(tx *sql.Tx) error {
		r, err := scanAccessRoute(tx.QueryRowContext(ctx, `SELECT `+accessRouteCols+` FROM access_routes WHERE id=?`, id))
		if err != nil {
			return err
		}
		if r.Revision != revision || r.Stage == "retired" {
			return ErrNetworkRetryConflict
		}
		for _, sid := range routeServers(r.Request) {
			if err = networkMaintenance(ctx, tx, sid); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE server_network_generations SET generation=generation+1 WHERE server_id IN (?,?)`, r.Request.EntryServerID, r.Request.IXServerID)
		if err != nil {
			return err
		}
		audit.Action, audit.Target = "route.retry", id
		audit.Detail = []byte(`{}`)
		if err = s.addAudit(ctx, tx, audit); err != nil {
			return err
		}
		return s.setRouteMessage(ctx, tx, r, r.Stage, "已提交重试，等待转发配置重新应用")
	})
}
