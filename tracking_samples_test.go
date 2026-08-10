package main

import (
	"github.com/google/uuid"
	"testing"
	"time"
)

func TestTrackingSampleValidation(t *testing.T) {
	base := CollectRequest{SiteID: uuid.NewString(), Path: "/", PageID: uuid.NewString(), RecordKind: "engagement", SampleSeq: 1, SampleTime: time.Now().Unix(), DurationSec: 10}
	if err := validateCollectRequest(&base); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		edit func(*CollectRequest)
	}{
		{"missing id", func(r *CollectRequest) { r.PageID = "" }},
		{"bad id", func(r *CollectRequest) { r.PageID = "not-uuid" }},
		{"zero sequence", func(r *CollectRequest) { r.SampleSeq = 0 }},
		{"unknown kind", func(r *CollectRequest) { r.RecordKind = "unknown" }},
		{"custom event", func(r *CollectRequest) { r.EventName = "purchase" }},
		{"missing start", func(r *CollectRequest) { r.SampleTime = 0 }},
		{"future start", func(r *CollectRequest) { r.SampleTime = time.Now().Add(time.Hour).Unix() }},
		{"zero duration", func(r *CollectRequest) { r.DurationSec = 0 }},
		{"vitals duration", func(r *CollectRequest) { r.RecordKind = "vitals" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := base
			tc.edit(&r)
			if err := validateCollectRequest(&r); err == nil {
				t.Fatal("invalid sample accepted")
			}
		})
	}
	base.RecordKind = "pageview"
	base.DurationSec = 0
	if err := validateCollectRequest(&base); err != nil {
		t.Fatal(err)
	}
	base.RecordKind = "vitals"
	base.DurationSec = 0
	if err := validateCollectRequest(&base); err != nil {
		t.Fatal(err)
	}
}
