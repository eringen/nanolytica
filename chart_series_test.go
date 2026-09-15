package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
)

func TestAdaptiveChartBuckets(t *testing.T) {
	for _, zone := range []string{"UTC", "America/New_York", "Asia/Kathmandu"} {
		loc := loadTimezone(zone)
		from := time.Date(2026, 3, 8, 0, 0, 0, 0, loc)
		for _, to := range []time.Time{from.Add(300 * time.Second), from.AddDate(0, 0, 1), from.AddDate(0, 0, 7), from.AddDate(0, 1, 0), from.AddDate(1, 0, 0)} {
			points := fillChartSeries(from, to, []DailyView{{Date: "0", Views: 7}, {Date: "99", Views: 3}}, false)
			if len(points) != 100 || points[0].Views != 7 || points[99].Views != 3 {
				t.Fatalf("%s %v: %d buckets", zone, to.Sub(from), len(points))
			}
			last := from.Add(time.Duration(99*chartStep(from, to)) * time.Second)
			if !last.Before(to) || last.Add(time.Duration(chartStep(from, to))*time.Second).Before(to) {
				t.Fatal("interval not fully covered")
			}
			for i := range points {
				at, err := time.Parse(time.RFC3339, points[i].Date)
				if err != nil || (i > 0 && !at.After(from)) {
					t.Fatalf("ambiguous instant: %v", points[i])
				}
			}
		}
	}
	from := time.Now().UTC().Truncate(time.Second)
	points := fillChartSeries(from, from.Add(10*time.Second), []DailyView{{Date: "0", Views: 0}}, true)
	if len(points) != 10 || points[0].Missing || !points[1].Missing {
		t.Fatal("measured zero must differ from missing")
	}
	maskFutureChartBuckets(points, from.Add(2*time.Second))
	if !points[2].Missing || points[0].Missing {
		t.Fatal("future buckets must remain unavailable")
	}
	if !isValidDateExpr(chartBucketExpr(from, from.Add(time.Hour))) || isValidDateExpr("intDiv(toInt64(toUnixTimestamp(timestamp)) - (0), 1); DROP TABLE visits") {
		t.Fatal("chart SQL validation")
	}

}

func TestChartRangeKeepsComparisonAnchor(t *testing.T) {
	e := echo.New()
	from := time.Date(2026, 3, 8, 0, 0, 0, 0, loadTimezone("America/New_York"))
	values := url.Values{"period": {"custom"}, "from": {"2026-03-08"}, "to": {"2026-03-08"}, "tz": {"America/New_York"}, "start": {strconv.FormatInt(from.Add(time.Hour).UnixMilli(), 10)}, "end": {strconv.FormatInt(from.Add(2*time.Hour).UnixMilli(), 10)}}
	c := e.NewContext(httptest.NewRequest(http.MethodGet, "/?"+values.Encode(), nil), httptest.NewRecorder())
	a, b, shift, tz, err := resolveChartRange(c)
	if err != nil || !a.Equal(from.Add(time.Hour)) || b.Sub(a) != time.Hour || shift != 23*time.Hour || tz != "America/New_York" {
		t.Fatalf("zoom changed comparison: %v %v %v %v", a, b, shift, err)
	}
	for _, pair := range [][2]string{{"bad", "1"}, {"1", ""}, {"2", "1"}, {"0", "0"}} {
		values.Set("start", pair[0])
		values.Set("end", pair[1])
		c = e.NewContext(httptest.NewRequest(http.MethodGet, "/?"+values.Encode(), nil), httptest.NewRecorder())
		if _, _, _, _, err := resolveChartRange(c); err == nil {
			t.Fatalf("accepted invalid range: %v", pair)
		}
	}
}

func TestChartAuthorization(t *testing.T) {
	h, cleanup := testHandler(t)
	defer cleanup()
	owner := teamTestUser(t, h.userDB, "chart-owner@test.com")
	stranger := teamTestUser(t, h.userDB, "chart-other@test.com")
	site, err := h.userDB.CreateSite(owner.ID, "chart.test", "web", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		query  string
		public bool
	}{{"site=" + site.ID, false}, {"kind=combined&sites=" + site.ID, false}, {"", true}} {
		e := echo.New()
		rec := httptest.NewRecorder()
		c := e.NewContext(httptest.NewRequest(http.MethodGet, "/?"+tc.query, nil), rec)
		c.Set("user_id", stranger.ID)
		c.Set("team_id", stranger.ID)
		c.SetParamNames("id")
		c.SetParamValues(site.ID)
		if tc.public {
			err = h.PublicGetChart(c)
		} else {
			err = h.GetChart(c)
		}
		if err != nil || rec.Code != 404 {
			t.Fatalf("scope leaked: %d %v %s", rec.Code, err, rec.Body.String())
		}
	}
	// Metadata is a bounded interval and carries no private identifiers.
	var meta chartRange
	if err = json.Unmarshal([]byte(chartRangeJSON(time.Unix(0, 0), time.Unix(300, 0), "UTC")), &meta); err != nil || meta.To != 300000 {
		t.Fatal(meta, err)
	}
	if strings.Contains(chartRangeJSON(time.Unix(0, 0), time.Unix(300, 0), "UTC"), site.ID) {
		t.Fatal("site in range metadata")
	}
}

func TestChartEndpointKeepsPublicSiteScope(t *testing.T) {
	h, cleanup := testHandler(t)
	defer cleanup()
	owner := teamTestUser(t, h.userDB, "public-chart-owner@test.com")
	site, err := h.userDB.CreateSite(owner.ID, "public-chart.test", "web", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = h.userDB.SetSitePublic(owner.ID, site.ID, true); err != nil {
		t.Fatal(err)
	}
	from := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	to := from.AddDate(0, 0, 1)
	key := statsCacheKey("trend:visitors", site.ID, from, to, false, false) + "|shift=0" + (StatsFilters{}).CacheKey()
	h.store.statsCache.Store(key, statsCacheEntry{data: []trendSeries{{Key: "views", Data: trendPoints(fillChartSeries(from, to, nil, false))}}, expiresAt: time.Now().Add(time.Minute)})
	for _, public := range []bool{false, true} {
		query := "/?period=custom&from=2026-09-01&to=2026-09-01&site=" + site.ID
		if public {
			query = "/?period=custom&from=2026-09-01&to=2026-09-01&site=" + uuid.NewString()
		}
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodGet, query, nil), rec)
		c.Set("user_id", owner.ID)
		c.Set("team_id", owner.ID)
		c.SetParamNames("id")
		c.SetParamValues(site.ID)
		if public {
			err = h.PublicGetChart(c)
		} else {
			err = h.GetChart(c)
		}
		var response trendResponse
		if err != nil || rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &response) != nil || len(response.Series) != 1 || len(response.Series[0].Data) != 100 {
			t.Fatalf("chart response %d %s %v", rec.Code, rec.Body.String(), err)
		}
		if rec.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatal("missing private response policy")
		}
	}
}
