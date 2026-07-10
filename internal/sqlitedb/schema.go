package sqlitedb

import "context"

// Schema is additive and versioned independently from account metadata.
func (c *Conn) Migrate(ctx context.Context) error {
	return c.Exec(ctx, `
CREATE TABLE IF NOT EXISTS analytics_schema(version INTEGER PRIMARY KEY);
CREATE TABLE IF NOT EXISTS visits (
 id INTEGER PRIMARY KEY, site_id TEXT NOT NULL, visitor_id TEXT NOT NULL DEFAULT '', session_id TEXT NOT NULL DEFAULT '', ip_hash TEXT NOT NULL DEFAULT '',
 browser TEXT NOT NULL DEFAULT '', os TEXT NOT NULL DEFAULT '', device TEXT NOT NULL DEFAULT '', path TEXT NOT NULL DEFAULT '', referrer TEXT NOT NULL DEFAULT '', screen_size TEXT NOT NULL DEFAULT '',
 country TEXT NOT NULL DEFAULT '', city TEXT NOT NULL DEFAULT '', timestamp INTEGER NOT NULL, duration_sec INTEGER NOT NULL DEFAULT 0, scroll_depth INTEGER NOT NULL DEFAULT 0,
 utm_source TEXT NOT NULL DEFAULT '', utm_medium TEXT NOT NULL DEFAULT '', utm_campaign TEXT NOT NULL DEFAULT '', utm_content TEXT NOT NULL DEFAULT '', utm_term TEXT NOT NULL DEFAULT '',
 lcp INTEGER NOT NULL DEFAULT 0, inp INTEGER NOT NULL DEFAULT 0, cls INTEGER NOT NULL DEFAULT 0, fcp INTEGER NOT NULL DEFAULT 0, ttfb INTEGER NOT NULL DEFAULT 0, cls_present INTEGER NOT NULL DEFAULT 0,
 page_id TEXT NOT NULL DEFAULT '', sample_seq INTEGER NOT NULL DEFAULT 0, record_kind TEXT NOT NULL DEFAULT '', received_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS visits_site_time ON visits(site_id,timestamp);
CREATE INDEX IF NOT EXISTS visits_site_visitor ON visits(site_id,visitor_id,timestamp);
CREATE INDEX IF NOT EXISTS visits_site_session ON visits(site_id,session_id,timestamp);
CREATE INDEX IF NOT EXISTS visits_site_sample ON visits(site_id,page_id,record_kind,sample_seq DESC);
CREATE UNIQUE INDEX IF NOT EXISTS visits_sample_identity ON visits(site_id,page_id,record_kind,sample_seq) WHERE page_id != '';
CREATE TABLE IF NOT EXISTS bot_visits(id INTEGER PRIMARY KEY, site_id TEXT NOT NULL, bot_name TEXT NOT NULL DEFAULT '', ip_hash TEXT NOT NULL DEFAULT '', user_agent TEXT NOT NULL DEFAULT '', path TEXT NOT NULL DEFAULT '', timestamp INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS bots_site_time ON bot_visits(site_id,timestamp);
CREATE TABLE IF NOT EXISTS events(id INTEGER PRIMARY KEY, site_id TEXT NOT NULL, visitor_id TEXT NOT NULL DEFAULT '', session_id TEXT NOT NULL DEFAULT '', event_name TEXT NOT NULL, path TEXT NOT NULL DEFAULT '', prop_keys TEXT NOT NULL DEFAULT '[]', prop_values TEXT NOT NULL DEFAULT '[]', value REAL, country TEXT NOT NULL DEFAULT '', browser TEXT NOT NULL DEFAULT '', os TEXT NOT NULL DEFAULT '', device TEXT NOT NULL DEFAULT '', utm_source TEXT NOT NULL DEFAULT '', utm_medium TEXT NOT NULL DEFAULT '', utm_campaign TEXT NOT NULL DEFAULT '', timestamp INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS events_site_time ON events(site_id,timestamp);
CREATE INDEX IF NOT EXISTS events_site_name ON events(site_id,event_name,timestamp);
CREATE TABLE IF NOT EXISTS legacy_imports(source TEXT PRIMARY KEY, site_id TEXT NOT NULL, visits INTEGER NOT NULL, bots INTEGER NOT NULL, imported_at INTEGER NOT NULL);
INSERT OR IGNORE INTO analytics_schema(version) VALUES(1);
`)
}
