// Package main provides privacy-first website analytics utilities.
// Copied from nanolytica with package name changed.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"
)

var (
	errInvalidEventName = errors.New("invalid event name")
	errTooManyProps     = errors.New("too many props")
	errInvalidPropKey   = errors.New("invalid prop key")
	errPropValueTooLong = errors.New("prop value too long")
)

func sortStrings(s []string) { sort.Strings(s) }

// Visit represents a single page view.
type Visit struct {
	ReceivedAt  time.Time `json:"-"`
	PageID      string    `json:"page_id,omitempty"`
	SampleSeq   uint32    `json:"sample_seq,omitempty"`
	RecordKind  string    `json:"record_kind,omitempty"`
	SiteID      string    `json:"site_id"`
	VisitorID   string    `json:"visitor_id"`
	SessionID   string    `json:"session_id"`
	IPHash      string    `json:"-"`
	Browser     string    `json:"browser"`
	OS          string    `json:"os"`
	Device      string    `json:"device"`
	Path        string    `json:"path"`
	Referrer    string    `json:"referrer"`
	ScreenSize  string    `json:"screen_size"`
	Country     string    `json:"country"`
	City        string    `json:"city"`
	Timestamp   time.Time `json:"timestamp"`
	DurationSec int       `json:"duration_sec"`
	ScrollDepth int       `json:"scroll_depth"`
	UTMSource   string    `json:"utm_source"`
	UTMMedium   string    `json:"utm_medium"`
	UTMCampaign string    `json:"utm_campaign"`
	UTMContent  string    `json:"utm_content"`
	UTMTerm     string    `json:"utm_term"`
	LCP         int       `json:"lcp"`
	INP         int       `json:"inp"`
	CLSPresent  bool      `json:"cls_present"`
	CLS         int       `json:"cls"`
	FCP         int       `json:"fcp"`
	TTFB        int       `json:"ttfb"`
}

// BotVisit represents a single bot/crawler page view.
type BotVisit struct {
	SiteID    string    `json:"site_id"`
	BotName   string    `json:"bot_name"`
	IPHash    string    `json:"-"`
	UserAgent string    `json:"user_agent"`
	Path      string    `json:"path"`
	Timestamp time.Time `json:"timestamp"`
}

// Event represents a single custom event emitted via window.Nanolytica.track().
// Props are stored as parallel arrays to match the SQLite events table schema
// (Array(LowCardinality(String)) keys / Array(String) values), keeping keys well-compressed
// while permitting high-cardinality values.
type Event struct {
	SiteID      string    `json:"site_id"`
	VisitorID   string    `json:"visitor_id"`
	SessionID   string    `json:"session_id"`
	EventName   string    `json:"event_name"`
	Path        string    `json:"path"`
	PropKeys    []string  `json:"prop_keys"`
	PropValues  []string  `json:"prop_values"`
	Value       *float64  `json:"value,omitempty"`
	Country     string    `json:"country"`
	Browser     string    `json:"browser"`
	OS          string    `json:"os"`
	Device      string    `json:"device"`
	UTMSource   string    `json:"utm_source"`
	UTMMedium   string    `json:"utm_medium"`
	UTMCampaign string    `json:"utm_campaign"`
	Timestamp   time.Time `json:"timestamp"`
}

const (
	ReservedPrefix = "nanolytica_"
)

var eventNameRe = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// ValidateEventName returns nil when the name is well-formed. Reserved-prefix names are
// accepted here (the tracker fires nanolytica_outbound / nanolytica_file_download /
// nanolytica_404 itself); user-facing guards live in the tracker, not the server.
func ValidateEventName(name string) error {
	if name == "" {
		return errInvalidEventName
	}
	if len(name) > MaxEventNameLen {
		return errInvalidEventName
	}
	if !eventNameRe.MatchString(name) {
		return errInvalidEventName
	}
	return nil
}

// ValidateProps enforces count and length caps. Returns parallel keys/values in a stable
// (key-sorted) order so that SQLite storage is consistent across clients.
func ValidateProps(props map[string]string) ([]string, []string, error) {
	if len(props) == 0 {
		return nil, nil, nil
	}
	if len(props) > MaxPropCount {
		return nil, nil, errTooManyProps
	}
	keys := make([]string, 0, len(props))
	for k := range props {
		if len(k) == 0 || len(k) > MaxPropKeyLen || !eventNameRe.MatchString(k) {
			return nil, nil, errInvalidPropKey
		}
		keys = append(keys, k)
	}
	// Stable order for storage / tests.
	sortStrings(keys)
	values := make([]string, len(keys))
	for i, k := range keys {
		v := props[k]
		if len(v) > MaxPropValueLen {
			return nil, nil, errPropValueTooLong
		}
		values[i] = v
	}
	return keys, values, nil
}

