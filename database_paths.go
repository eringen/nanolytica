package main

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	"github.com/eringen/nanolytica/internal/sqlitedb"
)

// Validate before opening writable connections so a mistaken destination cannot
// migrate an original per-site database or mix account and analytics schemas.
func validateDatabasePaths(legacy, users, analytics string) error {
	paths := []string{legacy, users, analytics}
	for i, path := range paths {
		abs, err := canonicalDatabasePath(path)
		if err != nil {
			return err
		}
		paths[i] = abs
		for j := 0; j < i; j++ {
			a, aErr := os.Stat(abs)
			b, bErr := os.Stat(paths[j])
			if abs == paths[j] || (aErr == nil && bErr == nil && os.SameFile(a, b)) {
				return fmt.Errorf("legacy, account and analytics database paths must be distinct: %s", abs)
			}
		}
		if i == 0 {
			continue
		}
		if _, err := os.Stat(abs); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return err
		}
		dsn := sqlitedb.FileURL(abs)
		dsn.RawQuery = "mode=ro"
		db, err := sql.Open("sqlite", dsn.String())
		if err != nil {
			return err
		}
		var legacyTables int
		err = db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='table' AND name IN ('visits','bot_visits','settings')").Scan(&legacyTables)
		db.Close()
		if err != nil {
			return fmt.Errorf("inspect database destination %s: %w", abs, err)
		}
		if legacyTables == 3 {
			return fmt.Errorf("database destination is a legacy source; choose a new file: %s", abs)
		}
	}
	return nil
}

func canonicalDatabasePath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err == nil {
		return resolved, nil
	}
	if !os.IsNotExist(err) {
		return "", err
	}
	parent, err := canonicalDatabasePath(filepath.Dir(abs))
	if err != nil {
		return "", err
	}
	return filepath.Join(parent, filepath.Base(abs)), nil
}
