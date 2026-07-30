package main

import (
	"strings"
	"testing"
)

func TestTrackingUTF8Limits(t *testing.T) {
	for _, value := range []string{strings.Repeat("a", 256), strings.Repeat("é", 128), strings.Repeat("😀", 64)} {
		r := CollectRequest{SiteID: "11111111-1111-4111-8111-111111111111", UTMCampaign: value}
		if err := validateCollectRequest(&r); err != nil {
			t.Fatal(err)
		}
		if _, _, err := ValidateProps(map[string]string{"value": value}); err != nil {
			t.Fatal(err)
		}
		r.UTMCampaign += "a"
		if err := validateCollectRequest(&r); err == nil {
			t.Fatal("oversized campaign accepted")
		}
		if _, _, err := ValidateProps(map[string]string{"value": value + "a"}); err == nil {
			t.Fatal("oversized prop accepted")
		}
	}
	for _, event := range []string{"nanolytica_outbound", "nanolytica_file_download", "nanolytica_404"} {
		props := map[string]string{"url": "https://example.test/" + strings.Repeat("x", 256), "path": strings.Repeat("é", 129), "ext": "pdf"}
		sanitizeAutomaticProps(event, props)
		if _, _, err := ValidateProps(props); err != nil {
			t.Fatal(err)
		}
		if props["ext"] != "pdf" {
			t.Fatal("valid property lost")
		}
	}
}
