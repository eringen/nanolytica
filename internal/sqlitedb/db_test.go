package sqlitedb

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestSQLiteAnalytics(t *testing.T) {
	c, err := Open(filepath.Join(t.TempDir(), "analytics.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx := context.Background()
	if err = c.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 3, 8, 7, 30, 0, 0, time.UTC)
	b, err := c.PrepareBatch(ctx, "INSERT INTO visits (site_id,timestamp) VALUES")
	if err != nil {
		t.Fatal(err)
	}
	if err = b.Append("one", at); err != nil {
		t.Fatal(err)
	}
	if err = b.Send(); err != nil {
		t.Fatal(err)
	}
	var got time.Time
	var date string
	var hour int
	if err = c.QueryRow(ctx, "SELECT timestamp,toDate(timestamp,?),toHour(timestamp,?) FROM visits WHERE site_id=?", "America/New_York", "America/New_York", "one").Scan(&got, &date, &hour); err != nil {
		t.Fatal(err)
	}
	if !got.Equal(at) || date != "2026-03-08" || hour != 3 {
		t.Fatalf("DST conversion: %v %s %d", got, date, hour)
	}
	var p75 float64
	if err = c.QueryRow(ctx, "SELECT percentile75(v) FROM (SELECT 1 AS v UNION ALL SELECT 2 UNION ALL SELECT 3 UNION ALL SELECT 100)").Scan(&p75); err != nil || p75 != 3 {
		t.Fatal(p75, err)
	}
	b, err = c.PrepareBatch(ctx, "INSERT INTO visits (site_id,timestamp) VALUES")
	if err != nil {
		t.Fatal(err)
	}
	if err = b.Append("rollback", at); err != nil {
		t.Fatal(err)
	}
	b.Abort()
	var count int
	if err = c.QueryRow(ctx, "SELECT count(*) FROM visits").Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	if err = c.Migrate(ctx); err != nil {
		t.Fatal("repeat migration:", err)
	}
}
