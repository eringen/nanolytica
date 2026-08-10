package main

import (
	"github.com/labstack/echo/v4"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAutomaticEventPrivacy(t *testing.T) {
	h, cleanup := testHandler(t)
	defer cleanup()
	user, _ := h.userDB.CreateUser("privacy@test.com", "User", "password12345678")
	site, _ := h.userDB.CreateSite(user.ID, "privacy.test", "web", "")
	for _, name := range []string{"nanolytica_outbound", "nanolytica_file_download", "nanolytica_404", "custom"} {
		t.Run(name, func(t *testing.T) {
			key, want := "url", "https://other.test/account"
			if name == "nanolytica_404" {
				key = "referrer"
				want = "https://other.test"
			}
			raw := "https://user:secret@other.test/account?email=secret#token"
			if name == "custom" {
				want = raw
			}
			body := `{"site_id":"` + site.ID + `","path":"/","event_name":"` + name + `","props":{"` + key + `":"` + raw + `"}}`
			req := httptest.NewRequest(http.MethodPost, "/api/collect", strings.NewReader(body))
			req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			rec := httptest.NewRecorder()
			if err := h.Collect(echo.New().NewContext(req, rec)); err != nil {
				t.Fatal(err)
			}
			if rec.Code != 204 {
				t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
			}
			event := <-h.store.eventCh
			if len(event.PropValues) != 1 || event.PropValues[0] != want {
				t.Fatalf("stored props: %v", event.PropValues)
			}
		})
	}
}
