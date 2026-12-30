package store

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"testing"

	"ctlvps/internal/domain"
)

type schemaTrigger struct{ Table, SQL string }

func normalizeSQL(s string) string { return strings.Join(strings.Fields(s), " ") }

var triggerHeader = regexp.MustCompile(`^CREATE TRIGGER (\w+) (BEFORE|AFTER) (INSERT|UPDATE|DELETE)(?: OF ([\w,]+))? ON (\w+) `)

func readTriggers(db *sql.DB) (map[string]schemaTrigger, error) {
	rows, err := db.Query(`SELECT name,tbl_name,sql FROM sqlite_master WHERE type='trigger'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]schemaTrigger{}
	for rows.Next() {
		var name string
		var t schemaTrigger
		if err := rows.Scan(&name, &t.Table, &t.SQL); err != nil {
			return nil, err
		}
		t.SQL = normalizeSQL(t.SQL)
		out[name] = t
	}
	return out, rows.Err()
}

func tableColumns(db *sql.DB, table string) ([]string, error) {
	rows, err := db.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// manifestProblems compares a migrated database with the trigger manifest and
// returns one line per difference.
func manifestProblems(db *sql.DB) ([]string, error) {
	actual, err := readTriggers(db)
	if err != nil {
		return nil, err
	}
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	expected := map[string]bool{}
	claim := func(name string) bool {
		if expected[name] {
			add("trigger %s is declared more than once in the manifest", name)
			return false
		}
		expected[name] = true
		return true
	}
	for _, t := range generationTables {
		bumping := map[string]string{}
		for _, g := range t.Triggers {
			if !claim(g.Name) {
				continue
			}
			for _, c := range g.Columns {
				bumping[c] = g.Name
			}
			got, ok := actual[g.Name]
			if !ok {
				add("generation trigger %s on %s is missing from the database", g.Name, t.Table)
				continue
			}
			m := triggerHeader.FindStringSubmatch(got.SQL)
			if m == nil {
				add("generation trigger %s has an unrecognised header: %s", g.Name, got.SQL)
				continue
			}
			if got.Table != t.Table || m[5] != t.Table {
				add("generation trigger %s is on %s, manifest says %s", g.Name, got.Table, t.Table)
			}
			if m[2] != "AFTER" || m[3] != g.Event {
				add("generation trigger %s is %s %s, manifest says AFTER %s", g.Name, m[2], m[3], g.Event)
			}
			want := strings.Join(g.Columns, ",")
			if g.AnyColumn || g.Event != "UPDATE" {
				want = ""
			}
			if m[4] != want {
				add("generation trigger %s watches UPDATE OF [%s], manifest says [%s]", g.Name, m[4], want)
			}
			if g.Opaque {
				continue
			}
			rendered, err := renderGenerationTrigger(t.Table, g)
			if err != nil {
				add("%v", err)
			} else if normalizeSQL(rendered) != got.SQL {
				add("generation trigger %s differs from the manifest\n database: %s\n manifest: %s", g.Name, got.SQL, normalizeSQL(rendered))
			}
		}
		columns, err := tableColumns(db, t.Table)
		if err != nil {
			return nil, err
		}
		if len(columns) == 0 {
			add("manifest table %s does not exist", t.Table)
		}
		present := map[string]bool{}
		for _, c := range columns {
			present[c] = true
			_, ignored := t.Ignored[c]
			_, bumps := bumping[c]
			switch {
			case ignored && bumps:
				add("column %s.%s is both ignored and watched by %s", t.Table, c, bumping[c])
			case !ignored && !bumps:
				add("column %s.%s is not classified: add it to a generation trigger or to Ignored in trigger_manifest.go", t.Table, c)
			}
		}
		for c := range t.Ignored {
			if !present[c] {
				add("manifest ignores %s.%s, which does not exist", t.Table, c)
			}
		}
		for c, name := range bumping {
			if !present[c] {
				add("manifest trigger %s watches %s.%s, which does not exist", name, t.Table, c)
			}
		}
	}
	for _, v := range invariantTriggers {
		if !claim(v.Name) {
			continue
		}
		got, ok := actual[v.Name]
		if !ok {
			add("invariant trigger %s on %s is missing from the database", v.Name, v.Table)
		} else if got.Table != v.Table {
			add("invariant trigger %s is on %s, manifest says %s", v.Name, got.Table, v.Table)
		}
	}
	for name, got := range actual {
		if !expected[name] {
			add("trigger %s on %s is not in the manifest", name, got.Table)
		}
	}
	sort.Strings(problems)
	return problems, nil
}

func TestTriggerManifestMatchesMigratedSchema(t *testing.T) {
	problems, err := manifestProblems(openTest(t).DB())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range problems {
		t.Error(p)
	}
}

// The renderer offered to future migrations reproduces every existing
// generation trigger whose body the manifest carries.
func TestGenerationTriggerSQLMatchesDatabase(t *testing.T) {
	actual, err := readTriggers(openTest(t).DB())
	if err != nil {
		t.Fatal(err)
	}
	rendered := 0
	for _, table := range generationTables {
		for _, g := range table.Triggers {
			sql, err := generationTriggerSQL(table.Table, g.Name)
			if g.Opaque {
				if err == nil {
					t.Errorf("%s: opaque trigger rendered", g.Name)
				}
				continue
			}
			if err != nil {
				t.Errorf("%s: %v", g.Name, err)
				continue
			}
			rendered++
			if got := actual[g.Name].SQL; normalizeSQL(sql) != got {
				t.Errorf("%s\n database: %s\n rendered: %s", g.Name, got, normalizeSQL(sql))
			}
		}
	}
	if rendered != 25 {
		t.Fatalf("rendered %d generation triggers, want 25", rendered)
	}
	if _, err := generationTriggerSQL("servers", "missing"); err == nil {
		t.Fatal("unknown trigger rendered")
	}
	const want = "CREATE TRIGGER network_generation_node_resolve_strategy AFTER UPDATE OF resolve_strategy ON nodes\n" +
		" WHEN (NEW.source='deployed' OR OLD.source='deployed') AND NEW.resolve_strategy IS NOT OLD.resolve_strategy BEGIN\n" +
		" UPDATE server_network_generations SET generation=generation+1 WHERE server_id IN (OLD.server_id,NEW.server_id);\n" +
		" END"
	if got, _ := generationTriggerSQL("nodes", "network_generation_node_resolve_strategy"); got != want {
		t.Fatalf("rendered text changed:\n%s", got)
	}
}

// The manifest check must notice schema drift in each direction.
func TestTriggerManifestDetectsDrift(t *testing.T) {
	cases := []struct{ name, ddl, want string }{
		{"unclassified column", `ALTER TABLE servers ADD COLUMN drift TEXT NOT NULL DEFAULT ''`, "column servers.drift is not classified"},
		{"unclassified column under an any-column trigger", `ALTER TABLE node_networks ADD COLUMN drift TEXT NOT NULL DEFAULT ''`, "column node_networks.drift is not classified"},
		{"unexpected trigger", `CREATE TRIGGER drift AFTER DELETE ON users BEGIN SELECT 1; END`, "trigger drift on users is not in the manifest"},
		{"missing invariant trigger", `DROP TRIGGER node_mita_update`, "invariant trigger node_mita_update on nodes is missing"},
		{"missing generation trigger", `DROP TRIGGER network_generation_share_targets`, "generation trigger network_generation_share_targets on shares is missing"},
		{"changed column list", `DROP TRIGGER network_generation_share_targets;
			CREATE TRIGGER network_generation_share_targets AFTER UPDATE OF targets,notes ON shares WHEN NEW.targets IS NOT OLD.targets BEGIN
			UPDATE server_network_generations SET generation=generation+1 WHERE server_id IN (SELECT server_id FROM nodes WHERE share_id=NEW.id AND source='deployed'); END`,
			"generation trigger network_generation_share_targets watches UPDATE OF [targets,notes], manifest says [targets]"},
		{"changed setting keys", `DROP TRIGGER network_generation_setting_delete;
			CREATE TRIGGER network_generation_setting_delete AFTER DELETE ON settings WHEN OLD.key IN ('core.singbox_version') BEGIN
			UPDATE server_network_generations SET generation=generation+1; END`,
			"generation trigger network_generation_setting_delete differs from the manifest"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			db := openTest(t).DB()
			if _, err := db.Exec(c.ddl); err != nil {
				t.Fatal(err)
			}
			problems, err := manifestProblems(db)
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range problems {
				if strings.HasPrefix(p, c.want) {
					return
				}
			}
			t.Fatalf("drift not reported; problems: %q", problems)
		})
	}
}

// The mieru pin is an input of desired state, so saving it must advance the
// generation of every server like the sing-box and Snell pins do.
func TestMitaSettingsAdvanceNetworkGeneration(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	sv := &domain.Server{Name: "mita-generation", PublicHost: "203.0.113.61", Enabled: true}
	if err := s.CreateServer(ctx, sv); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO server_network_generations(server_id,generation) VALUES(?,1)`, sv.ID); err != nil {
		t.Fatal(err)
	}
	generation := func() (g int64) {
		t.Helper()
		if err := s.db.QueryRowContext(ctx, `SELECT generation FROM server_network_generations WHERE server_id=?`, sv.ID).Scan(&g); err != nil {
			t.Fatal(err)
		}
		return g
	}
	for _, key := range []string{"core.mita_version", "core.mita_sha256"} {
		before := generation()
		if err := s.SetSetting(ctx, key, "fixture-"+key); err != nil {
			t.Fatal(err)
		}
		if generation() <= before {
			t.Fatalf("%s did not advance the network generation", key)
		}
	}
}
