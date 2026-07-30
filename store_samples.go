package main

// Limit scans to the requested tenant/time range before coalescing cumulative
// browser updates. Legacy rows remain independent samples. Sequence numbers,
// rather than arrival order or metric maxima, select a page's latest snapshot.
func visitSamples(prewhere, where string) string {
	return coalescedVisits(prewhere, where, "site_id, page_id, record_kind")
}

// A modern pageview is the fallback until an engagement snapshot arrives.
// Latest sequence also permits depth to decrease when content grows.
func scrollSamples(prewhere, where string) string {
	return coalescedVisits(prewhere, "("+where+") AND record_kind != 'vitals'", "site_id, page_id")
}

func coalescedVisits(prewhere, where, identity string) string {
	return `WITH scoped_samples AS (
 SELECT * FROM visits WHERE ` + prewhere + ` AND ` + where + `
 ), latest_samples AS (
 SELECT id, row_number() OVER (PARTITION BY ` + identity + ` ORDER BY sample_seq DESC, id DESC) AS sample_rank
 FROM scoped_samples WHERE page_id != ''
 ), visit_samples AS (
 SELECT * FROM scoped_samples WHERE page_id = '' OR id IN (SELECT id FROM latest_samples WHERE sample_rank=1)
 ) `
}

const sampleRange = "site_id = ? AND timestamp >= ? AND timestamp < ?"

func averageSampleQuery(metric, prewhere, where string) string {
	if metric == "scroll_depth" {
		return scrollSamples(prewhere, where) + "SELECT COALESCE(AVG(CASE WHEN page_id != '' OR scroll_depth > 0 THEN scroll_depth END), 0) FROM visit_samples"
	}
	return visitSamples(prewhere, where) + "SELECT COALESCE(AVG(CASE WHEN " + metric + " > 0 THEN " + metric + " END), 0) FROM visit_samples WHERE record_kind != 'vitals'"
}

func averageWithCountQuery(metric, prewhere, where string) string {
	if metric == "scroll_depth" {
		return scrollSamples(prewhere, where) + "SELECT COALESCE(AVG(CASE WHEN page_id != '' OR scroll_depth > 0 THEN scroll_depth END), 0), COUNT(CASE WHEN page_id != '' OR scroll_depth > 0 THEN 1 END) FROM visit_samples"
	}
	return visitSamples(prewhere, where) + "SELECT COALESCE(AVG(CASE WHEN duration_sec > 0 THEN duration_sec END), 0), COUNT(CASE WHEN duration_sec > 0 THEN 1 END) FROM visit_samples WHERE record_kind != 'vitals'"
}
