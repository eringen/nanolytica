package main

import (
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// CacheSite adds a site to the in-memory cache.
func (s *Store) CacheSite(siteID, salt, siteType string) {
	s.siteCacheMu.Lock()
	defer s.siteCacheMu.Unlock()
	if entry, ok := s.siteCache.Load(siteID); ok && entry.(SiteCacheEntry).Deleted && time.Now().Before(entry.(SiteCacheEntry).ExpiresAt) {
		return
	}
	s.siteCache.Store(siteID, SiteCacheEntry{
		Salt:      salt,
		Type:      siteType,
		ExpiresAt: time.Now().Add(s.cacheTTL),
	})
}

// InvalidateSite removes a site from the cache.
func (s *Store) InvalidateSite(siteID string) {
	s.siteCacheMu.Lock()
	defer s.siteCacheMu.Unlock()
	s.siteCache.Store(siteID, SiteCacheEntry{Deleted: true, ExpiresAt: time.Now().Add(s.cacheTTL)})
}

// GetCachedSalt returns the cached salt and site type for a site, or empty if not cached/expired.
func (s *Store) GetCachedSalt(siteID string) (salt, siteType string, ok bool) {
	v, loaded := s.siteCache.Load(siteID)
	if !loaded {
		return "", "", false
	}
	entry := v.(SiteCacheEntry)
	if entry.Deleted {
		return "", "", false
	}
	if time.Now().After(entry.ExpiresAt) {
		s.siteCache.CompareAndDelete(siteID, entry)
		return "", "", false
	}
	return entry.Salt, entry.Type, true
}

// startCacheCleanup periodically evicts expired entries from the site cache.
func (s *Store) startCacheCleanup() {
	s.cacheCleanupDone.Add(1)
	go func() {
		defer s.cacheCleanupDone.Done()
		ticker := time.NewTicker(s.cacheTTL)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				now := time.Now()
				s.siteCache.Range(func(key, value any) bool {
					if entry, ok := value.(SiteCacheEntry); ok && now.After(entry.ExpiresAt) {
						s.siteCache.CompareAndDelete(key, value)
					}
					return true
				})
				s.statsCache.Range(func(key, value any) bool {
					if entry, ok := value.(statsCacheEntry); ok && now.After(entry.expiresAt) {
						s.statsCache.Delete(key)
					}
					return true
				})
			case <-s.stopCacheCleanup:
				return
			}
		}
	}()
}

// AllowSiteWrite checks whether a site is within its per-minute write rate limit.
// Returns true if the event is allowed, false if throttled. Always true if rate limiting is disabled.
func (s *Store) AllowSiteWrite(siteID string) bool {
	if s.siteRateLimit <= 0 {
		return true
	}
	v, _ := s.siteRateCounts.LoadOrStore(siteID, new(atomic.Int64))
	return v.(*atomic.Int64).Add(1) <= s.siteRateLimit
}

// startSiteRateLimiter resets per-site event counts every minute.
func (s *Store) startSiteRateLimiter() {
	s.rateLimiterDone.Add(1)
	go func() {
		defer s.rateLimiterDone.Done()
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				s.siteRateCounts.Range(func(key, _ any) bool {
					s.siteRateCounts.Delete(key)
					return true
				})
			case <-s.stopRateLimiter:
				return
			}
		}
	}()
}

// statsCacheKey builds a cache key for stats queries.
func statsCacheKey(prefix, siteID string, from, to time.Time, hourly, monthly bool) string {
	var b strings.Builder
	b.Grow(64)
	b.WriteString(prefix)
	b.WriteByte('|')
	b.WriteString(siteID)
	b.WriteByte('|')
	b.WriteString(strconv.FormatInt(from.Unix(), 10))
	b.WriteByte('|')
	b.WriteString(strconv.FormatInt(to.Unix(), 10))
	b.WriteByte('|')
	b.WriteString(strconv.FormatBool(hourly))
	b.WriteByte('|')
	b.WriteString(strconv.FormatBool(monthly))
	return b.String()
}

func (s *Store) siteDeleted(id string) bool {
	entry, ok := s.siteCache.Load(id)
	return ok && entry.(SiteCacheEntry).Deleted
}
