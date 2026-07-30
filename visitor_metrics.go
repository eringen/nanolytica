package main

import "github.com/eringen/nanolytica/templates"

func visitorShareRows(rows []templates.DimensionStatViewModel, total, unknown int) []templates.DimensionStatViewModel {
	shown := 0
	for i := range rows {
		rows[i].Share = templates.TrafficShare(rows[i].Count, total)
		shown += rows[i].Count
	}
	if other := total - unknown - shown; other > 0 {
		rows = append(rows, templates.DimensionStatViewModel{Name: "Other (outside top results)", Count: other, Share: templates.TrafficShare(other, total), Aggregate: true})
	}
	if unknown > 0 {
		rows = append(rows, templates.DimensionStatViewModel{Name: "Unknown (not recorded)", Count: unknown, Share: templates.TrafficShare(unknown, total), Aggregate: true})
	}
	return rows
}
