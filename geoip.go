package main

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"

	"github.com/oschwald/geoip2-golang"
)

// GeoIPLookup wraps a MaxMind GeoLite2 database for country/city lookups.
type GeoIPLookup struct {
	db *geoip2.Reader
}

// OpenGeoIP opens a GeoLite2 database file (City or Country).
// An empty path disables GeoIP. "auto" loads a standard database from ./geoip
// when present, allowing Compose upgrades to retain mounted location data.
func OpenGeoIP(path string) (*GeoIPLookup, error) {
	if path == "auto" {
		for _, name := range []string{"GeoLite2-City.mmdb", "GeoLite2-Country.mmdb"} {
			candidate := filepath.Join("geoip", name)
			lookup, err := OpenGeoIP(candidate)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return lookup, err
		}
		slog.Warn("GeoIP database not found; country tracking disabled", "directory", "geoip", "config", "GEOIP_DB")
		return &GeoIPLookup{}, nil
	}
	if path == "" {
		return &GeoIPLookup{}, nil
	}
	db, err := geoip2.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open GeoIP database %q: %w", path, err)
	}
	slog.Info("GeoIP database loaded", "path", path)
	return &GeoIPLookup{db: db}, nil
}

// Close releases the GeoIP database resources.
func (g *GeoIPLookup) Close() error {
	if g == nil || g.db == nil {
		return nil
	}
	return g.db.Close()
}

// Enabled returns true if a GeoIP database is loaded.
func (g *GeoIPLookup) Enabled() bool {
	return g != nil && g.db != nil
}

// Lookup returns the country name and city name for the given IP address.
// Works with both GeoLite2-City (returns country+city) and GeoLite2-Country (returns country only).
// Returns empty strings gracefully if the database is not loaded or the lookup fails.
func (g *GeoIPLookup) Lookup(ip string) (country, city string) {
	if g == nil || g.db == nil {
		return "", ""
	}
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return "", ""
	}
	// Try City lookup first (works for both City and Country databases)
	record, err := g.db.City(parsed)
	if err != nil {
		// Fall back to Country-only lookup
		rec, err2 := g.db.Country(parsed)
		if err2 != nil {
			return "", ""
		}
		return rec.Country.Names["en"], ""
	}
	country = record.Country.Names["en"]
	city = record.City.Names["en"]
	return country, city
}
