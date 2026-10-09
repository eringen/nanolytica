package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
)

func TestReportWorkerPolicy(t *testing.T) {
	e := echo.New()
	e.Use(middleware.SecureWithConfig(middleware.SecureConfig{
		ContentSecurityPolicy: "default-src 'self'; connect-src 'self'",
	}))
	e.GET("/static/js/report-worker.bundle.js", serveReportWorker)
	e.GET("/static/js/other.js", func(c echo.Context) error { return c.NoContent(http.StatusOK) })
	for _, path := range []string{"/static/js/report-worker.bundle.js", "/static/js/other.js"} {
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		policy := rec.Header().Get("Content-Security-Policy")
		worker := strings.Contains(path, "report-worker")
		if strings.Contains(policy, "https://huggingface.co") != worker || strings.Contains(policy, "wasm-unsafe-eval") != worker {
			t.Fatalf("unexpected policy for %s: %s", path, policy)
		}
		if worker && rec.Header().Get("Cross-Origin-Embedder-Policy") != "require-corp" {
			t.Fatal("worker must match the isolated dashboard")
		}
		if strings.Contains(policy, "https://*.cdn.hf.co") != worker {
			t.Fatalf("unexpected model CDN access for %s: %s", path, policy)
		}
	}
}