// Stats holds aggregated analytics data.
type Stats struct {
	ChartRange          string            `json:"-"`
	DurationSamples     int               `json:"duration_samples"`
	ScrollSamples       int               `json:"scroll_samples"`
	Coverage            *VisitorCoverage  `json:"coverage,omitempty"`
	Period              string            `json:"period"`
	UniqueVisitors      int               `json:"unique_visitors"`
	TotalViews          int               `json:"total_views"`
	AvgDuration         int               `json:"avg_duration_sec"`
	AvgScrollDepth      int               `json:"avg_scroll_depth"`
	TopPages            []PageStat        `json:"top_pages"`
	LatestPages         []LatestPageVisit `json:"latest_pages"`
	BrowserStats        []DimensionStat   `json:"browsers"`
	OSStats             []DimensionStat   `json:"os"`
	DeviceStats         []DimensionStat   `json:"devices"`
	ReferrerStats       []DimensionStat   `json:"referrers"`
	ScreenSizeStats     []DimensionStat   `json:"screen_sizes"`
	CountryStats        []DimensionStat   `json:"countries"`
	UTMMediumStats      []DimensionStat   `json:"utm_medium"`
	UTMCampaignStats    []DimensionStat   `json:"utm_campaign"`
	UTMContentStats     []DimensionStat   `json:"utm_content"`
	UTMTermStats        []DimensionStat   `json:"utm_term"`
	DailyViews          []DailyView       `json:"daily_views"`
	DailyUniqueVisitors []DailyView       `json:"daily_unique_visitors"`
	DailyAvgDuration    []DailyView       `json:"daily_avg_duration"`
	DailyAvgScrollDepth []DailyView       `json:"daily_avg_scroll_depth"`
	TotalPagePaths      int               `json:"total_page_paths"`
}

type VisitorCoverage struct {
	KnownCountryViews  int `json:"known_country_views"`
	UnknownSourceViews int `json:"unknown_source_views"`
	IdentifiedViews    int `json:"identified_views"`
	IdentifiedPages    int `json:"identified_pages"`
	EngagedPages       int `json:"engaged_pages"`
	DurationSamples    int `json:"duration_samples"`
}

// HeadlineStats holds just the four aggregate headline metrics used for period comparison.
type HeadlineStats struct {
	DurationSamples int
	ScrollSamples   int
	UniqueVisitors  int
	TotalViews      int
	AvgDuration     int
	AvgScrollDepth  int
}

// BotStats holds aggregated bot analytics data.
type BotStats struct {
	ChartRange  string          `json:"-"`
	Period      string          `json:"period"`
	TotalVisits int             `json:"total_visits"`
	TopBots     []DimensionStat `json:"top_bots"`
	TopPages    []PageStat      `json:"top_pages"`
	DailyVisits []DailyView     `json:"daily_visits"`
}

// PageStat represents page view statistics.
type PageStat struct {
	Path  string `json:"path"`
	Views int    `json:"views"`
}

// LatestPageVisit represents a single recent page visit.
type LatestPageVisit struct {
	Path      string `json:"path"`
	Timestamp string `json:"timestamp"`
	Browser   string `json:"browser"`
}

// DimensionStat represents a dimension breakdown (browser, OS, etc.).
type DimensionStat struct {
	Name     string `json:"name"`
	Count    int    `json:"count"`
	Visitors int    `json:"visitors"`
}

// DailyView represents views per day.
type DailyView struct {
	Date    string `json:"date"`
	Views   int    `json:"views"`
	Missing bool   `json:"missing,omitempty"`
}

