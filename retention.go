package main

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/eringen/nanolytica/internal/sqlitedb"
)

// Short write transactions let collection continue while old records expire.
func cleanupAnalytics(ctx context.Context, c *sqlitedb.Conn, cutoff time.Time) error {
	for _, table := range []string{"visits", "bot_visits", "events"} {
		for {
			result, err := c.DB.ExecContext(ctx, "DELETE FROM "+table+" WHERE id IN (SELECT id FROM "+table+" WHERE timestamp<? LIMIT 5000)", cutoff.UnixMilli())
			if err != nil {
				return fmt.Errorf("retention %s: %w", table, err)
			}
			n, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if n < 5000 {
				break
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	return nil
}

func startRetention(c *sqlitedb.Conn, days int) func() {
	if days <= 0 {
		return func() {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			work, stop := context.WithTimeout(ctx, 5*time.Minute)
			err := cleanupAnalytics(work, c, time.Now().AddDate(0, 0, -days))
			stop()
			if err != nil && ctx.Err() == nil {
				slog.Error("analytics retention failed", "error", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return func() { cancel(); wg.Wait() }
}
