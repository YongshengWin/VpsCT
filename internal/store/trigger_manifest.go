package store

import (
	"fmt"
	"strings"
)

// The trigger manifest is the declarative description of every trigger that
// a fully migrated database must contain. Migrations stay the only thing that
// changes a database; the manifest is what the migrated result is checked
// against (trigger_manifest_test.go), so a new column on a table that feeds
// agent desired state cannot be added without deciding whether it advances
// the server network generation.
//
// Adding a column to a table listed in generationTables:
//  1. Decide whether a change to it can alter internal/desired.Build output.
//  2. If not, add it to that table's Ignored map with the reason.
//  3. If so, add it to a trigger's Columns (or declare a new trigger) and, in
//     the same new migration, DROP and re-CREATE the trigger using
//     generationTriggerSQL so the database matches the manifest.

// generationTrigger declares one trigger that advances
// server_network_generations.generation.
type generationTrigger struct {
	Name  string
	Event string // "INSERT", "UPDATE" or "DELETE"; always AFTER
	// Columns are the columns whose change fires an UPDATE trigger.
	Columns []string
	// AnyColumn marks an UPDATE trigger without an UPDATE OF list. Columns
	// then records every column of the table, so a new one is still reviewed.
	AnyColumn bool
	// Guard is a row predicate. For UPDATE it is ANDed in front of the
	// derived "NEW.c IS NOT OLD.c OR ..." change test.
	Guard string
	// When replaces Guard and the derived change test verbatim. It exists for
	// triggers whose historic condition is not of the derived form.
	When string
	// Target is the WHERE clause of the default bump statement; empty bumps
	// every server.
	Target string
	// Body replaces the default bump statement with verbatim statements.
	Body []string
	// Opaque marks a historic trigger whose body is not reproduced here. Its
	// name, table, event and columns are still checked; it cannot be rendered.
	Opaque bool
}

// generationTable classifies every column of a table that feeds desired state.
type generationTable struct {
	Table    string
	Triggers []generationTrigger
	// Ignored maps each column that deliberately does not advance the
	// generation to the reason.
	Ignored map[string]string
}

// invariantTrigger is a trigger that enforces or maintains an invariant and
// does not itself advance the generation.
type invariantTrigger struct{ Name, Table string }

const (
	bumpStatement = "UPDATE server_network_generations SET generation=generation+1"
	// bumpUpsertNew also creates the generation row for a server that had none.
	bumpUpsertNew = "INSERT INTO server_network_generations(server_id,generation) VALUES(NEW.server_id,1) ON CONFLICT(server_id) DO UPDATE SET generation=generation+1"
	// bumpUpsertOld tolerates the cascade from a deleted server.
	bumpUpsertOld          = "INSERT INTO server_network_generations(server_id,generation) SELECT OLD.server_id,1 WHERE EXISTS(SELECT 1 FROM servers WHERE id=OLD.server_id) ON CONFLICT(server_id) DO UPDATE SET generation=generation+1"
	requireBinding         = "INSERT INTO server_network_requirements(server_id,binding_version) VALUES(NEW.server_id,1) ON CONFLICT(server_id) DO NOTHING"
	targetShareServers     = "server_id IN (SELECT server_id FROM nodes WHERE share_id=NEW.id AND source='deployed')"
	targetNodeServers      = "server_id IN (OLD.server_id,NEW.server_id)"
	guardDeployedEitherRow = "(NEW.source='deployed' OR OLD.source='deployed')"
)

// generationSettingKeys are the settings rows that are inputs of desired state.
var generationSettingKeys = []string{"core.singbox_version", "core.snell_version", "core.singbox_sha256", "core.snell_sha256", "connlog.self_enabled", "core.mita_version", "core.mita_sha256"}

func settingKeyIn(row string) string {
	return row + ".key IN ('" + strings.Join(generationSettingKeys, "','") + "')"
}