// PageBreakdown holds per-page analytics breakdowns.
type PageBreakdown struct {
	Path             string          `json:"path"`
	TotalViews       int             `json:"total_views"`
	UniqueVisitors   int             `json:"unique_visitors"`
	AvgDuration      int             `json:"avg_duration_sec"`
	AvgScrollDepth   int             `json:"avg_scroll_depth"`
	BrowserStats     []DimensionStat `json:"browsers"`
	OSStats          []DimensionStat `json:"os"`
	DeviceStats      []DimensionStat `json:"devices"`
	ReferrerStats    []DimensionStat `json:"referrers"`
	ScreenSizeStats  []DimensionStat `json:"screen_sizes"`
	CountryStats     []DimensionStat `json:"countries"`
	UTMMediumStats   []DimensionStat `json:"utm_medium"`
	UTMCampaignStats []DimensionStat `json:"utm_campaign"`
	UTMContentStats  []DimensionStat `json:"utm_content"`
	UTMTermStats     []DimensionStat `json:"utm_term"`
}

// WebVitalMetric holds average and count for a single web vital metric.
type WebVitalMetric struct {
	Avg   int `json:"avg"`
	P75   int `json:"p75"`
	Count int `json:"count"`
}

// WebVitalScore returns "good", "needs-work", or "poor" for a metric value.
func WebVitalScore(metric string, value int) string {
	switch metric {
	case "lcp":
		if value < 2500 {
			return "good"
		} else if value < 4000 {
			return "needs-work"
		}
		return "poor"
	case "inp":
		if value < 200 {
			return "good"
		} else if value < 500 {
			return "needs-work"
		}
		return "poor"
	case "cls":
		// CLS stored as value * 1000 (e.g., 0.1 = 100)
		if value < 100 {
			return "good"
		} else if value < 250 {
			return "needs-work"
		}
		return "poor"
	case "fcp":
		if value < 1800 {
			return "good"
		} else if value < 3000 {
			return "needs-work"
		}
		return "poor"
	case "ttfb":
		if value < 800 {
			return "good"
		} else if value < 1800 {
			return "needs-work"
		}
		return "poor"
	}
	return "unknown"
}

// WebVitalsStats holds aggregated web vitals data.
type WebVitalsStats struct {
	LCP    WebVitalMetric           `json:"lcp"`
	INP    WebVitalMetric           `json:"inp"`
	CLS    WebVitalMetric           `json:"cls"`
	FCP    WebVitalMetric           `json:"fcp"`
	TTFB   WebVitalMetric           `json:"ttfb"`
	ByPage []WebVitalsPageBreakdown `json:"by_page"`
}

// WebVitalsPageBreakdown holds web vitals averages for a single page.
type WebVitalsPageBreakdown struct {
	Path     string `json:"path"`
	LCP      int    `json:"lcp"`
	INP      int    `json:"inp"`
	CLS      int    `json:"cls"`
	FCP      int    `json:"fcp"`
	TTFB     int    `json:"ttfb"`
	Visitors int    `json:"visitors"`
}

// FilterOperator represents a filter comparison operator.
type FilterOperator int

const (
	FilterEq          FilterOperator = iota // exact match (default)
	FilterNeq                               // not equal (prefix: !)
	FilterContains                          // contains substring (prefix: ~)
	FilterNotContains                       // does not contain (prefix: !~)
	FilterStartsWith                        // starts with (prefix: ^)
	FilterRegex                             // regex match (prefix: /regex/)
)

// ParseFilterValue extracts the operator and clean value from a filter string.
// Prefix syntax: !value (neq), ~value (contains), !~value (not contains),
// ^value (starts with), /regex/ (regex). No prefix = exact match.
func ParseFilterValue(raw string) (FilterOperator, string) {
	if raw == "" {
		return FilterEq, ""
	}
	if len(raw) >= 2 && raw[0] == '!' && raw[1] == '~' {
		return FilterNotContains, raw[2:]
	}
	switch raw[0] {
	case '!':
		return FilterNeq, raw[1:]
	case '~':
		return FilterContains, raw[1:]
	case '^':
		return FilterStartsWith, raw[1:]
	case '/':
		if len(raw) > 2 && raw[len(raw)-1] == '/' {
			return FilterRegex, raw[1 : len(raw)-1]
		}
	}
	return FilterEq, raw
}

// filterCondition returns a SQL condition and optional arg for a single filter.
func filterCondition(column string, op FilterOperator, value string) (string, any, bool) {
	switch op {
	case FilterNeq:
		return column + " != ?", value, true
	case FilterContains:
		return "position(" + column + ", ?) > 0", value, true
	case FilterNotContains:
		return "position(" + column + ", ?) = 0", value, true
	case FilterStartsWith:
		return "startsWith(" + column + ", ?)", value, true
	case FilterRegex:
		return "match(" + column + ", ?)", value, true
	default:
		return column + " = ?", value, true
	}
}

