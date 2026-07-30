package main

import (
	"context"
	"time"

	"github.com/google/uuid"
)

func (s *Store) getVisitorCoverage(ctx context.Context, siteID string, from, to time.Time, filters StatsFilters) (*VisitorCoverage, error) {
	id, err := uuid.Parse(siteID)
	if err != nil {
		return nil, err
	}
	clause, filterArgs := filters.BuildClause()
	args := append([]any{id, from, to}, filterArgs...)
	var country, source, identified uint64
	err = s.conn.QueryRow(ctx, `SELECT COUNT(CASE WHEN country != '' THEN 1 END), COUNT(CASE WHEN referrer = '' THEN 1 END), COUNT(CASE WHEN page_id != '' THEN 1 END)
		FROM visits WHERE `+sampleRange+` AND `+pageviewPredicate+clause, args...).Scan(&country, &source, &identified)
	if err != nil {
		return nil, err
	}
	var pages, engaged uint64
	err = s.conn.QueryRow(ctx, `SELECT COUNT(CASE WHEN has_view THEN 1 END), COUNT(CASE WHEN has_view AND has_engagement THEN 1 END) FROM (
		SELECT page_id, max(`+pageviewPredicate+`) AS has_view, max(record_kind = 'engagement') AS has_engagement
		FROM visits WHERE `+sampleRange+` AND page_id != ''`+clause+` GROUP BY page_id)`, args...).Scan(&pages, &engaged)
	if err != nil {
		return nil, err
	}
	return &VisitorCoverage{KnownCountryViews: int(country), UnknownSourceViews: int(source), IdentifiedViews: int(identified), IdentifiedPages: int(pages), EngagedPages: int(engaged)}, nil
}

func (s *Store) pageviewTotal(ctx context.Context, siteID string, from, to time.Time, filters StatsFilters) (int, error) {
	id, err := uuid.Parse(siteID)
	if err != nil {
		return 0, err
	}
	clause, filterArgs := filters.BuildClause()
	args := append([]any{id, from, to}, filterArgs...)
	var total uint64
	err = s.conn.QueryRow(ctx, `SELECT count() FROM visits WHERE `+sampleRange+` AND `+pageviewPredicate+clause, args...).Scan(&total)
	return int(total), err
}
