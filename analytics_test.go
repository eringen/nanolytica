package main

import (
	"fmt"
	"testing"
)

func TestParseUserAgent(t *testing.T) {
	tests := []struct {
		ua      string
		browser string
		os      string
		device  string
	}{
		{"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/120.0.0.0 Safari/537.36", "Chrome", "Windows", "Desktop"},
		{"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 Safari/605.1.15", "Safari", "macOS", "Desktop"},
		{"Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) Mobile/15E148 Safari/604.1", "Safari", "iOS", "Mobile"},
		{"Mozilla/5.0 (Linux; Android 14) AppleWebKit/537.36 Chrome/120.0 Mobile Safari/537.36", "Chrome", "Android", "Mobile"},
		{"Mozilla/5.0 (iPad; CPU OS 17_0 like Mac OS X) AppleWebKit/605.1.15 Safari/604.1", "Safari", "iOS", "Tablet"},
		{"Mozilla/5.0 (X11; Linux x86_64; rv:120.0) Gecko/20100101 Firefox/120.0", "Firefox", "Linux", "Desktop"},
		{"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Edg/120.0.0.0", "Edge", "Windows", "Desktop"},
	}

	for _, tt := range tests {
		b, o, d := ParseUserAgent(tt.ua)
		if b != tt.browser {
			t.Errorf("ParseUserAgent(%q) browser = %q, want %q", tt.ua, b, tt.browser)
		}
		if o != tt.os {
			t.Errorf("ParseUserAgent(%q) os = %q, want %q", tt.ua, o, tt.os)
		}
		if d != tt.device {
			t.Errorf("ParseUserAgent(%q) device = %q, want %q", tt.ua, d, tt.device)
		}
	}
}

func TestIsBot(t *testing.T) {
	bots := []string{
		"Googlebot/2.1 (+http://www.google.com/bot.html)",
		"Mozilla/5.0 (compatible; Bingbot/2.0)",
		"curl/7.68.0",
		"python-requests/2.28.0",
		"GPTBot/1.0",
	}
	for _, ua := range bots {
		if !IsBot(ua) {
			t.Errorf("IsBot(%q) = false, want true", ua)
		}
	}

	humans := []string{
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/120.0.0.0 Safari/537.36",
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Safari/605.1.15",
	}
	for _, ua := range humans {
		if IsBot(ua) {
			t.Errorf("IsBot(%q) = true, want false", ua)
		}
	}
}

func TestExtractBotName(t *testing.T) {
	tests := []struct {
		ua   string
		name string
	}{
		{"Googlebot/2.1", "Googlebot"},
		{"Mozilla/5.0 (compatible; Bingbot/2.0)", "Bingbot"},
		{"curl/7.68.0", "curl"},
		{"GPTBot/1.0", "GPTBot"},
		{"SomeUnknownUA/1.0", "Unknown"},
	}
	for _, tt := range tests {
		got := ExtractBotName(tt.ua)
		if got != tt.name {
			t.Errorf("ExtractBotName(%q) = %q, want %q", tt.ua, got, tt.name)
		}
	}
}

func TestHashIP(t *testing.T) {
	hash1 := HashIP("salt1", "192.168.1.1")
	hash2 := HashIP("salt1", "192.168.1.1")
	if hash1 != hash2 {
		t.Error("HashIP should be deterministic")
	}

	hash3 := HashIP("salt1", "192.168.1.2")
	if hash1 == hash3 {
		t.Error("Different IPs should produce different hashes")
	}

	hash4 := HashIP("salt2", "192.168.1.1")
	if hash1 == hash4 {
		t.Error("Different salts should produce different hashes")
	}

	if len(hash1) != 16 {
		t.Errorf("Hash length = %d, want 16", len(hash1))
	}
}

func TestGenerateVisitorID(t *testing.T) {
	id1 := GenerateVisitorID("salt", "1.2.3.4", "Chrome")
	id2 := GenerateVisitorID("salt", "1.2.3.4", "Chrome")
	if id1 != id2 {
		t.Error("GenerateVisitorID should be deterministic")
	}

	id3 := GenerateVisitorID("salt", "1.2.3.4", "Firefox")
	if id1 == id3 {
		t.Error("Different UAs should produce different IDs")
	}
}