// generationTables lists, per table, which columns advance the generation and
// which explicitly do not. Every column of a listed table is in exactly one
// of the two groups.
var generationTables = []generationTable{
	{
		Table: "nodes",
		Triggers: []generationTrigger{
			{Name: "network_generation_node_insert", Event: "INSERT", Guard: "NEW.source='deployed'", Target: "server_id=NEW.server_id"},
			{Name: "network_generation_node_delete", Event: "DELETE", Guard: "OLD.source='deployed'", Target: "server_id=OLD.server_id"},
			{Name: "transit_node_insert", Event: "INSERT", Guard: "NEW.source='transit'", Body: []string{
				"INSERT INTO server_network_requirements(server_id,binding_version,egress_version,wireguard_version) VALUES(NEW.server_id,1,1,CASE WHEN NEW.protocol='wireguard' THEN 1 ELSE 0 END) ON CONFLICT(server_id) DO UPDATE SET egress_version=1,wireguard_version=max(wireguard_version,excluded.wireguard_version)",
				bumpUpsertNew,
			}},
			{Name: "network_generation_node_update", Event: "UPDATE",
				Columns: []string{"name", "protocol", "server_params", "source", "server_id", "listen_port", "share_id", "enabled", "sort_order", "revoked"},
				Guard:   guardDeployedEitherRow, Target: targetNodeServers},
			{Name: "network_generation_node_projection", Event: "UPDATE",
				Columns: []string{"core", "params", "port", "server"},
				When:    guardDeployedEitherRow + " AND (NEW.core IS NOT OLD.core OR NEW.params IS NOT OLD.params OR NEW.port IS NOT OLD.port OR (NEW.server IS NOT OLD.server AND EXISTS(SELECT 1 FROM node_networks WHERE node_id=NEW.id AND json_extract(policy,'$.advertise_mode')='override')))",
				Target:  targetNodeServers},
			{Name: "network_generation_node_resolve_strategy", Event: "UPDATE",
				Columns: []string{"resolve_strategy"},
				Guard:   guardDeployedEitherRow, Target: targetNodeServers},
		},
		Ignored: map[string]string{
			"id":                  "primary key, never rewritten",
			"external_sub_id":     "only set on imported nodes, which are not deployed",
			"chain_front_node_id": "only set on chain nodes, which are not deployed",
			"owner_user_id":       "panel ownership",
			"tags":                "panel metadata",
			"original_name":       "feed identity of imported nodes",
			"exit_region":         "panel and subscription display",
			"created_at":          "timestamp",
			"updated_at":          "timestamp",
		},
	},
	{
		Table: "servers",
		Triggers: []generationTrigger{
			{Name: "network_generation_server_insert", Event: "INSERT", Body: []string{
				"INSERT INTO server_network_generations(server_id,generation) VALUES(NEW.id,1)",
			}},
			{Name: "network_generation_server_update", Event: "UPDATE",
				Columns: []string{"name", "public_host", "core_mode", "ipv4_only", "cert_mode", "enabled", "resolve_strategy"},
				Target:  "server_id=NEW.id"},
			{Name: "network_generation_server_ipv6", Event: "UPDATE",
				Columns: []string{"public_host_ipv6"},
				When:    "OLD.public_host_ipv6 IS NOT NEW.public_host_ipv6",
				Target:  "server_id=NEW.id"},
		},
		Ignored: map[string]string{
			"id":                       "primary key, never rewritten",
			"region":                   "panel metadata",
			"tags":                     "panel metadata",
			"notes":                    "panel metadata",
			"quota_bytes":              "controller-side accounting",
			"quota_reset_day":          "controller-side accounting",
			"quota_billing":            "controller-side accounting",
			"is_nat":                   "controller-side admission; mappings travel through server_nat_configs",
			"traffic_unit":             "panel display",
			"tx_compensation":          "delivered in the heartbeat response, not desired state",
			"tx_compensation_revision": "delivered in the heartbeat response, not desired state",
			"created_at":               "timestamp",
			"updated_at":               "timestamp",
		},
	},
	{
		Table: "shares",
		Triggers: []generationTrigger{
			{Name: "network_generation_share_update", Event: "UPDATE",
				Columns: []string{"status", "connlog_enabled"}, Target: targetShareServers},
			{Name: "network_generation_share_access", Event: "UPDATE",
				Columns: []string{"expires_at", "quota_bytes", "billing_mode"}, Target: targetShareServers},
			{Name: "network_generation_share_targets", Event: "UPDATE",
				Columns: []string{"targets"}, Target: targetShareServers},
			// Advances only when a per-entry quota crosses its limit.
			{Name: "network_generation_share_node_usage", Event: "UPDATE",
				Columns: []string{"node_usage"}, Opaque: true},
		},
		Ignored: map[string]string{
			"id":              "primary key, never rewritten",
			"name":            "panel metadata",
			"user_id":         "panel ownership",
			"extra_node_ids":  "subscription content only",
			"reset_day":       "controller-side accounting",
			"template_id":     "subscription rendering",
			"notes":           "panel metadata",
			"subscription_id": "subscription rendering",
			"period_start":    "controller-side accounting",
			"used_upload":     "usage increments must not republish; crossing the quota is published through status",
			"used_download":   "usage increments must not republish; crossing the quota is published through status",
			"public_id":       "immutable browser-facing identifier",
			"created_at":      "timestamp",
			"updated_at":      "timestamp",
		},
	},
	{
		// Only the rows named by generationSettingKeys advance the generation.
		Table: "settings",
		Triggers: []generationTrigger{
			{Name: "network_generation_setting_insert", Event: "INSERT", Guard: settingKeyIn("NEW")},
			{Name: "network_generation_setting_update", Event: "UPDATE", AnyColumn: true,
				Columns: []string{"key", "value"},
				When:    "(" + settingKeyIn("NEW") + " OR " + settingKeyIn("OLD") + ") AND (NEW.key IS NOT OLD.key OR NEW.value IS NOT OLD.value)"},
			{Name: "network_generation_setting_delete", Event: "DELETE", Guard: settingKeyIn("OLD")},
		},
	},
	{
		Table: "node_networks",
		Triggers: []generationTrigger{
			{Name: "network_generation_insert", Event: "INSERT", Body: []string{requireBinding, bumpUpsertNew}},
			{Name: "network_generation_update", Event: "UPDATE", AnyColumn: true,
				Columns: []string{"node_id", "server_id", "revision", "policy", "egress_profile_id", "egress_revision", "updated_at"},
				Body:    []string{requireBinding, bumpUpsertNew}},
			{Name: "network_generation_delete", Event: "DELETE", Body: []string{bumpUpsertOld}},
		},
	},
	{
		// Bindings and forwards pin an immutable profile revision, so only the
		// switch that blocks them is an input here.
		Table: "egress_profiles",
		Triggers: []generationTrigger{
			{Name: "network_generation_profile", Event: "UPDATE",
				Columns: []string{"enabled"},
				When:    "OLD.enabled<>NEW.enabled AND EXISTS(SELECT 1 FROM node_networks WHERE egress_profile_id=NEW.id)",
				Body:    []string{bumpUpsertNew}},
			{Name: "forward_generation_profile", Event: "UPDATE",
				Columns: []string{"enabled"},
				When:    "OLD.enabled<>NEW.enabled AND EXISTS(SELECT 1 FROM port_forwards WHERE egress_profile_id=NEW.id)",
				Body:    []string{bumpUpsertNew}},
		},
		Ignored: map[string]string{
			"id":               "primary key, never rewritten",
			"server_id":        "immutable owner",
			"name":             "panel metadata",
			"kind":             "immutable after creation",
			"current_revision": "consumers pin egress_revision in node_networks and port_forwards",
			"created_at":       "timestamp",
			"updated_at":       "timestamp",
		},
	},
	{
		Table: "port_forwards",
		Triggers: []generationTrigger{
			{Name: "forward_generation_insert", Event: "INSERT", Body: []string{
				"INSERT INTO server_network_requirements(server_id,binding_version,forward_version) VALUES(NEW.server_id,1,1) ON CONFLICT(server_id) DO UPDATE SET forward_version=1",
				bumpUpsertNew,
			}},
			{Name: "forward_generation_update", Event: "UPDATE", AnyColumn: true,
				Columns: []string{"id", "server_id", "name", "config", "listen_port", "egress_profile_id", "egress_revision", "enabled", "revision", "retired", "created_at", "updated_at", "engine", "effective_engine", "engine_reason", "quota_bytes", "quota_billing", "rate_up", "rate_down", "backup_host", "backup_port", "active_target"},
				Body:    []string{bumpUpsertNew}},
			{Name: "forward_generation_delete", Event: "DELETE", Body: []string{bumpUpsertOld}},
		},
	},
	{
		Table: "server_nat_configs",
		Triggers: []generationTrigger{
			{Name: "nat_publication_insert", Event: "INSERT", Target: "server_id=NEW.server_id"},
			{Name: "nat_publication_update", Event: "UPDATE",
				Columns: []string{"revision", "config"},
				When:    "NEW.revision<>OLD.revision OR NEW.config IS NOT OLD.config",
				Target:  "server_id=NEW.server_id"},
		},
		Ignored: map[string]string{
			"server_id":  "primary key, never rewritten",
			"updated_at": "timestamp",
		},
	},
}

