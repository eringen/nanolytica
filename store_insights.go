package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/google/uuid"
	"strings"
	"sync"
	"time"
)

// GetWebVitalsStats returns aggregated Core Web Vitals metrics for a site.
func (s *Store) GetWebVitalsStats(ctx context.Context, siteID string, from, to time.Time, filters StatsFilters) (*WebVitalsStats, error) {
	siteUUID, err := uuid.Parse(siteID)
	if err != nil {
		return nil, fmt.Errorf("parse site_id: %w", err)
	}

	filterClause, filterArgs := filters.BuildClause()
	baseArgs := append([]any{siteUUID, from, to}, filterArgs...)

	result := &WebVitalsStats{}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var queryErr error

	setErr := func(e error) {
		mu.Lock()
		if queryErr == nil {
			queryErr = e
		}
		mu.Unlock()
	}

	// Overall averages and p75 for each metric
	wg.Add(1)
	go func() {
		defer wg.Done()
		q := visitSamples(sampleRange, "1=1"+filterClause) + `SELECT
			COALESCE(AVG(CASE WHEN lcp > 0 THEN lcp END), -1) as avg_lcp, COALESCE(percentile75(lcp) FILTER (WHERE lcp > 0), -1) as p75_lcp, COUNT(CASE WHEN lcp > 0 THEN 1 END) as cnt_lcp,
			COALESCE(AVG(CASE WHEN inp > 0 THEN inp END), -1) as avg_inp, COALESCE(percentile75(inp) FILTER (WHERE inp > 0), -1) as p75_inp, COUNT(CASE WHEN inp > 0 THEN 1 END) as cnt_inp,
			COALESCE(AVG(CASE WHEN cls_present = 1 OR cls > 0 THEN cls END), -1) as avg_cls, COALESCE(percentile75(cls) FILTER (WHERE cls_present = 1 OR cls > 0), -1) as p75_cls, COUNT(CASE WHEN cls_present = 1 OR cls > 0 THEN 1 END) as cnt_cls,
			COALESCE(AVG(CASE WHEN fcp > 0 THEN fcp END), -1) as avg_fcp, COALESCE(percentile75(fcp) FILTER (WHERE fcp > 0), -1) as p75_fcp, COUNT(CASE WHEN fcp > 0 THEN 1 END) as cnt_fcp,
			COALESCE(AVG(CASE WHEN ttfb > 0 THEN ttfb END), -1) as avg_ttfb, COALESCE(percentile75(ttfb) FILTER (WHERE ttfb > 0), -1) as p75_ttfb, COUNT(CASE WHEN ttfb > 0 THEN 1 END) as cnt_ttfb
		FROM visit_samples
		WHERE (lcp > 0 OR inp > 0 OR cls_present = 1 OR cls > 0 OR fcp > 0 OR ttfb > 0)`
		var avgLCP, p75LCP, avgINP, p75INP, avgCLS, p75CLS, avgFCP, p75FCP, avgTTFB, p75TTFB float64
		var cntLCP, cntINP, cntCLS, cntFCP, cntTTFB uint64
		if err := s.conn.QueryRow(ctx, q, baseArgs...).Scan(
			&avgLCP, &p75LCP, &cntLCP,
			&avgINP, &p75INP, &cntINP,
			&avgCLS, &p75CLS, &cntCLS,
			&avgFCP, &p75FCP, &cntFCP,
			&avgTTFB, &p75TTFB, &cntTTFB,
		); err != nil {
			setErr(fmt.Errorf("web vitals averages: %w", err))
			return
		}
		mu.Lock()
		result.LCP = WebVitalMetric{Avg: int(avgLCP), P75: int(p75LCP), Count: int(cntLCP)}
		result.INP = WebVitalMetric{Avg: int(avgINP), P75: int(p75INP), Count: int(cntINP)}
		result.CLS = WebVitalMetric{Avg: int(avgCLS), P75: int(p75CLS), Count: int(cntCLS)}
		result.FCP = WebVitalMetric{Avg: int(avgFCP), P75: int(p75FCP), Count: int(cntFCP)}
		result.TTFB = WebVitalMetric{Avg: int(avgTTFB), P75: int(p75TTFB), Count: int(cntTTFB)}
		mu.Unlock()
	}()

	// Per-page breakdown (top 20 pages by visitor count)
	wg.Add(1)
	go func() {
		defer wg.Done()
		q := visitSamples(sampleRange, "1=1"+filterClause) + `SELECT
			path,
			COALESCE(AVG(CASE WHEN lcp > 0 THEN lcp END), -1) as avg_lcp,
			COALESCE(AVG(CASE WHEN inp > 0 THEN inp END), -1) as avg_inp,
			COALESCE(AVG(CASE WHEN cls_present = 1 OR cls > 0 THEN cls END), -1) as avg_cls,
			COALESCE(AVG(CASE WHEN fcp > 0 THEN fcp END), -1) as avg_fcp,
			COALESCE(AVG(CASE WHEN ttfb > 0 THEN ttfb END), -1) as avg_ttfb,
			COUNT(DISTINCT visitor_id) as visitors
		FROM visit_samples
		WHERE (lcp > 0 OR inp > 0 OR cls_present = 1 OR cls > 0 OR fcp > 0 OR ttfb > 0)
		GROUP BY path
		ORDER BY visitors DESC
		LIMIT 20`
		rows, err := s.conn.Query(ctx, q, baseArgs...)
		if err != nil {
			setErr(fmt.Errorf("web vitals by page: %w", err))
			return
		}
		defer rows.Close()
		var pages []WebVitalsPageBreakdown
		for rows.Next() {
			var p WebVitalsPageBreakdown
			var lcp, inp, cls, fcp, ttfb float64
			var visitors uint64
			if err := rows.Scan(&p.Path, &lcp, &inp, &cls, &fcp, &ttfb, &visitors); err != nil {
				setErr(fmt.Errorf("scan web vitals page: %w", err))
				return
			}
			p.LCP = int(lcp)
			p.INP = int(inp)
			p.CLS = int(cls)
			p.FCP = int(fcp)
			p.TTFB = int(ttfb)
			p.Visitors = int(visitors)
			pages = append(pages, p)
		}
		if err := rows.Err(); err != nil {
			setErr(err)
			return
		}
		if pages == nil {
			pages = []WebVitalsPageBreakdown{}
		}
		mu.Lock()
		result.ByPage = pages
		mu.Unlock()
	}()

	wg.Wait()
	if queryErr != nil {
		return nil, queryErr
	}
	return result, nil
}