func TestCleanReferrer(t *testing.T) {
	tests := []struct {
		ref  string
		want string
	}{
		{"", "Direct"},
		{"https://www.google.com/search?q=test", "Google"},
		{"https://www.google.co.uk/search?q=test", "Google"},
		{"https://www.bing.com/search?q=test", "Bing"},
		{"https://duckduckgo.com/?q=test", "DuckDuckGo"},
		{"https://search.yahoo.com/search?p=test", "Yahoo"},
		{"https://www.facebook.com/l.php?u=example", "Facebook"},
		{"https://l.facebook.com/l.php?u=example", "Facebook"},
		{"https://t.co/abc123", "Twitter"},
		{"https://t.co/", "Twitter"},
		{"https://x.com/user/status/123", "Twitter"},
		{"https://www.reddit.com/r/golang/comments/123", "Reddit"},
		{"https://old.reddit.com/r/golang", "Reddit"},
		{"https://www.linkedin.com/feed", "LinkedIn"},
		{"https://lnkd.in/abc", "LinkedIn"},
		{"https://www.youtube.com/watch?v=abc", "YouTube"},
		{"https://youtu.be/abc", "YouTube"},
		{"https://github.com/user/repo", "GitHub"},
		{"https://news.ycombinator.com/item?id=123", "Hacker News"},
		{"https://t.me/channel/123", "Telegram"},
		{"https://t.me/somechannel", "Telegram"},
		{"https://wa.me/123", "WhatsApp"},
		{"https://mail.google.com/mail/u/0/", "Gmail"},
		{"https://example.com/page", "example.com"},
		{"https://blog.example.com/post", "blog.example.com"},
		{"not-a-url", "Other"},
	}
	for _, tt := range tests {
		got := CleanReferrer(tt.ref)
		if got != tt.want {
			t.Errorf("CleanReferrer(%q) = %q, want %q", tt.ref, got, tt.want)
		}
	}
}

func TestValidateCollectRequest(t *testing.T) {
	// Valid request
	req := &CollectRequest{
		Path:        "/test",
		SiteID:      "550e8400-e29b-41d4-a716-446655440000",
		DurationSec: 10,
		ScrollDepth: 50,
	}
	if err := validateCollectRequest(req); err != nil {
		t.Errorf("Valid request failed validation: %v", err)
	}

	// Missing site_id
	req2 := &CollectRequest{Path: "/test"}
	if err := validateCollectRequest(req2); err == nil {
		t.Error("Request without site_id should fail validation")
	}

	// Invalid scroll depth
	req3 := &CollectRequest{
		Path:        "/test",
		SiteID:      "550e8400-e29b-41d4-a716-446655440000",
		ScrollDepth: 200,
	}
	if err := validateCollectRequest(req3); err == nil {
		t.Error("Request with scroll_depth > 100 should fail validation")
	}
}

func TestValidateEventName(t *testing.T) {
	cases := []struct {
		name  string
		valid bool
	}{
		{"signup", true},
		{"cta_click", true},
		{"file-download", true},
		{"nanolytica_outbound", true}, // server-side accepts reserved prefix
		{"", false},
		{"bad name", false},
		{"bad!", false},
		{"a.b", false},
	}
	for _, c := range cases {
		err := ValidateEventName(c.name)
		if (err == nil) != c.valid {
			t.Errorf("ValidateEventName(%q) valid=%v, err=%v", c.name, c.valid, err)
		}
	}
	// Over-long name
	long := ""
	for i := 0; i < MaxEventNameLen+1; i++ {
		long += "a"
	}
	if err := ValidateEventName(long); err == nil {
		t.Errorf("over-long event name should fail")
	}
}

func TestValidateProps(t *testing.T) {
	// Nil / empty -> nil, nil, nil
	k, v, err := ValidateProps(nil)
	if err != nil || k != nil || v != nil {
		t.Errorf("empty props should return nil/nil/nil, got %v %v %v", k, v, err)
	}

	// Sorted keys
	k, v, err = ValidateProps(map[string]string{"b": "2", "a": "1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(k) != 2 || k[0] != "a" || k[1] != "b" || v[0] != "1" || v[1] != "2" {
		t.Errorf("props not sorted: keys=%v values=%v", k, v)
	}

	// Too many keys
	too := make(map[string]string)
	for i := 0; i < MaxPropCount+1; i++ {
		too[fmt.Sprintf("k%d", i)] = "v"
	}
	if _, _, err := ValidateProps(too); err == nil {
		t.Errorf("over-count props should fail")
	}

	// Invalid key
	if _, _, err := ValidateProps(map[string]string{"bad key": "v"}); err == nil {
		t.Errorf("invalid key should fail")
	}

	// Over-long value
	long := ""
	for i := 0; i < MaxPropValueLen+1; i++ {
		long += "x"
	}
	if _, _, err := ValidateProps(map[string]string{"k": long}); err == nil {
		t.Errorf("over-long value should fail")
	}
}