// StatsFilters holds optional dimension filters for stats queries.
// Values may contain operator prefixes: !value, ~value, !~value, ^value, /regex/
type StatsFilters struct {
	Path        string
	Browser     string
	OS          string
	Device      string
	Referrer    string
	Country     string
	ScreenSize  string // Category name: Phone, Tablet, Desktop, Large Screen
	UTMSource   string
	UTMMedium   string
	UTMCampaign string
	UTMContent  string
	UTMTerm     string
	Match       string // "all" (AND, default) or "any" (OR)
}

// screenSizeConditions maps a screen size category to a SQLite WHERE condition on screen_size width.
var screenSizeConditions = map[string]string{
	"Phone":        "CAST(screen_size AS INTEGER) <= 640",
	"Tablet":       "CAST(screen_size AS INTEGER) > 640 AND CAST(screen_size AS INTEGER) <= 1024",
	"Desktop":      "CAST(screen_size AS INTEGER) > 1024 AND CAST(screen_size AS INTEGER) <= 1920",
	"Large Screen": "CAST(screen_size AS INTEGER) > 1920",
}

// IsEmpty returns true if no filters are set.
func (f StatsFilters) IsEmpty() bool {
	return f.Path == "" && f.Browser == "" && f.OS == "" && f.Device == "" && f.Referrer == "" && f.Country == "" && f.ScreenSize == "" && f.UTMSource == "" && f.UTMMedium == "" && f.UTMCampaign == "" && f.UTMContent == "" && f.UTMTerm == ""
}

// BuildClause returns the WHERE clause suffix and args for all active filters.
// Supports operator prefixes in values: !value (neq), ~value (contains),
// !~value (not contains), ^value (starts with), /regex/ (regex).
// When Match is "any", conditions are joined with OR; otherwise AND (default).
func (f StatsFilters) BuildClause() (string, []any) {
	var conditions []string
	var args []any

	addFilter := func(column, raw string) {
		if raw == "" {
			return
		}
		op, val := ParseFilterValue(raw)
		if val == "" {
			return
		}
		cond, arg, hasArg := filterCondition(column, op, val)
		conditions = append(conditions, cond)
		if hasArg {
			args = append(args, arg)
		}
	}

	addFilter("path", f.Path)
	addFilter("browser", f.Browser)
	addFilter("os", f.OS)
	addFilter("device", f.Device)
	addFilter("referrer", f.Referrer)
	addFilter("country", f.Country)
	addFilter("utm_source", f.UTMSource)
	addFilter("utm_medium", f.UTMMedium)
	addFilter("utm_campaign", f.UTMCampaign)
	addFilter("utm_content", f.UTMContent)
	addFilter("utm_term", f.UTMTerm)

	// Screen size uses special width-based conditions (no operator support)
	if f.ScreenSize != "" {
		if c, ok := screenSizeConditions[f.ScreenSize]; ok {
			conditions = append(conditions, c)
		}
	}

	if len(conditions) == 0 {
		return "", nil
	}

	joiner := " AND "
	if f.Match == "any" {
		joiner = " OR "
	}

	return " AND (" + strings.Join(conditions, joiner) + ")", args
}

// CacheKey returns a string representation for cache key inclusion.
func (f StatsFilters) CacheKey() string {
	if f.IsEmpty() {
		return ""
	}
	return "|fp=" + f.Path + "|fb=" + f.Browser + "|fo=" + f.OS + "|fd=" + f.Device + "|fr=" + f.Referrer + "|fc=" + f.Country + "|fs=" + f.ScreenSize + "|fus=" + f.UTMSource + "|fum=" + f.UTMMedium + "|fuc=" + f.UTMCampaign + "|fuct=" + f.UTMContent + "|fut=" + f.UTMTerm + "|fm=" + f.Match
}