// GetJourneyData returns page transition flows, entry pages, and exit pages.
func (s *Store) GetJourneyData(ctx context.Context, siteID string, from, to time.Time, tz string) (*JourneyData, error) {
	data := &JourneyData{}
	type result struct {
		transitions []JourneyTransition
		entry       []PageStat
		exit        []PageStat
		err         error
	}
	ch := make(chan result, 3)

	// Transitions
	go func() {
		var r result
		r.transitions, r.err = s.queryJourneyTransitions(ctx, siteID, from, to, tz)
		ch <- r
	}()
	// Entry pages
	go func() {
		var r result
		r.entry, r.err = s.queryEntryExitPages(ctx, siteID, from, to, tz, true)
		ch <- r
	}()
	// Exit pages
	go func() {
		var r result
		r.exit, r.err = s.queryEntryExitPages(ctx, siteID, from, to, tz, false)
		ch <- r
	}()

	for i := 0; i < 3; i++ {
		r := <-ch
		if r.err != nil {
			return nil, r.err
		}
		if r.transitions != nil {
			data.Transitions = r.transitions
		}
		if r.entry != nil {
			data.EntryPages = r.entry
		}
		if r.exit != nil {
			data.ExitPages = r.exit
		}
	}
	return data, nil
}

func (s *Store) queryJourneyTransitions(ctx context.Context, siteID string, from, to time.Time, tz string) ([]JourneyTransition, error) {
	query := `WITH paths AS (
 SELECT path AS src, lead(path) OVER (PARTITION BY session_id ORDER BY timestamp,id) AS dst
 FROM visits WHERE site_id=? AND timestamp>=? AND timestamp<? AND ` + pageviewPredicate + `
 ) SELECT src,dst,count(*) AS cnt FROM paths WHERE dst IS NOT NULL
 GROUP BY src,dst ORDER BY cnt DESC,src,dst LIMIT 30`

	rows, err := s.conn.Query(ctx, query, siteID, from, to)
	if err != nil {
		return nil, fmt.Errorf("journey transitions: %w", err)
	}
	defer rows.Close()

	var result []JourneyTransition
	for rows.Next() {
		var t JourneyTransition
		var cnt uint64
		if err := rows.Scan(&t.Source, &t.Target, &cnt); err != nil {
			return nil, err
		}
		t.Count = int(cnt)
		result = append(result, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func (s *Store) queryEntryExitPages(ctx context.Context, siteID string, from, to time.Time, tz string, entry bool) ([]PageStat, error) {
	agg := "first_by"
	if !entry {
		agg = "last_by"
	}
	query := fmt.Sprintf(`
		SELECT path, count() AS cnt FROM (
			SELECT %s(path, timestamp) AS path
			FROM visits
			WHERE site_id = ? AND timestamp >= ? AND timestamp < ?
 AND `+pageviewPredicate+`
			GROUP BY session_id
		)
		GROUP BY path
		ORDER BY cnt DESC
		LIMIT 20`, agg)

	rows, err := s.conn.Query(ctx, query, siteID, from, to)
	if err != nil {
		return nil, fmt.Errorf("entry/exit pages: %w", err)
	}
	defer rows.Close()

	var result []PageStat
	for rows.Next() {
		var p PageStat
		var cnt uint64
		if err := rows.Scan(&p.Path, &cnt); err != nil {
			return nil, err
		}
		p.Views = int(cnt)
		result = append(result, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

// GetFunnelStats streams ordered matching pageviews, retaining only one visitor's frontier.
func (s *Store) GetFunnelStats(ctx context.Context, siteID string, steps []FunnelStep, from, to time.Time, tz string) (map[int]int, error) {
	if len(steps) < 2 || len(steps) > 10 {
		return nil, fmt.Errorf("funnel requires 2 to 10 steps")
	}
	placeholders := make([]string, len(steps))
	args := []any{siteID, from, to}
	for i, step := range steps {
		placeholders[i] = "?"
		args = append(args, step.Path)
	}
	rows, err := s.conn.Query(ctx, `SELECT visitor_id,path,timestamp FROM visits WHERE site_id=? AND timestamp>=? AND timestamp<? AND `+pageviewPredicate+` AND path IN (`+strings.Join(placeholders, ",")+`) ORDER BY visitor_id,timestamp,id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	levels := map[int]int{}
	var visitor string
	best := 0
	starts := make([]time.Time, len(steps))
	for rows.Next() {
		var id, path string
		var at time.Time
		if err = rows.Scan(&id, &path, &at); err != nil {
			return nil, err
		}
		if id != visitor {
			if visitor != "" {
				levels[best]++
			}
			visitor = id
			best = 0
			clear(starts)
		}
		for i := len(steps) - 1; i >= 0; i-- {
			if path != steps[i].Path {
				continue
			}
			if i == 0 {
				starts[0] = at
				if best < 1 {
					best = 1
				}
			} else if !starts[i-1].IsZero() && at.Sub(starts[i-1]) <= 24*time.Hour {
				starts[i] = starts[i-1]
				if best < i+1 {
					best = i + 1
				}
			}
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if visitor != "" {
		levels[best]++
	}
	return levels, nil
}

func escapeSingleQuote(s string) string {
	return strings.ReplaceAll(s, "'", "\\'")
}

// GetGoalStats runs goal conversion stats for a single goal.
// Denominator = unique visitors in the visits table over the same window + filters.
// Numerator for pageview goals runs against visits with the configured match op.
// Numerator for event goals runs against events, joined by visitor_id to the same filtered visits cohort.
func (s *Store) GetGoalStats(ctx context.Context, siteID string, goal *GoalDefinition, from, to time.Time, filters StatsFilters) (*GoalStats, error) {
	filterClause, filterArgs := filters.BuildClause()
	baseArgs := append([]any{siteID, from, to}, filterArgs...)

	var denominator uint64
	denomQuery := "SELECT COUNT(DISTINCT visitor_id) FROM visits WHERE site_id = ? AND timestamp >= ? AND timestamp < ? AND " + pageviewPredicate + "" + filterClause
	if err := s.conn.QueryRow(ctx, denomQuery, baseArgs...).Scan(&denominator); err != nil {
		return nil, fmt.Errorf("goal denominator: %w", err)
	}

	stats := &GoalStats{}

	switch goal.Kind {
	case GoalKindPageview:
		var cfg PageviewGoalConfig
		if err := json.Unmarshal([]byte(goal.Config), &cfg); err != nil {
			return nil, fmt.Errorf("unmarshal pageview config: %w", err)
		}
		pathCond, pathArg, hasArg := pageviewMatchCondition(cfg.MatchOp, cfg.Path)
		if pathCond == "" {
			return nil, fmt.Errorf("pageview goal: invalid match_op or empty path")
		}
		numArgs := append([]any{}, baseArgs...)
		if hasArg {
			numArgs = append(numArgs, pathArg)
		}
		query := "SELECT COUNT(DISTINCT visitor_id), count() FROM visits WHERE site_id = ? AND timestamp >= ? AND timestamp < ? AND " + pageviewPredicate + "" + filterClause + " AND " + pathCond
		var uniqV, total uint64
		if err := s.conn.QueryRow(ctx, query, numArgs...).Scan(&uniqV, &total); err != nil {
			return nil, fmt.Errorf("pageview goal query: %w", err)
		}
		stats.Completions = int(total)
		stats.UniqueVisitors = int(uniqV)

	case GoalKindEvent:
		var cfg EventGoalConfig
		if err := json.Unmarshal([]byte(goal.Config), &cfg); err != nil {
			return nil, fmt.Errorf("unmarshal event config: %w", err)
		}
		if cfg.EventName == "" {
			return nil, fmt.Errorf("event goal: empty event_name")
		}
		eventConds := []string{"event_name = ?"}
		eventArgs := []any{siteID, from, to, cfg.EventName}
		for _, pf := range cfg.PropFilters {
			if pf.Key == "" {
				continue
			}
			switch pf.Op {
			case "", "eq":
				eventConds = append(eventConds, "COALESCE((SELECT v.value FROM json_each(prop_keys) k JOIN json_each(prop_values) v ON v.key=k.key WHERE k.value=? LIMIT 1), '') = ?")
				eventArgs = append(eventArgs, pf.Key, pf.Value)
			case "neq":
				eventConds = append(eventConds, "COALESCE((SELECT v.value FROM json_each(prop_keys) k JOIN json_each(prop_values) v ON v.key=k.key WHERE k.value=? LIMIT 1), '') != ?")
				eventArgs = append(eventArgs, pf.Key, pf.Value)
			case "contains":
				eventConds = append(eventConds, "position(COALESCE((SELECT v.value FROM json_each(prop_keys) k JOIN json_each(prop_values) v ON v.key=k.key WHERE k.value=? LIMIT 1), ''), ?) > 0")
				eventArgs = append(eventArgs, pf.Key, pf.Value)
			default:
				return nil, fmt.Errorf("event goal: unsupported prop op %q", pf.Op)
			}
		}
		// Restrict numerator to the same site, period and filtered pageview cohort.
		eventConds = append(eventConds, "visitor_id IN (SELECT visitor_id FROM visits WHERE site_id = ? AND timestamp >= ? AND timestamp < ? AND "+pageviewPredicate+""+filterClause+")")
		eventArgs = append(eventArgs, baseArgs...)

		query := "SELECT COUNT(DISTINCT visitor_id), count(), SUM(value) FROM events WHERE site_id = ? AND timestamp >= ? AND timestamp < ? AND " + strings.Join(eventConds, " AND ")
		var uniqV, total uint64
		var revenue *float64
		if err := s.conn.QueryRow(ctx, query, eventArgs...).Scan(&uniqV, &total, &revenue); err != nil {
			return nil, fmt.Errorf("event goal query: %w", err)
		}
		stats.Completions = int(total)
		stats.UniqueVisitors = int(uniqV)
		if revenue != nil {
			v := *revenue
			stats.RevenueTotal = &v
		}

	default:
		return nil, fmt.Errorf("unknown goal kind: %s", goal.Kind)
	}

	stats.Denominator = int(denominator)
	if denominator > 0 {
		stats.ConversionRate = float64(stats.UniqueVisitors) / float64(denominator) * 100
	}
	return stats, nil
}

// pageviewMatchCondition returns (condClause, arg, hasArg).
// Uses parameterized placeholders for eq / starts_with / contains; regex and eq against a literal path are both parameterised.
func pageviewMatchCondition(op, path string) (string, any, bool) {
	if path == "" {
		return "", nil, false
	}
	switch op {
	case "", "eq":
		return "path = ?", path, true
	case "starts_with":
		return "startsWith(path, ?)", path, true
	case "contains":
		return "position(path, ?) > 0", path, true
	case "regex":
		return "match(path, ?)", path, true
	}
	return "", nil, false
}

// GetRetentionCohorts returns retention cohort data.
func (s *Store) GetRetentionCohorts(ctx context.Context, siteID string, from, to time.Time, granularity, tz string) (*RetentionData, error) {
	diffUnit := "week"
	if granularity == "month" {
		diffUnit = "month"
	}

	tz = tzName(loadTimezone(tz))
	bucket := "cohort_start(%s, ?, 'week')"
	if granularity == "month" {
		bucket = "cohort_start(%s, ?, 'month')"
	}
	query := fmt.Sprintf(`
        WITH cohorts AS (
            SELECT visitor_id, min(timestamp) AS first_seen,
                %s AS cohort_start
            FROM visits WHERE site_id = ? AND timestamp < ?
            AND `+pageviewPredicate+`
            GROUP BY visitor_id HAVING first_seen >= ?
        )
        SELECT c.cohort_start,
            dateDiff('%s', c.cohort_start, %s) AS period_offset,
            COUNT(DISTINCT v.visitor_id) AS returning_visitors
        FROM visits v INNER JOIN cohorts c ON v.visitor_id = c.visitor_id
        WHERE v.site_id = ? AND v.timestamp >= ? AND v.timestamp < ? AND v.`+pageviewPredicate+`
        GROUP BY c.cohort_start, period_offset ORDER BY c.cohort_start, period_offset`,
		fmt.Sprintf(bucket, "min(timestamp)"), diffUnit, fmt.Sprintf(bucket, "v.timestamp"))
	rows, err := s.conn.Query(ctx, query, tz, siteID, to, from, tz, siteID, from, to)
	if err != nil {
		return nil, fmt.Errorf("retention query: %w", err)
	}
	defer rows.Close()

	// Collect raw data
	type row struct {
		cohortStart time.Time
		offset      int
		visitors    int
	}
	var rawRows []row
	maxOffset := 0
	for rows.Next() {
		var r row
		var offset int64
		var visitors uint64
		if err := rows.Scan(&r.cohortStart, &offset, &visitors); err != nil {
			return nil, err
		}
		r.offset = int(offset)
		r.visitors = int(visitors)
		rawRows = append(rawRows, r)
		if r.offset > maxOffset {
			maxOffset = r.offset
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Cap at 12 periods
	if maxOffset > 12 {
		maxOffset = 12
	}

	// Build cohort map
	cohortMap := make(map[string]*RetentionCohort)
	var cohortOrder []string
	for _, r := range rawRows {
		key := r.cohortStart.Format("2006-01-02")
		if _, ok := cohortMap[key]; !ok {
			cohortMap[key] = &RetentionCohort{
				CohortDate: key,
				Periods:    make([]int, maxOffset+1),
			}
			cohortOrder = append(cohortOrder, key)
		}
		c := cohortMap[key]
		if r.offset == 0 {
			c.Size = r.visitors
		}
		if r.offset <= maxOffset {
			c.Periods[r.offset] = r.visitors
		}
	}

	// Build result in order
	data := &RetentionData{
		Granularity: granularity,
		MaxPeriods:  maxOffset + 1,
	}
	for _, key := range cohortOrder {
		data.Cohorts = append(data.Cohorts, *cohortMap[key])
	}
	return data, nil
}

// GetSessionList returns paginated session summaries.
func (s *Store) GetSessionList(ctx context.Context, siteID string, from, to time.Time, limit, offset int, tz string) ([]SessionSummary, int, error) {
	// Count total sessions
	var total uint64
	countQuery := `SELECT COUNT(DISTINCT CASE WHEN ` + pageviewPredicate + ` THEN session_id END) FROM visits WHERE site_id = ? AND timestamp >= ? AND timestamp < ?`
	if err := s.conn.QueryRow(ctx, countQuery, siteID, from, to).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("session count: %w", err)
	}

	if total == 0 {
		return nil, 0, nil
	}

	query := `
		SELECT
			session_id,
			MIN(browser) AS browser,
			MIN(os) AS os,
			MIN(device) AS device,
			MIN(country) AS country,
			min(timestamp) AS started_at,
			dateDiff('second', min(timestamp), max(received_at)) AS duration,
			COUNT(CASE WHEN ` + pageviewPredicate + ` THEN 1 END) AS page_count,
			json_group_array(path ORDER BY timestamp,id) FILTER (WHERE ` + pageviewPredicate + `) AS paths
		FROM visits
		WHERE site_id = ? AND timestamp >= ? AND timestamp < ?
		GROUP BY session_id
 HAVING page_count > 0
		ORDER BY started_at DESC
		LIMIT ? OFFSET ?`

	rows, err := s.conn.Query(ctx, query, siteID, from, to, uint32(limit), uint32(offset))
	if err != nil {
		return nil, 0, fmt.Errorf("session list: %w", err)
	}
	defer rows.Close()

	var sessions []SessionSummary
	for rows.Next() {
		var sess SessionSummary
		var startedAt time.Time
		var duration int64
		var pageCount uint64
		var paths []string
		if err := rows.Scan(&sess.SessionID, &sess.Browser, &sess.OS, &sess.Device, &sess.Country, &startedAt, &duration, &pageCount, &paths); err != nil {
			return nil, 0, err
		}
		sess.StartedAt = startedAt.Format("2006-01-02 15:04:05")
		sess.Duration = int(duration)
		sess.PageCount = int(pageCount)
		sess.Paths = paths
		sessions = append(sessions, sess)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return sessions, int(total), nil
}

// GetSessionDetail returns the page-by-page timeline for a single session.
func (s *Store) GetSessionDetail(ctx context.Context, siteID, sessionID string) ([]SessionDetail, error) {
	query := visitSamples("site_id = ? AND session_id = ?", "1=1") + `
		SELECT path, timestamp, duration_sec, scroll_depth, referrer
		FROM visit_samples
        WHERE record_kind != 'vitals'
		ORDER BY timestamp ASC, duration_sec ASC`

	rows, err := s.conn.Query(ctx, query, siteID, sessionID)
	if err != nil {
		return nil, fmt.Errorf("session detail: %w", err)
	}
	defer rows.Close()

	var events []SessionDetail
	for rows.Next() {
		var e SessionDetail
		var ts time.Time
		var dur uint32
		var scroll uint8
		if err := rows.Scan(&e.Path, &ts, &dur, &scroll, &e.Referrer); err != nil {
			return nil, err
		}
		e.Timestamp = ts.Format("15:04:05")
		e.DurationSec = int(dur)
		e.ScrollDepth = int(scroll)
		events = append(events, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return events, nil
}
