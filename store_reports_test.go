package main

import "testing"

func TestRankReportTimes(t *testing.T) {
	got := rankReportTimes(map[string]int{"2026-09-04": 3, "2026-09-03": 10, "2026-09-02": 10, "2026-09-01": 1})
	if len(got) != 3 || got[0].Date != "2026-09-02" || got[1].Date != "2026-09-03" || got[2].Views != 3 {
		t.Fatalf("ranking with ties: %+v", got)
	}
	if got := rankReportTimes(nil); len(got) != 0 {
		t.Fatalf("empty ranking: %+v", got)
	}
}
