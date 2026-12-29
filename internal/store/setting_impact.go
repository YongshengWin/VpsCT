package store

import (
	"context"
	"database/sql"

	"ctlvps/internal/domain"
)

// SettingImpact describes what saving a server or node setting does on the
// agent, in the vocabulary of NetworkImpact. It is advisory: saving does not
// take a token, and the lists reflect the configuration at preview time.
type SettingImpact struct {
	ServerID      int64 `json:"server_id"`
	ServerEnabled bool  `json:"server_enabled"`
	// RuntimeChange is false when no process or kernel rule is touched.
	RuntimeChange bool `json:"runtime_change"`
	// RestartCount counts every listed item that is restarted, the edited
	// node included. The two Other counts leave the edited node out.
	RestartCount         int                    `json:"restart_count"`
	OtherRestartNodes    int                    `json:"other_restart_nodes"`
	OtherRestartForwards int                    `json:"other_restart_forwards"`
	RestartScope         string                 `json:"restart_scope"`
	Nodes                []NetworkImpactNode    `json:"nodes"`
	Forwards             []NetworkImpactForward `json:"forwards"`
}

// ImpactInventory reads the administrative view of every node and forward of
// a server in one snapshot, described as the given (possibly not yet saved)
// server row would hold them.
func (s *Store) ImpactInventory(ctx context.Context, server domain.Server) ([]NetworkImpactNode, []NetworkImpactForward, error) {
	var nodes []NetworkImpactNode
	var forwards []NetworkImpactForward
	err := s.Tx(ctx, func(tx *sql.Tx) error {
		var err error
		if nodes, err = s.impactNodes(ctx, tx, server); err != nil {
			return err
		}
		forwards, err = s.impactForwards(ctx, tx, server.ID)
		return err
	})
	return nodes, forwards, err
}

// NormalizeServerCandidate applies the normalization a save would, so a
// candidate row built for a preview equals the row that would be stored.
func NormalizeServerCandidate(v *domain.Server) error {
	if err := normalizeServerIPv6(v); err != nil {
		return err
	}
	return normalizeResolveStrategy(v)
}

// CheckNodeResolveStrategy reports the error SetNodeResolveStrategy would
// return for this node and strategy, without changing anything.
func (s *Store) CheckNodeResolveStrategy(ctx context.Context, id int64, strategy string) (domain.Node, domain.Server, error) {
	var n domain.Node
	var sv domain.Server
	err := s.Tx(ctx, func(tx *sql.Tx) error {
		var err error
		n, err = s.scanNode(tx.QueryRowContext(ctx, `SELECT `+nodeCols+` FROM nodes WHERE id=?`, id))
		if isNoRows(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		sv, err = s.checkNodeResolveStrategy(ctx, tx, n, strategy)
		return err
	})
	return n, sv, err
}
