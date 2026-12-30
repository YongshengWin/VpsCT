package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
)

// SupportedSchemaVersion is the highest database schema this program can open.
// Release packaging records it so an upgrade can be refused before the running
// service is stopped, instead of discovering ErrSchemaTooNew during startup.
func SupportedSchemaVersion() int { return len(migrations) }

// SchemaVersion reports the schema recorded in the open database.
func (s *Store) SchemaVersion(ctx context.Context) (int, error) {
	return readSchemaVersion(ctx, s.db)
}

func readSchemaVersion(ctx context.Context, db *sql.DB) (int, error) {
	var version int
	if err := db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version),0) FROM schema_version`).Scan(&version); err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return 0, nil
		}
		return 0, err
	}
	return version, nil
}

// DatabaseSchemaVersion reads the recorded schema of a database file without
// migrating or otherwise modifying it. It is safe while the service is running.
func DatabaseSchemaVersion(ctx context.Context, path string) (int, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return 0, err
	}
	if !info.Mode().IsRegular() {
		return 0, errors.New("database is not a regular file")
	}
	dsn := "file:" + (&url.URL{Path: path}).EscapedPath() + "?mode=ro&_pragma=busy_timeout(5000)&_pragma=query_only(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	return readSchemaVersion(ctx, db)
}

// SchemaEntry implements the installer preflight commands:
//
//	ctlvpsd schema-version           highest schema this program supports
//	ctlvpsd schema-version DATABASE  schema recorded in an existing database
//
// Both print one integer. Neither starts the service or changes the database.
func SchemaEntry(args []string) (bool, error) {
	if len(args) == 0 || args[0] != "schema-version" {
		return false, nil
	}
	switch len(args) {
	case 1:
		fmt.Println(SupportedSchemaVersion())
		return true, nil
	case 2:
		version, err := DatabaseSchemaVersion(context.Background(), args[1])
		if err != nil {
			return true, err
		}
		fmt.Println(version)
		return true, nil
	}
	return true, errors.New("usage: ctlvpsd schema-version [DATABASE]")
}
