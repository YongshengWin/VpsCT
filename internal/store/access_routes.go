package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"ctlvps/internal/domain"
)

var ErrAccessRoute = errors.New("线路配置无效")
var ErrAccessRouteInUse = errors.New("该服务器或落地节点仍被线路引用，请先停止并完成转发清理")
var ErrRouteOwned = errors.New("该转发由线路维护，请在线路配置中停止并清理")

type AccessRouteRequest struct {
	ID                  string   `json:"operation_id"`
	Name                string   `json:"name"`
	EntryServerID       int64    `json:"entry_server_id"`
	IXServerID          int64    `json:"ix_server_id"`
	LandingNodeID       int64    `json:"landing_node_id"`
	LandingProtocol     string   `json:"landing_protocol,omitempty"`
	LandingSourceHost   string   `json:"landing_source_host,omitempty"`
	EntryPort           int      `json:"entry_port"`
	IXPort              int      `json:"ix_port"`
	AdvertiseHost       string   `json:"advertise_host"`
	IXHost              string   `json:"ix_host"`
	LandingHost         string   `json:"landing_host"`
	LandingPort         int      `json:"landing_port"`
	Network             string   `json:"network"`
	EntryEgressID       int64    `json:"entry_egress_id"`
	EntryEgressRevision int64    `json:"entry_egress_revision"`
	IXEgressID          int64    `json:"ix_egress_id"`
	IXEgressRevision    int64    `json:"ix_egress_revision"`
	SourceMode          string   `json:"source_mode"`
	SourceCIDRs         []string `json:"source_cidrs"`
	ExpectedImpact      string   `json:"expected_impact,omitempty"`
	ExpectedRevision    int64    `json:"expected_revision,omitempty"`
}

type AccessRoute struct {
	LandingNodeName   string             `json:"landing_node_name,omitempty"`
	LandingServerName string             `json:"landing_server_name,omitempty"`
	ID                string             `json:"id"`
	Name              string             `json:"name"`
	Request           AccessRouteRequest `json:"request"`
	EntryForwardID    int64              `json:"entry_forward_id"`
	IXForwardID       int64              `json:"ix_forward_id"`
	SubscriptionID    *int64             `json:"subscription_id"`
	Stage             string             `json:"stage"`
	Message           string             `json:"message"`
	Revision          int64              `json:"revision"`
	EntryStatus       string             `json:"entry_status,omitempty"`
	IXStatus          string             `json:"ix_status,omitempty"`
	CreatedAt         string             `json:"created_at"`
	UpdatedAt         string             `json:"updated_at"`
	requestHash       string
}

type AccessRoutePreview struct {
	Ready                bool                    `json:"ready"`
	Token                string                  `json:"token"`
	Candidate            AccessRouteRequest      `json:"candidate"`
	Entry                NetworkReadiness        `json:"entry"`
	IX                   NetworkReadiness        `json:"ix"`
	Checks               []NetworkReadinessCheck `json:"checks"`
	WaitingAuthorization bool                    `json:"waiting_authorization"`
}

const accessRouteCols = `id,name,request,entry_forward_id,ix_forward_id,subscription_id,stage,message,revision,created_at,updated_at,request_hash`