// invariantTriggers must exist; their bodies are owned by the migrations.
var invariantTriggers = []invariantTrigger{
	{"egress_credentials_immutable", "egress_profile_credentials"},
	{"egress_revision_immutable", "egress_profile_revisions"},
	{"forward_identity_immutable", "port_forwards"},
	{"forward_revision_immutable", "port_forward_revisions"},
	{"forward_revision_update", "port_forwards"},
	{"listener_forward_delete", "port_forwards"},
	{"listener_forward_insert", "port_forwards"},
	{"listener_forward_update", "port_forwards"},
	{"listener_node_delete", "nodes"},
	{"listener_node_insert", "nodes"},
	{"listener_node_update", "nodes"},
	{"listener_reservation_conflict", "server_listener_reservations"},
	{"listener_reservation_immutable", "server_listener_reservations"},
	// Reactions to a generation change, not sources of one.
	{"network_generation_supersedes", "server_network_generations"},
	{"publication_generation_retry", "server_network_generations"},
	{"network_interface_delete", "network_interfaces"},
	{"node_chain_origin_insert", "nodes"},
	{"node_egress_requirement_insert", "node_networks"},
	{"node_egress_requirement_update", "node_networks"},
	{"node_meter_insert", "nodes"},
	{"node_meter_update", "nodes"},
	{"node_mita_insert", "nodes"},
	{"node_mita_update", "nodes"},
	{"node_network_requirement_insert", "node_networks"},
	{"node_network_requirement_update", "node_networks"},
	{"node_network_source", "node_networks"},
	{"node_network_source_update", "nodes"},
	{"node_ssh_requirement_insert", "node_networks"},
	{"node_ssh_requirement_update", "node_networks"},
	{"node_wg_access_insert", "nodes"},
	{"node_wireguard_requirement_insert", "node_networks"},
	{"node_wireguard_requirement_update", "node_networks"},
	{"personal_template_delete_owner", "personal_templates"},
	{"personal_template_kind_in_use", "rule_templates"},
	{"personal_template_owner_immutable", "personal_templates"},
	{"revoke_api_keys_security", "users"},
	{"rule_template_save_version", "rule_templates"},
	{"share_personal_template_insert", "share_personal_templates"},
	{"share_personal_template_transfer", "shares"},
	{"share_personal_template_update", "share_personal_templates"},
	{"shares_public_id_immutable", "shares"},
	{"shares_public_id_required", "shares"},
	{"transit_node_delete", "nodes"},
	{"transit_server_delete", "servers"},
	{"xray_required_insert", "nodes"},
}

