package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
)

func TestCollectJSONTransports(t *testing.T) {
	for _, contentType := range []string{"application/json", "text/plain", "text/plain;charset=UTF-8"} {
		t.Run(contentType, func(t *testing.T) {
			h, cleanup := integrationHandler(t)
			defer cleanup()
			site := uuid.NewString()
			h.store.CacheSite(site, "salt", "web")
			e := echo.New()
			for _, tc := range []struct {
				name, body string
				status     int
			}{
				{"pageview", `{"site_id":"` + site + `","path":"/café","user_agent":"Mozilla/5.0"}`, 204},
				{"event", `{"site_id":"` + site + `","path":"/café","user_agent":"Mozilla/5.0","event_name":"purchase","props":{"plan":"pro"}}`, 204},
				{"malformed", `{"site_id":`, 400},
				{"empty", ``, 400},
				{"invalid site", `{"site_id":"invalid"}`, 400},
				{"invalid field", `{"site_id":"` + site + `","scroll_depth":101}`, 400},
			} {
				t.Run(tc.name, func(t *testing.T) {
					req := httptest.NewRequest(http.MethodPost, "/api/collect", strings.NewReader(tc.body))
					req.Header.Set(echo.HeaderContentType, contentType)
					rec := httptest.NewRecorder()
					if err := h.Collect(e.NewContext(req, rec)); err != nil {
						t.Fatal(err)
					}
					if rec.Code != tc.status {
						t.Fatalf("status %d, want %d: %s", rec.Code, tc.status, rec.Body.String())
					}
				})
			}
			if len(h.store.visitCh) != 1 || len(h.store.eventCh) != 1 {
				t.Fatal("expected only the valid pageview and event to be queued")
			}
			if visit := <-h.store.visitCh; visit.Path != "/café" || visit.SiteID != site {
				t.Fatalf("incorrect pageview: %+v", visit)
			}
			if event := <-h.store.eventCh; event.EventName != "purchase" || event.Path != "/café" {
				t.Fatalf("incorrect event: %+v", event)
			}
		})
	}
}
