package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/eringen/nanolytica/templates"
	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
)

func teamTestUser(t *testing.T, u *UserDB, email string) *User {
	t.Helper()
	user, err := u.CreateUser(email, "Test member", "team-password-123")
	if err != nil {
		t.Fatal(err)
	}
	if err = u.SetEmailVerified(user.ID); err != nil {
		t.Fatal(err)
	}
	user.EmailVerified = true
	return user
}
func joinTestTeam(t *testing.T, u *UserDB, owner, member *User, role string) {
	t.Helper()
	token, err := u.InviteTeamMember(owner.ID, owner.ID, member.Email, role)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = u.AcceptInvitation(member.ID, token); err != nil {
		t.Fatal(err)
	}
}
func TestTeamMigrationPreservesResources(t *testing.T) {
	for _, foreignKeys := range []string{"OFF", "ON"} {
		t.Run(foreignKeys, func(t *testing.T) {
			db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "old.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			db.SetMaxOpenConns(1)
			if _, err = db.Exec("PRAGMA foreign_keys=" + foreignKeys); err != nil {
				t.Fatal(err)
			}
			if _, err = db.Exec(`CREATE TABLE schema_versions(version INTEGER PRIMARY KEY,description TEXT NOT NULL,applied_at DATETIME DEFAULT CURRENT_TIMESTAMP)`); err != nil {
				t.Fatal(err)
			}
			for _, m := range sqliteMigrations[:13] {
				if err = applySQLiteMigration(db, m); err != nil {
					t.Fatal(err)
				}
			}
			_, err = db.Exec(`INSERT INTO users(id,email,password_hash,full_name,email_verified) VALUES('owner','owner@test.com','hash','Old Owner',1),('other','other@test.com','hash','Other',1);
 INSERT INTO sites(id,user_id,name,salt,public,currency,track_outbound) VALUES('site','owner','example.com','unchanged-salt',1,'EUR',1),('other-site','other','example.com','other-salt',0,'USD',0);
 INSERT INTO goals(id,site_id,user_id,name,kind,config) VALUES('goal','site','owner','Buy','pageview','{}');
 INSERT INTO funnels(id,site_id,user_id,name,steps) VALUES('funnel','site','owner','Checkout','[]');
 INSERT INTO combined_views(id,user_id,name,site_ids) VALUES('view','owner','All','["site"]');`)
			if err != nil {
				t.Fatal(err)
			}
			if err = runSQLiteMigrations(db); err != nil {
				t.Fatal(err)
			}
			if err = runSQLiteMigrations(db); err != nil {
				t.Fatal(err)
			}
			u := &UserDB{db: db}
			team, err := u.TeamAccess("owner", "owner")
			if err != nil || team.Role != TeamFull || team.OwnerID != "owner" {
				t.Fatalf("default team: %+v %v", team, err)
			}
			site, err := u.GetSite("site")
			if err != nil || site.TeamID != "owner" || site.Salt != "unchanged-salt" || !site.Public || site.Currency != "EUR" || !site.TrackOutbound {
				t.Fatalf("site changed: %+v %v", site, err)
			}
			for _, table := range []string{"goals", "funnels", "combined_views"} {
				var id string
				if err = db.QueryRow("SELECT team_id FROM " + table).Scan(&id); err != nil || id != "owner" {
					t.Fatalf("%s ownership: %s %v", table, id, err)
				}
			}
			rows, err := db.Query("PRAGMA foreign_key_check")
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			if rows.Next() {
				t.Fatal("migration left broken foreign keys")
			}
			rows.Close()
			if _, err = u.CreateSite("owner", "example.com", "web", ""); err == nil {
				t.Fatal("duplicate site within team allowed")
			}
			if _, err = u.CreateUser("new@test.com", "New", "team-password-123"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestTeamInvitationLifecycle(t *testing.T) {
	h, cleanup := integrationHandler(t)
	defer cleanup()
	u := h.userDB
	owner := teamTestUser(t, u, "owner@test.com")
	member := teamTestUser(t, u, "member@test.com")
	other := teamTestUser(t, u, "other@test.com")
	token, err := u.InviteTeamMember(owner.ID, owner.ID, " MEMBER@Test.com ", TeamRead)
	if err != nil {
		t.Fatal(err)
	}
	var stored string
	if err = u.db.QueryRow(`SELECT token_hash FROM team_invitations`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored == token || stored != invitationDigest(token) {
		t.Fatal("token not hashed")
	}
	if _, err = u.AcceptInvitation(other.ID, token); !errors.Is(err, ErrInvitation) {
		t.Fatalf("wrong email: %v", err)
	}
	if _, err = u.db.Exec(`UPDATE users SET email_verified=0 WHERE id=?`, member.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = u.AcceptInvitation(member.ID, token); !errors.Is(err, ErrInvitation) {
		t.Fatalf("unverified email: %v", err)
	}
	if err = u.SetEmailVerified(member.ID); err != nil {
		t.Fatal(err)
	}
	renewed, err := u.InviteTeamMember(owner.ID, owner.ID, member.Email, TeamFull)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = u.AcceptInvitation(member.ID, token); !errors.Is(err, ErrInvitation) {
		t.Fatal("old token survived resend")
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, err := u.AcceptInvitation(member.ID, renewed); results <- err }()
	}
	wg.Wait()
	close(results)
	successes := 0
	for err := range results {
		if err == nil {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("accepted %d times", successes)
	}
	team, err := u.TeamAccess(owner.ID, member.ID)
	if err != nil || team.Role != TeamFull {
		t.Fatalf("accepted role: %+v %v", team, err)
	}
	if _, err = u.InviteTeamMember(owner.ID, owner.ID, member.Email, TeamRead); !errors.Is(err, ErrAlreadyMember) {
		t.Fatalf("duplicate member: %v", err)
	}
	expired, err := u.InviteTeamMember(owner.ID, owner.ID, other.Email, TeamRead)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = u.db.Exec(`UPDATE team_invitations SET expires_at=0 WHERE token_hash=?`, invitationDigest(expired)); err != nil {
		t.Fatal(err)
	}
	if _, err = u.AcceptInvitation(other.ID, expired); !errors.Is(err, ErrInvitation) {
		t.Fatal("expired accepted")
	}
	revoked, err := u.InviteTeamMember(owner.ID, owner.ID, other.Email, TeamRead)
	if err != nil {
		t.Fatal(err)
	}
	inv, err := u.Invitation(revoked)
	if err != nil {
		t.Fatal(err)
	}
	if err = u.RevokeInvitation(owner.ID, owner.ID, inv.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = u.AcceptInvitation(other.ID, revoked); !errors.Is(err, ErrInvitation) {
		t.Fatal("revoked accepted")
	}
}
func TestTeamOwnershipAndAccountDeletion(t *testing.T) {
	h, cleanup := integrationHandler(t)
	defer cleanup()
	u := h.userDB
	owner := teamTestUser(t, u, "owner@test.com")
	member := teamTestUser(t, u, "member@test.com")
	joinTestTeam(t, u, owner, member, TeamFull)
	site, err := u.CreateSite(owner.ID, "shared.com", "web", "")
	if err != nil {
		t.Fatal(err)
	}
	goal, err := u.CreateGoal(owner.ID, site.ID, "Buy", GoalKindPageview, `{"path":"/buy"}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"", TeamRead} {
		if err = u.ChangeTeamMember(member.ID, owner.ID, owner.ID, role); !errors.Is(err, ErrTeamOwner) {
			t.Fatalf("owner change allowed: %v", err)
		}
	}
	if _, err = u.DeleteTeam(member.ID, owner.ID); !errors.Is(err, ErrTeamOwner) {
		t.Fatalf("member deleted team: %v", err)
	}
	if err = u.TransferTeam(member.ID, owner.ID, member.ID); !errors.Is(err, ErrTeamOwner) {
		t.Fatalf("member transferred team: %v", err)
	}
	if err = u.DeleteUser(owner.ID); !errors.Is(err, ErrOwnsTeam) {
		t.Fatalf("owner account deleted: %v", err)
	}
	if err = u.TransferTeam(owner.ID, owner.ID, member.ID); err != nil {
		t.Fatal(err)
	}
	if err = u.DeleteUser(owner.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := u.GetGoal(goal.ID); err != nil || got.TeamID != owner.ID {
		t.Fatalf("shared goal lost: %+v %v", got, err)
	}
	if got, err := u.GetSite(site.ID); err != nil || got == nil {
		t.Fatalf("shared site lost: %v", err)
	}
	if access, err := u.TeamAccess(owner.ID, member.ID); err != nil || access.OwnerID != member.ID {
		t.Fatalf("new owner: %+v %v", access, err)
	}
	ids, err := u.DeleteTeam(member.ID, owner.ID)
	if err != nil || len(ids) != 1 || ids[0] != site.ID {
		t.Fatalf("team deletion: %v %v", ids, err)
	}
	if got, _ := u.GetSite(site.ID); got != nil {
		t.Fatal("site survived team deletion")
	}
	if _, err = u.GetGoal(goal.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("goal survived deletion: %v", err)
	}
}
func teamTestRouter(h *Handler) *echo.Echo {
	e := echo.New()
	g := e.Group("/dashboard", createAuthMiddleware(h.userDB), requireVerifiedEmail(h.userDB), h.requireTeam)
	g.GET("/", h.DashboardHTML)
	g.GET("/settings", h.HandleSettingsPage)
	g.GET("/team", h.HandleTeamPage)
	g.POST("/team/invite", h.HandleTeamInvite)
	g.POST("/team/revoke", h.HandleTeamRevoke)
	g.POST("/team/member", h.HandleTeamMember)
	g.POST("/team/leave", h.HandleTeamLeave)
	g.POST("/team/transfer", h.HandleTeamTransfer)
	g.POST("/team/delete", h.HandleTeamDelete)
	g.POST("/team/create", h.HandleTeamCreate)
	g.POST("/api/sites", h.AddSite)
	g.DELETE("/api/sites", h.DeleteSite)
	g.PUT("/api/sites/public", h.HandleSetSitePublic)
	g.PUT("/api/sites/tracking", h.UpdateSiteTrackingHandler)
	g.PUT("/api/sites/currency", h.UpdateSiteCurrencyHandler)
	g.POST("/api/goals", h.CreateGoalHandler)
	g.DELETE("/api/goals", h.DeleteGoalHandler)
	g.POST("/api/funnels", h.CreateFunnelHandler)
	g.DELETE("/api/funnels", h.DeleteFunnelHandler)
	g.POST("/api/combined-views", h.CreateCombinedViewHandler)
	g.DELETE("/api/combined-views", h.DeleteCombinedViewHandler)
	g.GET("/fragments/setup", h.GetSetupFragment)
	g.GET("/api/export", h.ExportStatsCSV)
	g.GET("/api/report-data", h.GetReportDataJSON)
	g.GET("/fragments/insights/goals", h.GetInsightsGoalsFragment)
	g.PUT("/api/theme", h.HandleUpdateTheme)
	g.GET("/ws", h.HandleDashboardWS)
	e.GET("/invite", h.HandleInvitation)
	e.POST("/invite", h.HandleInvitation)
	e.POST("/login", h.HandleLogin)
	return e
}
func teamRequest(e *echo.Echo, user *User, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", echo.MIMEApplicationForm)
	if user != nil {
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: signSession(user.ID, user.AuthVersion)})
	}
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec
}
func TestTeamHTTPPermissions(t *testing.T) {
	h, cleanup := integrationHandler(t)
	defer cleanup()
	u := h.userDB
	owner := teamTestUser(t, u, "owner@test.com")
	reader := teamTestUser(t, u, "reader@test.com")
	outsider := teamTestUser(t, u, "outsider@test.com")
	joinTestTeam(t, u, owner, reader, TeamRead)
	site, err := u.CreateSite(owner.ID, "private.example", "web", "")
	if err != nil {
		t.Fatal(err)
	}
	e := teamTestRouter(h)
	mutations := []struct{ method, path string }{{"POST", "/api/sites"}, {"DELETE", "/api/sites"}, {"PUT", "/api/sites/public"}, {"PUT", "/api/sites/tracking"}, {"PUT", "/api/sites/currency"}, {"POST", "/api/goals"}, {"DELETE", "/api/goals"}, {"POST", "/api/funnels"}, {"DELETE", "/api/funnels"}, {"POST", "/api/combined-views"}, {"DELETE", "/api/combined-views"}, {"POST", "/team/invite"}, {"POST", "/team/revoke"}, {"POST", "/team/member"}, {"POST", "/team/transfer"}, {"POST", "/team/delete"}}
	for _, route := range mutations {
		rec := teamRequest(e, reader, route.method, "/dashboard"+route.path+"?team="+owner.ID, "")
		if rec.Code != 403 {
			t.Errorf("reader %s %s: %d", route.method, route.path, rec.Code)
		}
	}
	for _, path := range []string{"/", "/settings", "/team", "/fragments/setup", "/api/export", "/api/report-data", "/fragments/insights/goals"} {
		rec := teamRequest(e, outsider, "GET", "/dashboard"+path+"?team="+owner.ID+"&site="+site.ID, "")
		if rec.Code != 403 {
			t.Errorf("outsider %s: %d", path, rec.Code)
		}
	}
	rec := teamRequest(e, reader, "GET", "/dashboard/?team="+owner.ID, "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), site.Name) || strings.Contains(rec.Body.String(), "id=\"delete-site-btn\"") {
		t.Fatalf("reader dashboard: %d", rec.Code)
	}
	rec = teamRequest(e, reader, "GET", "/dashboard/fragments/setup?team="+owner.ID+"&site="+site.ID, "")
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "Save tracking") {
		t.Fatalf("reader setup: %d", rec.Code)
	}
	rec = teamRequest(e, reader, "GET", "/dashboard/fragments/setup?team="+reader.ID+"&site="+site.ID, "")
	if rec.Code == 200 {
		t.Fatal("site from another team accepted")
	}
	rec = teamRequest(e, reader, "PUT", "/dashboard/api/theme?team="+owner.ID, "theme=nord")
	if rec.Code != 200 {
		t.Fatalf("personal preference blocked: %d", rec.Code)
	}
	if err = u.ChangeTeamMember(owner.ID, owner.ID, reader.ID, TeamFull); err != nil {
		t.Fatal(err)
	}
	rec = teamRequest(e, reader, "POST", "/dashboard/api/sites?team="+owner.ID, "site_name=shared-created.example")
	if rec.Code != 200 {
		t.Fatalf("full access create: %d %s", rec.Code, rec.Body.String())
	}
	// Full-access members must update the selected team's site, not their own default team.
	for _, change := range []struct{ path, body string }{
		{"currency", `{"site_id":"` + site.ID + `","currency":"EUR"}`},
		{"tracking", `{"site_id":"` + site.ID + `","track_outbound":true,"track_downloads":true,"track_404":true}`},
	} {
		req := httptest.NewRequest("PUT", "/dashboard/api/sites/"+change.path+"?team="+owner.ID, strings.NewReader(change.body))
		req.Header.Set("Content-Type", echo.MIMEApplicationJSON)
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: signSession(reader.ID)})
		updated := httptest.NewRecorder()
		e.ServeHTTP(updated, req)
		if updated.Code != 200 {
			t.Fatalf("shared %s update: %d %s", change.path, updated.Code, updated.Body.String())
		}
	}
	updated, err := u.GetSite(site.ID)
	if err != nil || updated.Currency != "EUR" || !updated.TrackOutbound || !updated.TrackDownloads || !updated.Track404 {
		t.Fatalf("shared settings not saved: %+v %v", updated, err)
	}
	sites, err := u.ListSites(owner.ID)
	if err != nil || len(sites) != 2 {
		t.Fatalf("site stored outside team: %v %v", sites, err)
	}
	if err = u.ChangeTeamMember(owner.ID, owner.ID, reader.ID, ""); err != nil {
		t.Fatal(err)
	}
	rec = teamRequest(e, reader, "GET", "/dashboard/?team="+owner.ID, "")
	if rec.Code != 403 {
		t.Fatal("removed member retained access")
	}
}
func TestInvitationHTTPDoesNotAcceptOnGetAndSurvivesLogin(t *testing.T) {
	h, cleanup := integrationHandler(t)
	defer cleanup()
	u := h.userDB
	owner := teamTestUser(t, u, "owner@test.com")
	member := teamTestUser(t, u, "member@test.com")
	token, err := u.InviteTeamMember(owner.ID, owner.ID, member.Email, TeamRead)
	if err != nil {
		t.Fatal(err)
	}
	e := teamTestRouter(h)
	rec := teamRequest(e, member, "GET", "/invite?token="+token, "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Accept invitation") {
		t.Fatalf("review: %d", rec.Code)
	}
	if _, err = u.TeamAccess(owner.ID, member.ID); !errors.Is(err, ErrTeamAccess) {
		t.Fatal("GET accepted invitation")
	}
	var pending *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == invitationCookie {
			pending = c
		}
	}
	if pending == nil || !pending.HttpOnly {
		t.Fatal("missing invitation continuation")
	}
	req := httptest.NewRequest("POST", "/login", strings.NewReader(url.Values{"email": {member.Email}, "password": {"team-password-123"}}.Encode()))
	req.Header.Set("Content-Type", echo.MIMEApplicationForm)
	req.AddCookie(pending)
	login := httptest.NewRecorder()
	e.ServeHTTP(login, req)
	if login.Header().Get("Location") != "/invite?token="+token {
		t.Fatalf("lost invitation after login: %s", login.Header().Get("Location"))
	}
	rec = teamRequest(e, member, "POST", "/invite", "token="+token)
	if rec.Code != 303 || rec.Header().Get("Location") != "/dashboard/?team="+owner.ID {
		t.Fatalf("accept: %d %s", rec.Code, rec.Body.String())
	}
	// Production CSRF middleware must reject forged invitation acceptance.
	guarded := teamTestRouter(h)
	guarded.Use(middleware.CSRF())
	rec = teamRequest(guarded, member, "POST", "/invite", "token="+token)
	if rec.Code != 400 && rec.Code != 403 {
		t.Fatalf("CSRF missing: %d", rec.Code)
	}
}
func TestTeamWebSocketRemovalDisconnects(t *testing.T) {
	h, cleanup := integrationHandler(t)
	defer cleanup()
	owner := teamTestUser(t, h.userDB, "owner@test.com")
	reader := teamTestUser(t, h.userDB, "reader@test.com")
	joinTestTeam(t, h.userDB, owner, reader, TeamRead)
	h.wsHub = NewWSHub(h)
	defer h.wsHub.Shutdown()
	server := httptest.NewServer(teamTestRouter(h))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	header := http.Header{}
	header.Set("Cookie", sessionCookieName+"="+signSession(reader.ID))
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/dashboard/ws?team="+owner.ID, &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if err = wsjson.Write(ctx, conn, wsSubscribeMsg{Action: "subscribe", Tab: "reports"}); err != nil {
		t.Fatal(err)
	}
	rec := teamRequest(teamTestRouter(h), owner, "POST", "/dashboard/team/member?team="+owner.ID, "member="+reader.ID+"&role=remove")
	if rec.Code != 303 {
		t.Fatalf("remove: %d", rec.Code)
	}
	if _, _, err = conn.Read(ctx); err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("socket remained active: %v", err)
	}
}
func TestReadOnlyTemplateControls(t *testing.T) {
	ctx := templates.WithTeam(context.Background(), templates.TeamContext{ID: "team", CanEdit: false})
	var out strings.Builder
	if err := templates.InsightsFunnelsFragment(nil, nil, "site", "csrf").Render(ctx, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "funnel-create-btn") || strings.Contains(out.String(), "id=\"funnel-modal\"") {
		t.Fatal("reader has funnel controls")
	}
	out.Reset()
	if err := templates.InsightsGoalsFragment(&templates.GoalsViewModel{}).Render(ctx, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "goal-modal") || strings.Contains(out.String(), "New Goal") {
		t.Fatal("reader has goal controls")
	}
}