// when returns the trigger's WHEN expression, or "" when it is unconditional.
func (g generationTrigger) when() string {
	if g.When != "" {
		return g.When
	}
	if g.Event != "UPDATE" || g.AnyColumn {
		return g.Guard
	}
	changed := make([]string, len(g.Columns))
	for i, c := range g.Columns {
		changed[i] = "NEW." + c + " IS NOT OLD." + c
	}
	test := strings.Join(changed, " OR ")
	if g.Guard == "" {
		return test
	}
	if len(changed) > 1 {
		test = "(" + test + ")"
	}
	return g.Guard + " AND " + test
}

// generationTriggerSQL renders the CREATE TRIGGER statement, without a
// trailing semicolon, that the manifest declares for a generation trigger.
// A future migration that adds a generation-relevant column updates the
// manifest and embeds this output after dropping the previous trigger:
//
//	sql, err := generationTriggerSQL("servers", "network_generation_server_update")
//	migration := "DROP TRIGGER network_generation_server_update;\n" + sql + ";"
//
// A migration is immutable once released, so it must embed the rendered text
// as it was at that time rather than call this function at run time.
func generationTriggerSQL(table, name string) (string, error) {
	for _, t := range generationTables {
		if t.Table != table {
			continue
		}
		for _, g := range t.Triggers {
			if g.Name == name {
				return renderGenerationTrigger(t.Table, g)
			}
		}
	}
	return "", fmt.Errorf("trigger %s on %s is not in the manifest", name, table)
}

func renderGenerationTrigger(table string, g generationTrigger) (string, error) {
	if g.Opaque {
		return "", fmt.Errorf("trigger %s has a historic body that the manifest does not reproduce", g.Name)
	}
	var b strings.Builder
	b.WriteString("CREATE TRIGGER " + g.Name + " AFTER " + g.Event)
	switch {
	case g.Event != "UPDATE":
		if len(g.Columns) > 0 || g.AnyColumn {
			return "", fmt.Errorf("trigger %s: columns apply to UPDATE only", g.Name)
		}
	case g.AnyColumn:
	case len(g.Columns) == 0:
		return "", fmt.Errorf("trigger %s: UPDATE needs columns", g.Name)
	default:
		b.WriteString(" OF " + strings.Join(g.Columns, ","))
	}
	b.WriteString(" ON " + table)
	if w := g.when(); w != "" {
		b.WriteString("\n WHEN " + w)
	}
	b.WriteString(" BEGIN\n")
	body := g.Body
	if len(body) == 0 {
		stmt := bumpStatement
		if g.Target != "" {
			stmt += " WHERE " + g.Target
		}
		body = []string{stmt}
	}
	for _, stmt := range body {
		b.WriteString(" " + stmt + ";\n")
	}
	b.WriteString(" END")
	return b.String(), nil
}
