package main

import (
	"net/http/httptest"
	"testing"
)

func TestProxyTrust(t *testing.T) {
	req := httptest.NewRequest("GET", "http://example.com/", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("X-Forwarded-For", "198.51.100.7")
	direct, err := configuredIPExtractor("")
	if err != nil {
		t.Fatal(err)
	}
	if direct(req) != "127.0.0.1" {
		t.Fatal("trusted unsolicited header")
	}
	proxy, err := configuredIPExtractor("127.0.0.1/32")
	if err != nil {
		t.Fatal(err)
	}
	if proxy(req) != "198.51.100.7" {
		t.Fatal("trusted proxy ignored")
	}
	req.RemoteAddr = "192.0.2.1:1234"
	if proxy(req) != "192.0.2.1" {
		t.Fatal("untrusted peer spoofed client")
	}
	if _, err := configuredIPExtractor("invalid"); err == nil {
		t.Fatal("accepted bad CIDR")
	}
}
