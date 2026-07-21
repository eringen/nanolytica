package main

import "database/sql"

// Default team IDs retain the previous ownership IDs. Site IDs, salts, and
// analytics history remain unchanged. Rebuild resource tables to replace their
// user foreign keys with team foreign keys, including the site-name constraint.
func migrateTeams(tx *sql.Tx) error {
	_, err := tx.Exec(`
 CREATE TABLE teams (
   id TEXT PRIMARY KEY, name TEXT NOT NULL,
   owner_id TEXT NOT NULL REFERENCES users(id),
   created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
 );
 CREATE INDEX idx_teams_owner_id ON teams(owner_id);
 CREATE TABLE team_members (
   team_id TEXT NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
   user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
   role TEXT NOT NULL CHECK(role IN ('read', 'full')),
   PRIMARY KEY(team_id, user_id)
 );
 CREATE INDEX idx_team_members_user ON team_members(user_id);
 INSERT INTO teams(id, name, owner_id)
 SELECT id, CASE WHEN full_name != '' THEN full_name || '''s team' ELSE email || '''s team' END, id FROM users;
 INSERT INTO team_members SELECT id, owner_id, 'full' FROM teams;
 CREATE TRIGGER user_default_team AFTER INSERT ON users BEGIN
   INSERT INTO teams(id, name, owner_id) VALUES(NEW.id,
     CASE WHEN NEW.full_name != '' THEN NEW.full_name || '''s team' ELSE NEW.email || '''s team' END, NEW.id);
   INSERT INTO team_members VALUES(NEW.id, NEW.id, 'full');
 END;
 CREATE TABLE team_invitations (
   id TEXT PRIMARY KEY, team_id TEXT NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
   email TEXT NOT NULL COLLATE NOCASE, role TEXT NOT NULL CHECK(role IN ('read', 'full')),
   token_hash TEXT NOT NULL UNIQUE, expires_at INTEGER NOT NULL,
   created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
   UNIQUE(team_id, email)
 );
 CREATE TABLE sites_team (
   id TEXT PRIMARY KEY, team_id TEXT NOT NULL REFERENCES teams(id), name TEXT NOT NULL,
   salt TEXT NOT NULL, created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
   type TEXT NOT NULL DEFAULT 'web', platform TEXT NOT NULL DEFAULT '',
   public INTEGER NOT NULL DEFAULT 0, currency TEXT NOT NULL DEFAULT 'USD',
   track_outbound INTEGER NOT NULL DEFAULT 0, track_downloads INTEGER NOT NULL DEFAULT 0,
   track_404 INTEGER NOT NULL DEFAULT 0, UNIQUE(team_id, name)
 );
 INSERT INTO sites_team SELECT id, user_id, name, salt, created_at, type, platform, public, currency, track_outbound, track_downloads, track_404 FROM sites;
 CREATE TABLE combined_views_team (
   id TEXT PRIMARY KEY, team_id TEXT NOT NULL REFERENCES teams(id), name TEXT NOT NULL,
   site_ids TEXT NOT NULL, created_at DATETIME DEFAULT CURRENT_TIMESTAMP
 );
 INSERT INTO combined_views_team SELECT id, user_id, name, site_ids, created_at FROM combined_views;
 CREATE TABLE funnels_team (
   id TEXT PRIMARY KEY, site_id TEXT NOT NULL REFERENCES sites_team(id) ON DELETE CASCADE,
   team_id TEXT NOT NULL REFERENCES teams(id), name TEXT NOT NULL, steps TEXT NOT NULL,
   created_at DATETIME DEFAULT CURRENT_TIMESTAMP
 );
 INSERT INTO funnels_team SELECT id, site_id, user_id, name, steps, created_at FROM funnels;
 CREATE TABLE goals_team (
   id TEXT PRIMARY KEY, site_id TEXT NOT NULL REFERENCES sites_team(id) ON DELETE CASCADE,
   team_id TEXT NOT NULL REFERENCES teams(id), name TEXT NOT NULL, kind TEXT NOT NULL,
   config TEXT NOT NULL, created_at DATETIME DEFAULT CURRENT_TIMESTAMP
 );
 INSERT INTO goals_team SELECT id, site_id, user_id, name, kind, config, created_at FROM goals;
 DROP TABLE goals;
 DROP TABLE funnels;
 DROP TABLE combined_views;
 DROP TABLE sites;
 ALTER TABLE sites_team RENAME TO sites;
 ALTER TABLE combined_views_team RENAME TO combined_views;
 ALTER TABLE funnels_team RENAME TO funnels;
 ALTER TABLE goals_team RENAME TO goals;
 CREATE INDEX idx_sites_team_id ON sites(team_id);
 CREATE INDEX idx_combined_views_team_id ON combined_views(team_id);
 CREATE INDEX idx_funnels_site_id ON funnels(site_id);
 CREATE INDEX idx_funnels_team_id ON funnels(team_id);
 CREATE INDEX idx_goals_site_id ON goals(site_id);
 CREATE INDEX idx_goals_team_id ON goals(team_id);
 `)
	return err
}
