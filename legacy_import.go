package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/eringen/nanolytica/internal/sqlitedb"
)

// Legacy files are opened read-only and never removed. Each site's import and
// completion marker commit together, so a crash can be retried without duplicates.
func importLegacy(ctx context.Context, u *UserDB, c *sqlitedb.Conn, teamID, defaultPath string) error {
	files := map[string]string{"default": defaultPath}
	entries, err := os.ReadDir(filepath.Dir(defaultPath))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".db") && entry.Name() != filepath.Base(defaultPath) {
			files[strings.TrimSuffix(entry.Name(), ".db")] = filepath.Join(filepath.Dir(defaultPath), entry.Name())
		}
	}
	for alias, path := range files {
		var completed int
		if err = c.QueryRow(ctx, "SELECT count(*) FROM legacy_imports WHERE source=?", alias).Scan(&completed); err != nil {
			return err
		}
		if completed != 0 {
			continue
		}
		info, statErr := os.Stat(path)
		if statErr != nil && !os.IsNotExist(statErr) {
			return statErr
		}
		if statErr == nil && !info.Mode().IsRegular() {
			return fmt.Errorf("legacy database is not a regular file: %s", path)
		}
		var src *sql.DB
		var salt string
		if statErr == nil {
			abs, err := filepath.Abs(path)
			if err != nil {
				return err
			}
			dsn := url.URL{Scheme: "file", Path: abs}
			dsn.RawQuery = "mode=ro"
			src, err = sql.Open("sqlite", dsn.String())
			if err != nil {
				return err
			}
			src.SetMaxOpenConns(1)
			var valid int
			err = src.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='table' AND name IN ('visits','bot_visits','settings')").Scan(&valid)
			if err != nil {
				src.Close()
				return fmt.Errorf("inspect legacy %s: %w", path, err)
			}
			if valid != 3 {
				src.Close()
				continue
			} // Do not import unrelated .db files.
			err = src.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='hash_salt'").Scan(&salt)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				src.Close()
				return err
			}
		} else if alias != "default" {
			continue
		}
		id, err := u.legacySite(alias)
		if err != nil {
			if src != nil {
				src.Close()
			}
			return err
		}
		if id == "" {
			var existingID string
			lookupErr := u.db.QueryRowContext(ctx, "SELECT id FROM sites WHERE team_id=? AND name=?", teamID, alias).Scan(&existingID)
			if lookupErr != nil && !errors.Is(lookupErr, sql.ErrNoRows) {
				if src != nil {
					src.Close()
				}
				return lookupErr
			}
			var site *Site
			if existingID != "" {
				site, err = u.GetSite(existingID)
			} else {
				site, err = u.CreateSite(teamID, alias, "web", "")
			}
			if err != nil {
				if src != nil {
					src.Close()
				}
				return err
			}
			id = site.ID
			if salt != "" {
				if _, err = u.db.ExecContext(ctx, "UPDATE sites SET salt=? WHERE id=?", salt, id); err != nil {
					if src != nil {
						src.Close()
					}
					return err
				}
			}
			if _, err = u.db.ExecContext(ctx, "INSERT INTO legacy_sites(alias,site_id) VALUES(?,?)", alias, id); err != nil {
				if src != nil {
					src.Close()
				}
				return err
			}
		}
		err = importLegacySite(ctx, c, src, id, alias)
		if src != nil {
			src.Close()
		}
		if err != nil {
			return fmt.Errorf("import %s: %w", path, err)
		}
	}
	return nil
}

func importLegacySite(ctx context.Context, c *sqlitedb.Conn, src *sql.DB, site, alias string) error {
	tx, err := c.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var visits, bots int
	if src != nil {
		var hasScroll int
		if err = src.QueryRowContext(ctx, "SELECT count(*) FROM pragma_table_info('visits') WHERE name='scroll_depth'").Scan(&hasScroll); err != nil {
			return err
		}
		scroll := "0"
		if hasScroll > 0 {
			scroll = "COALESCE(scroll_depth,0)"
		}
		rows, err := src.QueryContext(ctx, `SELECT visitor_id,session_id,ip_hash,browser,os,device,path,COALESCE(referrer,''),COALESCE(screen_size,''),timestamp,COALESCE(duration_sec,0),`+scroll+` FROM visits ORDER BY id`)
		if err != nil {
			return err
		}
		stmt, err := tx.PrepareContext(ctx, `INSERT INTO visits(site_id,visitor_id,session_id,ip_hash,browser,os,device,path,referrer,screen_size,timestamp,duration_sec,scroll_depth,received_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
		if err != nil {
			rows.Close()
			return err
		}
		for rows.Next() {
			var visitor, session, ip, browser, osName, device, path, referrer, screen string
			var at time.Time
			var duration, depth int
			if err = rows.Scan(&visitor, &session, &ip, &browser, &osName, &device, &path, &referrer, &screen, &at, &duration, &depth); err != nil {
				break
			}
			_, err = stmt.ExecContext(ctx, site, visitor, session, ip, browser, osName, device, path, referrer, screen, at.UnixMilli(), duration, depth, at.UnixMilli())
			if err != nil {
				break
			}
			visits++
		}
		rowsErr := rows.Err()
		rows.Close()
		stmt.Close()
		if err != nil {
			return err
		}
		if rowsErr != nil {
			return rowsErr
		}
		rows, err = src.QueryContext(ctx, `SELECT bot_name,ip_hash,user_agent,path,timestamp FROM bot_visits ORDER BY id`)
		if err != nil {
			return err
		}
		stmt, err = tx.PrepareContext(ctx, `INSERT INTO bot_visits(site_id,bot_name,ip_hash,user_agent,path,timestamp) VALUES(?,?,?,?,?,?)`)
		if err != nil {
			rows.Close()
			return err
		}
		for rows.Next() {
			var name, ip, ua, path string
			var at time.Time
			if err = rows.Scan(&name, &ip, &ua, &path, &at); err != nil {
				break
			}
			_, err = stmt.ExecContext(ctx, site, name, ip, ua, path, at.UnixMilli())
			if err != nil {
				break
			}
			bots++
		}
		rowsErr = rows.Err()
		rows.Close()
		stmt.Close()
		if err != nil {
			return err
		}
		if rowsErr != nil {
			return rowsErr
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO legacy_imports(source,site_id,visits,bots,imported_at) VALUES(?,?,?,?,?)`, alias, site, visits, bots, time.Now().UnixMilli()); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	slog.Info("legacy SQLite import complete", "site", alias, "visits", visits, "bots", bots)
	return nil
}
