package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
)

func TestGeoIPAutoDiscovery(t *testing.T) {
	fixture, err := os.ReadFile("testdata/geoip/GeoIP2-Country-Test.mmdb")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"GeoLite2-Country.mmdb", "GeoLite2-City.mmdb"} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := os.Mkdir("geoip", 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join("geoip", name), fixture, 0644); err != nil {
				t.Fatal(err)
			}
			lookup, err := OpenGeoIP("auto")
			if err != nil {
				t.Fatal(err)
			}
			defer lookup.Close()
			country, _ := lookup.Lookup("81.2.69.160")
			if !lookup.Enabled() || country != "United Kingdom" {
				t.Fatalf("mounted database not loaded: country=%q", country)
			}
			disabled, err := OpenGeoIP("")
			if err != nil || disabled.Enabled() {
				t.Fatalf("explicit disable ignored: %v", err)
			}
		})
	}
	t.Run("missing optional database", func(t *testing.T) {
		t.Chdir(t.TempDir())
		lookup, err := OpenGeoIP("auto")
		if err != nil || lookup.Enabled() {
			t.Fatalf("missing optional database: lookup=%v err=%v", lookup, err)
		}
		if _, err := OpenGeoIP("missing.mmdb"); err == nil {
			t.Fatal("explicit missing database must fail")
		}
	})
	t.Run("invalid mounted database", func(t *testing.T) {
		t.Chdir(t.TempDir())
		if err := os.Mkdir("geoip", 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile("geoip/GeoLite2-Country.mmdb", []byte("invalid database"), 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenGeoIP("auto"); err == nil {
			t.Fatal("invalid mounted database silently disabled GeoIP")
		}
	})
}

func TestCountryTrackingBehindProxy(t *testing.T) {
	geoIP, err := OpenGeoIP("testdata/geoip/GeoIP2-Country-Test.mmdb")
	if err != nil {
		t.Fatal(err)
	}
	defer geoIP.Close()
	for _, tc := range []struct {
		name, trusted, peer, forwarded, country string
	}{
		{"nginx via docker gateway", "172.18.0.1/32", "172.18.0.1:1234", "81.2.69.160", "United Kingdom"},
		{"spoofed leftmost address", "172.18.0.1/32", "172.18.0.1:1234", "1.1.1.1, 81.2.69.160", "United Kingdom"},
		{"proxy not configured", "", "172.18.0.1:1234", "81.2.69.160", ""},
		{"untrusted peer", "172.18.0.1/32", "192.0.2.1:1234", "81.2.69.160", ""},
		{"direct visitor", "", "81.2.69.160:1234", "", "United Kingdom"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, kind := range []string{"pageview", "event", "pixel"} {
				t.Run(kind, func(t *testing.T) {
					h, cleanup := testHandler(t)
					defer cleanup()
					h.geoIP = geoIP
					siteID := "550e8400-e29b-41d4-a716-446655440000"
					h.store.CacheSite(siteID, "salt", "web")
					e := echo.New()
					e.IPExtractor, err = configuredIPExtractor(tc.trusted)
					if err != nil {
						t.Fatal(err)
					}
					body := `{"site_id":"` + siteID + `","path":"/"}`
					if kind == "event" {
						body = `{"site_id":"` + siteID + `","path":"/","event_name":"signup"}`
					}
					req := httptest.NewRequest(http.MethodPost, "/api/collect", strings.NewReader(body))
					req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
					if kind == "pixel" {
						req = httptest.NewRequest(http.MethodGet, "/p.gif?id="+siteID, nil)
					}
					req.Header.Set("User-Agent", "Mozilla/5.0")
					req.RemoteAddr = tc.peer
					req.Header.Set("X-Forwarded-For", tc.forwarded)
					rec := httptest.NewRecorder()
					ctx := e.NewContext(req, rec)
					if kind == "pixel" {
						err = h.CollectPixel(ctx)
					} else {
						err = h.Collect(ctx)
					}
					if err != nil || rec.Code >= 400 {
						t.Fatalf("collect: status=%d err=%v", rec.Code, err)
					}
					var country string
					if kind == "event" {
						select {
						case event := <-h.store.eventCh:
							country = event.Country
						default:
							t.Fatal("event not queued")
						}
					} else {
						select {
						case visit := <-h.store.visitCh:
							country = visit.Country
						default:
							t.Fatal("visit not queued")
						}
					}
					if country != tc.country {
						t.Fatalf("country = %q, want %q", country, tc.country)
					}
				})
			}
		})
	}
}