// HashIP creates a salted SHA-256 hash of an IP address.
func HashIP(salt, ip string) string {
	h := sha256.New()
	h.Write([]byte(salt + ip))
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// GenerateVisitorID creates a salted visitor ID from IP and User-Agent.
func GenerateVisitorID(salt, ip, userAgent string) string {
	h := sha256.New()
	h.Write([]byte(salt + ip + "|" + userAgent))
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// extractAppVersion parses a native app user-agent ("MyApp/1.2.3 (...)") into a label ("MyApp 1.2.3").
func extractAppVersion(ua string) string {
	part := ua
	if i := strings.Index(ua, " "); i > 0 {
		part = ua[:i]
	}
	return strings.Replace(part, "/", " ", 1)
}

// ParseUserAgent extracts browser, OS, and device from User-Agent string.
func ParseUserAgent(ua string) (browser, os, device string) {
	ua = strings.ToLower(ua)

	switch {
	case strings.Contains(ua, "firefox"):
		browser = "Firefox"
	case strings.Contains(ua, "opera") || strings.Contains(ua, "opr"):
		browser = "Opera"
	case strings.Contains(ua, "edg"):
		browser = "Edge"
	case strings.Contains(ua, "chrome"):
		browser = "Chrome"
	case strings.Contains(ua, "safari"):
		browser = "Safari"
	default:
		browser = "Other"
	}

	switch {
	case strings.Contains(ua, "windows"):
		os = "Windows"
	case strings.Contains(ua, "android"):
		os = "Android"
	case strings.Contains(ua, "iphone") || strings.Contains(ua, "ipad"):
		os = "iOS"
	case strings.Contains(ua, "macintosh") || strings.Contains(ua, "mac os"):
		os = "macOS"
	case strings.Contains(ua, "linux"):
		os = "Linux"
	default:
		os = "Other"
	}

	switch {
	case strings.Contains(ua, "tablet") || strings.Contains(ua, "ipad"):
		device = "Tablet"
	case strings.Contains(ua, "mobile"):
		device = "Mobile"
	default:
		device = "Desktop"
	}

	return
}

// botPatternsList contains all patterns used to detect bots/crawlers.
var botPatternsList = []string{
	"bot", "crawler", "spider", "crawl", "slurp", "scrape",
	"googlebot", "bingbot", "yandex", "baidu", "duckduckbot",
	"sogou", "exabot", "applebot", "petalbot",
	"facebookexternalhit", "twitterbot", "linkedinbot",
	"whatsapp", "telegrambot", "discordbot", "slackbot",
	"ahrefsbot", "semrushbot", "mj12bot", "dotbot", "rogerbot",
	"screaming frog",
	"gptbot", "chatgpt-user", "claudebot", "anthropic",
	"ccbot", "bytespider", "cohere-ai", "perplexitybot",
	"ia_archiver", "archive.org_bot",
	"curl/", "wget/", "python-requests", "python-urllib",
	"go-http-client", "node-fetch", "axios/", "httpx",
	"java/", "okhttp", "apache-httpclient", "libwww-perl",
	"postman", "insomnia",
	"headlesschrome", "phantomjs", "selenium", "puppeteer",
	"playwright",
	"apachebench", "siege", "wrk", "locust", "k6/",
	"uptimerobot", "pingdom", "statuscake", "datadog",
	"newrelic", "site24x7",
}

// IsBot checks if the User-Agent is likely a bot/crawler.
func IsBot(ua string) bool {
	ua = strings.ToLower(ua)
	for _, pattern := range botPatternsList {
		if strings.Contains(ua, pattern) {
			return true
		}
	}
	return false
}

// knownBots maps UA substrings to display names, checked in order.
var knownBots = []struct {
	pattern string
	name    string
}{
	{"googlebot", "Googlebot"}, {"bingbot", "Bingbot"}, {"yandex", "Yandex"},
	{"baidu", "Baidu"}, {"duckduckbot", "DuckDuckBot"}, {"sogou", "Sogou"},
	{"exabot", "Exabot"}, {"applebot", "Applebot"}, {"petalbot", "PetalBot"},
	{"slurp", "Yahoo Slurp"},
	{"facebookexternalhit", "Facebook"}, {"twitterbot", "Twitterbot"},
	{"linkedinbot", "LinkedIn"}, {"whatsapp", "WhatsApp"},
	{"telegrambot", "Telegram"}, {"discordbot", "Discord"}, {"slackbot", "Slack"},
	{"ahrefsbot", "Ahrefs"}, {"semrushbot", "SEMrush"}, {"mj12bot", "Majestic"},
	{"dotbot", "Moz"}, {"rogerbot", "Moz"}, {"screaming frog", "Screaming Frog"},
	{"gptbot", "GPTBot"}, {"chatgpt-user", "ChatGPT"}, {"claudebot", "ClaudeBot"},
	{"anthropic", "Anthropic"}, {"ccbot", "Common Crawl"}, {"bytespider", "ByteSpider"},
	{"cohere-ai", "Cohere"}, {"perplexitybot", "Perplexity"},
	{"ia_archiver", "Internet Archive"}, {"archive.org_bot", "Internet Archive"},
	{"curl/", "curl"}, {"wget/", "wget"}, {"python-requests", "Python Requests"},
	{"python-urllib", "Python urllib"}, {"go-http-client", "Go HTTP"},
	{"node-fetch", "Node Fetch"}, {"axios/", "Axios"}, {"httpx", "HTTPX"},
	{"java/", "Java HTTP"}, {"okhttp", "OkHttp"}, {"apache-httpclient", "Apache HC"},
	{"libwww-perl", "libwww-perl"}, {"postman", "Postman"}, {"insomnia", "Insomnia"},
	{"headlesschrome", "Headless Chrome"}, {"phantomjs", "PhantomJS"},
	{"selenium", "Selenium"}, {"puppeteer", "Puppeteer"}, {"playwright", "Playwright"},
	{"apachebench", "ApacheBench"}, {"siege", "Siege"}, {"wrk", "wrk"},
	{"locust", "Locust"}, {"k6/", "k6"},
	{"uptimerobot", "UptimeRobot"}, {"pingdom", "Pingdom"},
	{"statuscake", "StatusCake"}, {"datadog", "Datadog"},
	{"newrelic", "New Relic"}, {"site24x7", "Site24x7"},
	{"crawler", "Generic Crawler"}, {"spider", "Generic Spider"}, {"bot", "Other Bot"},
}

// ExtractBotName extracts the bot name from User-Agent string.
func ExtractBotName(ua string) string {
	ua = strings.ToLower(ua)
	for _, b := range knownBots {
		if strings.Contains(ua, b.pattern) {
			return b.name
		}
	}
	return "Unknown"
}

// referrerDomainRegex is pre-compiled for use in CleanReferrer.
var referrerDomainRegex = regexp.MustCompile(`^https?://(?:www\.)?([^/]+)`)

// knownReferrer maps domain substrings to clean display names.
// Order matters: first match wins. More specific patterns should come first.
var knownReferrers = []struct {
	pattern string // substring matched against lowercase domain
	name    string
}{
	// Email (before search engines — mail.google must match before google.)
	{"mail.google.", "Gmail"},
	{"outlook.", "Outlook"},
	{"mail.yahoo.", "Yahoo Mail"},
	// Search engines
	{"google.", "Google"},
	{"bing.", "Bing"},
	{"duckduckgo.", "DuckDuckGo"},
	{"yahoo.", "Yahoo"},
	{"baidu.", "Baidu"},
	{"yandex.", "Yandex"},
	{"ecosia.", "Ecosia"},
	{"brave.", "Brave Search"},
	{"startpage.", "Startpage"},
	{"search.naver.", "Naver"},
	// Social media (specific subdomains before broad patterns)
	{"l.facebook.com", "Facebook"},
	{"lm.facebook.com", "Facebook"},
	{"facebook.", "Facebook"},
	{"fb.com", "Facebook"},
	{"l.instagram.com", "Instagram"},
	{"instagram.", "Instagram"},
	{"reddit.", "Reddit"},
	{"old.reddit.", "Reddit"},
	{"twitter.", "Twitter"},
	{"x.com", "Twitter"},
	{"t.co/", "Twitter"},
	{"linkedin.", "LinkedIn"},
	{"lnkd.in", "LinkedIn"},
	{"youtube.", "YouTube"},
	{"youtu.be", "YouTube"},
	{"tiktok.", "TikTok"},
	{"pinterest.", "Pinterest"},
	{"pin.it", "Pinterest"},
	{"mastodon.", "Mastodon"},
	{"threads.net", "Threads"},
	{"bsky.app", "Bluesky"},
	{"tumblr.", "Tumblr"},
	{"discord.", "Discord"},
	{"slack.", "Slack"},
	{"telegram.", "Telegram"},
	{"t.me/", "Telegram"},
	{"whatsapp.", "WhatsApp"},
	{"wa.me", "WhatsApp"},
	{"snapchat.", "Snapchat"},
	// Dev / Tech
	{"github.", "GitHub"},
	{"gitlab.", "GitLab"},
	{"bitbucket.", "Bitbucket"},
	{"stackoverflow.", "Stack Overflow"},
	{"stackexchange.", "Stack Exchange"},
	{"news.ycombinator.", "Hacker News"},
	{"lobste.rs", "Lobsters"},
	{"dev.to", "DEV Community"},
	{"medium.", "Medium"},
	{"substack.", "Substack"},
	{"hashnode.", "Hashnode"},
	{"producthunt.", "Product Hunt"},
	// News / Aggregators
	{"flipboard.", "Flipboard"},
	{"pocket.", "Pocket"},
	{"feedly.", "Feedly"},
	// Android apps
	{"android-app://", "Android App"},
}

// CleanReferrer extracts and normalizes the referrer source.
func CleanReferrer(ref string) string {
	if ref == "" {
		return "Direct"
	}

	refLower := strings.ToLower(ref)

	for _, kr := range knownReferrers {
		if strings.Contains(refLower, kr.pattern) {
			return kr.name
		}
	}

	matches := referrerDomainRegex.FindStringSubmatch(ref)
	if len(matches) > 1 {
		return matches[1]
	}

	return "Other"
}

// ResolveSource returns the traffic source, preferring utm_source over the raw referrer.
func ResolveSource(utmSource, referrer string) string {
	if utmSource != "" {
		return utmSource
	}
	return CleanReferrer(referrer)
}

// generateSessionID creates a session ID derived from visitor identity and date.
func generateSessionID(visitorID string) string {
	day := time.Now().UTC().Format("2006-01-02")
	h := sha256.New()
	h.Write([]byte(visitorID + "|" + day))
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// JourneyTransition represents a page to page navigation flow.
type JourneyTransition struct {
	Source string
	Target string
	Count  int
}

// JourneyData holds journey/flow analysis results.
type JourneyData struct {
	Transitions []JourneyTransition
	EntryPages  []PageStat
	ExitPages   []PageStat
}

// FunnelStep represents one step in a funnel definition.
type FunnelStep struct {
	Path  string `json:"path"`
	Label string `json:"label"`
}

// FunnelDefinition is a saved funnel stored in SQLite.
type FunnelDefinition struct {
	ID        string
	SiteID    string
	TeamID    string
	Name      string
	Steps     []FunnelStep
	CreatedAt time.Time
}

// GoalKind identifies the type of conversion goal.
type GoalKind string

const (
	GoalKindPageview GoalKind = "pageview"
	GoalKindEvent    GoalKind = "event"
)

// PageviewGoalConfig is the JSON config for a pageview goal.
type PageviewGoalConfig struct {
	Path    string `json:"path"`
	MatchOp string `json:"match_op"` // "eq" | "starts_with" | "contains" | "regex"
}

// PropFilter is a single property constraint on an event goal.
type PropFilter struct {
	Key   string `json:"key"`
	Op    string `json:"op"` // "eq" | "neq" | "contains"
	Value string `json:"value"`
}

// EventGoalConfig is the JSON config for an event goal.
type EventGoalConfig struct {
	EventName   string       `json:"event_name"`
	PropFilters []PropFilter `json:"prop_filters,omitempty"`
}

// GoalDefinition is a saved conversion goal stored in SQLite.
type GoalDefinition struct {
	ID        string
	SiteID    string
	TeamID    string
	Name      string
	Kind      GoalKind
	Config    string // raw JSON
	CreatedAt time.Time
}

// GoalStats holds computed stats for one goal over a time range.
type GoalStats struct {
	Completions    int
	UniqueVisitors int
	Denominator    int
	ConversionRate float64
	RevenueTotal   *float64
	Currency       string
}

// RetentionCohort holds one row of the retention grid.
type RetentionCohort struct {
	CohortDate string
	Size       int
	Periods    []int // returning visitors per offset
}

// RetentionData holds the full retention analysis.
type RetentionData struct {
	Granularity string
	Cohorts     []RetentionCohort
	MaxPeriods  int
}

// SessionSummary represents one session in the session list.
type SessionSummary struct {
	SessionID string
	Browser   string
	OS        string
	Device    string
	Country   string
	StartedAt string
	Duration  int
	PageCount int
	Paths     []string
}

// SessionDetail represents one page hit in a session timeline.
type SessionDetail struct {
	Path        string
	Timestamp   string
	DurationSec int
	ScrollDepth int
	Referrer    string
}