func scanAccessRoute(row interface{ Scan(...any) error }) (AccessRoute, error) {
	var r AccessRoute
	var raw string
	var sub, ix sql.NullInt64
	err := row.Scan(&r.ID, &r.Name, &raw, &r.EntryForwardID, &ix, &sub, &r.Stage, &r.Message, &r.Revision, &r.CreatedAt, &r.UpdatedAt, &r.requestHash)
	if isNoRows(err) {
		return r, ErrNotFound
	}
	if err != nil {
		return r, err
	}
	err = json.Unmarshal([]byte(raw), &r.Request)
	r.SubscriptionID = intPtr(sub)
	r.IXForwardID = ix.Int64
	return r, err
}
func (s *Store) AccessRoute(ctx context.Context, id string) (AccessRoute, error) {
	return scanAccessRoute(s.db.QueryRowContext(ctx, `SELECT `+accessRouteCols+` FROM access_routes WHERE id=?`, id))
}
func (s *Store) AccessRoutes(ctx context.Context, serverID int64) ([]AccessRoute, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+accessRouteCols+` FROM access_routes WHERE ?=0 OR json_extract(request,'$.entry_server_id')=? OR json_extract(request,'$.ix_server_id')=? OR json_extract(request,'$.landing_node_id') IN (SELECT id FROM nodes WHERE server_id=?) ORDER BY created_at DESC,id LIMIT 256`, serverID, serverID, serverID, serverID)
	if err != nil {
		return nil, err
	}
	out := []AccessRoute{}
	for rows.Next() {
		r, e := scanAccessRoute(rows)
		if e != nil {
			rows.Close()
			return nil, e
		}
		out = append(out, r)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].Request.LandingNodeID > 0 {
			_ = s.db.QueryRowContext(ctx, `SELECT n.name,COALESCE(sv.name,'外部节点') FROM nodes n LEFT JOIN servers sv ON sv.id=n.server_id WHERE n.id=?`, out[i].Request.LandingNodeID).Scan(&out[i].LandingNodeName, &out[i].LandingServerName)
		}
		out[i].EntryStatus = s.transitServerStatus(ctx, out[i].Request.EntryServerID)
		if out[i].Request.IXServerID != 0 {
			out[i].IXStatus = s.transitServerStatus(ctx, out[i].Request.IXServerID)
		}
	}
	return out, nil
}

// AccessRouteLanding gates every subscription request against current route
// intent, exact receipts, enabled resources and source-node authority.
func (s *Store) AccessRouteLanding(ctx context.Context, id string) (AccessRoute, domain.Node, bool, error) {
	var r AccessRoute
	var n domain.Node
	valid := false
	err := s.Tx(ctx, func(tx *sql.Tx) error {
		var err error
		r, err = scanAccessRoute(tx.QueryRowContext(ctx, `SELECT `+accessRouteCols+` FROM access_routes WHERE id=?`, id))
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if r.Stage != "applied" || r.Request.LandingNodeID == 0 {
			return nil
		}
		forwardIDs := []int64{r.EntryForwardID}
		if r.IXForwardID != 0 {
			forwardIDs = append(forwardIDs, r.IXForwardID)
		}
		for i, fid := range forwardIDs {
			f, e := scanForward(tx.QueryRowContext(ctx, `SELECT `+forwardCols+` FROM port_forwards WHERE id=?`, fid))
			if errors.Is(e, ErrNotFound) {
				return nil
			}
			if e != nil {
				return e
			}
			if !f.Enabled || f.Retired || routeHash(f.Config) != routeHash(routeForward(r.Request, i == 1)) || !routeServerApplied(ctx, tx, f.ServerID) || !s.routeForwardReady(ctx, tx, f) {
				return nil
			}
		}
		n, valid, err = s.routeSource(ctx, tx, r)
		return err
	})
	return r, n, valid, err
}

func requireNoAccessRoutes(ctx context.Context, q querier, id int64, server bool) error {
	clause := "landing_node_id=?"
	args := []any{id}
	if server {
		clause = "entry_server_id=? OR ix_server_id=? OR landing_node_id IN (SELECT id FROM nodes WHERE server_id=?)"
		args = []any{id, id, id}
	}
	var used bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM access_routes WHERE `+clause+`)`, args...).Scan(&used)
	if err != nil && strings.Contains(err.Error(), "no such table: access_routes") {
		var version int
		if e := q.QueryRowContext(ctx, `SELECT MAX(version) FROM schema_version`).Scan(&version); e == nil && version < 40 {
			return nil
		}
	}
	if err != nil {
		return err
	}
	if used {
		return ErrAccessRouteInUse
	}
	return nil
}

// A zero relay is an entry-to-landing route; persisted preexisting routes retain their relay.
func routeServers(in AccessRouteRequest) []int64 {
	ids := []int64{in.EntryServerID}
	if in.IXServerID != 0 {
		ids = append(ids, in.IXServerID)
	}
	return ids
}
