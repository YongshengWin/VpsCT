package store

import (
	"context"
	"path/filepath"
	"testing"
)

func TestDatabaseSchemaVersionReadsWithoutMigrating(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ctlvps.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if got, err := s.SchemaVersion(ctx); err != nil || got != SupportedSchemaVersion() {
		t.Fatalf("open store schema = %d, %v; want %d", got, err, SupportedSchemaVersion())
	}
	// A newer test build has migrated the same file. The running service keeps
	// its connection open while the installer preflight reads the version.
	newer := SupportedSchemaVersion() + 2
	if _, err := s.db.ExecContext(ctx, `DELETE FROM schema_version; INSERT INTO schema_version(version) VALUES (?)`, newer); err != nil {
		t.Fatal(err)
	}
	if got, err := DatabaseSchemaVersion(ctx, path); err != nil || got != newer {
		t.Fatalf("live database schema = %d, %v; want %d", got, err, newer)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if got, err := DatabaseSchemaVersion(ctx, path); err != nil || got != newer {
		t.Fatalf("stopped database schema = %d, %v; want %d", got, err, newer)
	}
	// Reading must not have downgraded or migrated anything.
	if _, err := Open(path); err == nil {
		t.Fatal("older program opened a newer database")
	}
	if _, err := DatabaseSchemaVersion(ctx, filepath.Join(t.TempDir(), "missing.db")); err == nil {
		t.Fatal("missing database reported a schema version")
	}
	if handled, err := SchemaEntry([]string{"schema-version", path, "extra"}); !handled || err == nil {
		t.Fatal("extra arguments accepted")
	}
	if handled, _ := SchemaEntry([]string{"version"}); handled {
		t.Fatal("unrelated command handled")
	}
}
