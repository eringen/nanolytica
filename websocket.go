package main

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/eringen/nanolytica/templates"
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
)

// wsSubscribeMsg is the JSON message the client sends to subscribe/update.
type wsSubscribeMsg struct {
	Receiver      string            `json:"receiver"`
	Action        string            `json:"action"` // "subscribe" or "ping"
	Site          string            `json:"site"`
	Tab           string            `json:"tab"` // "visitors", "bots", "setup"
	Period        string            `json:"period"`
	Timezone      string            `json:"tz"`
	Filters       map[string]string `json:"filters"`
	CustomFrom    string            `json:"custom_from"`
	CustomTo      string            `json:"custom_to"`
	CombinedSites []string          `json:"combined_sites"`
	SiteType      string            `json:"site_type"` // "web" or "native"
}

// wsPushMsg is the JSON message the server sends to talkDOM-ws.
type wsPushMsg struct {
	Receiver string `json:"receiver"`
	Content  string `json:"content"`
	Op       string `json:"op"`
}

// wsSub holds the parsed subscription state for a connection.
type wsSub struct {
	receiver      string
	generation    uint64
	siteID        string
	tab           string
	period        string
	tz            string
	filters       StatsFilters
	customFrom    string
	customTo      string
	combinedSites []string
	siteType      string // "web" or "native"
}

// wsClient represents a single WebSocket connection.
type wsClient struct {
	conn   *websocket.Conn
	userID string
	teamID string
	token  string
	pushMu sync.Mutex
	mu     sync.Mutex // serialises writes
	sub    wsSub
	subMu  sync.RWMutex  // protects sub
	subCh  chan struct{} // signals subscription change
	ctx    context.Context
	cancel context.CancelFunc
}

func (c *wsClient) getSub() wsSub {
	c.subMu.RLock()
	defer c.subMu.RUnlock()
	return c.sub
}

func (c *wsClient) setSub(s wsSub) {
	c.subMu.Lock()
	s.generation = c.sub.generation + 1
	c.sub = s
	c.subMu.Unlock()
	select {
	case c.subCh <- struct{}{}:
	default:
	}
}

func (c *wsClient) write(ctx context.Context, msg wsPushMsg) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return wsjson.Write(ctx, c.conn, msg)
}

// WSHub manages all active WebSocket connections.
type WSHub struct {
	lifecycleMu sync.Mutex
	stopping    bool
	clients     sync.Map // *wsClient → struct{}
	handler     *Handler
	wg          sync.WaitGroup
	done        chan struct{}
	once        sync.Once

	// flush-triggered push: debounce per client to avoid flooding SQLite
	flushMu       sync.Mutex
	flushLastPush map[*wsClient]time.Time
}

const flushPushDebounce = 5 * time.Second

// NewWSHub creates a new hub. Call Shutdown() when the server stops.
func NewWSHub(h *Handler) *WSHub {
	return &WSHub{handler: h, done: make(chan struct{}), flushLastPush: make(map[*wsClient]time.Time)}
}

// NotifyFlush is called after a successful SQLite flush with the affected site IDs.
// It immediately pushes to any realtime subscriber watching those sites (debounced).
func (hub *WSHub) NotifyFlush(siteIDs []string) {
	hub.lifecycleMu.Lock()
	defer hub.lifecycleMu.Unlock()
	if hub.stopping {
		return
	}
	if len(siteIDs) == 0 {
		return
	}
	siteSet := make(map[string]struct{}, len(siteIDs))
	for _, id := range siteIDs {
		siteSet[id] = struct{}{}
	}

	now := time.Now()
	hub.clients.Range(func(k, _ any) bool {
		client := k.(*wsClient)
		sub := client.getSub()
		if sub.period != "realtime" {
			return true
		}

		// Check if any flushed site is relevant to this client
		_, relevant := siteSet[sub.siteID]
		if !relevant {
			for _, id := range sub.combinedSites {
				if _, ok := siteSet[id]; ok {
					relevant = true
					break
				}
			}
		}
		if !relevant {
			return true
		}

		// Debounce: skip if we pushed for this client recently
		hub.flushMu.Lock()
		if now.Sub(hub.flushLastPush[client]) < flushPushDebounce {
			hub.flushMu.Unlock()
			return true
		}
		hub.flushLastPush[client] = now
		hub.flushMu.Unlock()

		hub.wg.Add(1)
		go func() {
			defer hub.wg.Done()
			hub.push(client)
		}()
		return true
	})
}

// Shutdown closes all connections and waits for goroutines to finish.
func (hub *WSHub) Shutdown() {
	hub.lifecycleMu.Lock()
	hub.stopping = true
	hub.once.Do(func() { close(hub.done) })
	hub.clients.Range(func(k, _ any) bool { c := k.(*wsClient); c.cancel(); c.conn.CloseNow(); return true })
	hub.lifecycleMu.Unlock()
	hub.wg.Wait()
}

// HandleDashboardWS is the Echo handler that upgrades the connection.
// Auth middleware already validated the session, so userID is available via getUserID(c).
func (h *Handler) HandleDashboardWS(c echo.Context) error {
	userID := getUserID(c)
	h.wsHub.lifecycleMu.Lock()
	if h.wsHub.stopping {
		h.wsHub.lifecycleMu.Unlock()
		return c.NoContent(http.StatusServiceUnavailable)
	}
	conn, err := websocket.Accept(c.Response(), c.Request(), &websocket.AcceptOptions{
		CompressionMode: websocket.CompressionContextTakeover,
	})
	if err != nil {
		h.wsHub.lifecycleMu.Unlock()
		return fmt.Errorf("ws accept: %w", err)
	}

	ctx, cancel := context.WithCancel(c.Request().Context())
	client := &wsClient{
		conn:   conn,
		userID: userID,
		teamID: getTeamID(c),
		subCh:  make(chan struct{}, 1),
		ctx:    ctx,
		cancel: cancel,
	}

	if cookie, err := c.Cookie(sessionCookieName); err == nil {
		client.token = cookie.Value
	}
	h.wsHub.clients.Store(client, struct{}{})
	h.wsHub.wg.Add(2)

	h.wsHub.lifecycleMu.Unlock()
	go h.wsHub.pushLoop(client)
	h.wsHub.readLoop(client)

	return nil
}

// readLoop reads subscription messages from the client.
func (hub *WSHub) readLoop(client *wsClient) {
	defer hub.wg.Done()
	defer func() {
		client.cancel()
		hub.clients.Delete(client)
		hub.flushMu.Lock()
		delete(hub.flushLastPush, client)
		hub.flushMu.Unlock()
	}()

	for {
		var msg wsSubscribeMsg
		err := wsjson.Read(client.ctx, client.conn, &msg)
		if err != nil {
			return // connection closed
		}

		if msg.Action == "ping" {
			continue
		}

		if msg.Action != "subscribe" {
			continue
		}

		// Validate site ownership (unless it's a combined view — those are validated per-site during render)
		if msg.Site != "" && len(msg.CombinedSites) == 0 {
			if _, err := uuid.Parse(msg.Site); err != nil {
				continue
			}
			site, err := hub.handler.userDB.GetSite(msg.Site)
			if err != nil || site == nil || site.TeamID != client.teamID {
				continue // silently skip unauthorized sites
			}
		}

		sub := wsSub{
			receiver:      msg.Receiver,
			siteID:        msg.Site,
			tab:           msg.Tab,
			period:        msg.Period,
			tz:            msg.Timezone,
			customFrom:    msg.CustomFrom,
			customTo:      msg.CustomTo,
			combinedSites: msg.CombinedSites,
			siteType:      msg.SiteType,
		}
		if f := msg.Filters; f != nil {
			sub.filters = statsFilters(func(key string) string { return f[key] })
		}
		client.setSub(sub)
	}
}

// pushLoop periodically renders and pushes content to the client.
func (hub *WSHub) pushLoop(client *wsClient) {
	defer hub.wg.Done()
	defer client.conn.CloseNow()

	// Wait for first subscription before pushing anything
	select {
	case <-client.subCh:
	case <-hub.done:
		return
	case <-client.ctx.Done():
		return
	}

	interval := 60 * time.Second
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	// Push immediately on first subscription
	hub.push(client)

	for {
		sub := client.getSub()
		newInterval := 60 * time.Second
		if sub.period == "realtime" {
			newInterval = 10 * time.Second
		}
		if newInterval != interval {
			interval = newInterval
			ticker.Reset(interval)
		}

		select {
		case <-ticker.C:
			hub.push(client)
		case <-client.subCh:
			ticker.Reset(interval)
			hub.push(client)
		case <-hub.done:
			client.conn.Close(websocket.StatusGoingAway, "server shutdown")
			return
		case <-client.ctx.Done():
			return
		}
	}
}

// push renders the fragment for the client's current subscription and sends it.
func (hub *WSHub) push(client *wsClient) {
	client.pushMu.Lock()
	defer client.pushMu.Unlock()
	sub := client.getSub()
	if sub.siteID == "" && len(sub.combinedSites) == 0 {
		return
	}
	if sub.tab != "visitors" && sub.tab != "bots" {
		return // setup fragment is static, no need to push
	}

	if _, valid := hub.handler.userDB.VerifySession(client.token); !valid {
		client.cancel()
		return
	}
	if _, err := hub.handler.userDB.TeamAccess(client.teamID, client.userID); err != nil {
		client.cancel()
		return
	}
	ctx, cancel := context.WithTimeout(client.ctx, dashboardQueryTimeout)
	defer cancel()

	html, err := hub.handler.renderFragmentHTML(ctx, client.teamID, sub)
	if err != nil {
		slog.Debug("ws push render error", "user_id", client.userID, "error", err)
		return
	}

	client.subMu.RLock()
	defer client.subMu.RUnlock()
	if client.sub.generation != sub.generation {
		return
	}
	// Recheck after rendering: removal may happen while SQLite is queried.
	if _, err := hub.handler.userDB.TeamAccess(client.teamID, client.userID); err != nil {
		client.cancel()
		return
	}
	receiver := sub.receiver
	// Compatibility with older dashboard bundles.
	if receiver == "" {
		receiver = "content"
	}
	msg := wsPushMsg{Receiver: receiver, Content: html, Op: "inner"}
	if err := client.write(ctx, msg); err != nil {
		slog.Debug("ws push write error", "user_id", client.userID, "error", err)
		client.cancel() // disconnect
	}
}

// renderFragmentHTML renders the appropriate HTML fragment for the subscription.
func (h *Handler) renderFragmentHTML(ctx context.Context, teamID string, sub wsSub) (string, error) {
	loc := loadTimezone(sub.tz)
	period, days, hourly, monthly := parsePeriod(sub.period)

	var from, to time.Time
	var err error
	if period == "custom" {
		var cHourly, cMonthly bool
		from, to, cHourly, cMonthly, err = parseCustomRange(sub.customFrom, sub.customTo, loc)
		if err != nil {
			return "", fmt.Errorf("invalid custom range: %w", err)
		}
		days = int(to.Sub(from).Hours() / 24)
		hourly = cHourly
		monthly = cMonthly
	} else {
		from, to = periodTimeRange(days, hourly, loc)
	}
	tz := tzName(loc)

	if sub.tab != "visitors" && sub.tab != "bots" {
		return "", fmt.Errorf("unsupported live tab")
	}
	// Combined view
	if len(sub.combinedSites) > 0 {
		return h.renderConsolidatedHTML(ctx, teamID, sub.combinedSites, from, to, hourly, monthly, tz)
	}

	site, err := h.userDB.GetSite(sub.siteID)
	if err != nil || site == nil || site.TeamID != teamID {
		return "", fmt.Errorf("site no longer available")
	}
	sub.siteType = site.Type
	switch sub.tab {
	case "bots":
		return h.renderBotStatsHTML(ctx, sub.siteID, from, to, days, hourly, monthly, tz)
	default: // "visitors"
		return h.renderStatsHTML(ctx, sub.siteID, from, to, days, hourly, monthly, sub.filters, tz, period == "realtime", sub.siteType)
	}
}

// renderStatsHTML renders the visitor stats fragment to a string.
func (h *Handler) renderStatsHTML(ctx context.Context, siteID string, from, to time.Time, days int, hourly, monthly bool, filters StatsFilters, tz string, realtimeMode bool, siteType string) (string, error) {
	topN := 10
	stats, err := h.store.GetStats(ctx, siteID, from, to, hourly, monthly, topN, filters, tz, true)
	if err != nil {
		return "", fmt.Errorf("get stats: %w", err)
	}
	realtime, _ := h.store.GetRealtimeVisitors(ctx, siteID)
	statsVM := h.statsViewModel(ctx, stats, siteID, from, to, filters, realtimeMode, hourly, monthly)
	var buf bytes.Buffer
	if err := templates.StatsFragment(statsVM, realtime, days, hourly, monthly, realtimeMode, siteType).Render(ctx, &buf); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// renderBotStatsHTML renders the bot stats fragment to a string.
func (h *Handler) renderBotStatsHTML(ctx context.Context, siteID string, from, to time.Time, days int, hourly, monthly bool, tz string) (string, error) {
	topN := 10
	stats, err := h.store.GetBotStats(ctx, siteID, from, to, hourly, monthly, topN, tz, true)
	if err != nil {
		return "", fmt.Errorf("get bot stats: %w", err)
	}
	statsVM := convertBotStatsToViewModel(stats)
	var buf bytes.Buffer
	if err := templates.BotStatsFragment(statsVM, days, hourly, monthly).Render(ctx, &buf); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// renderConsolidatedHTML renders the consolidated fragment to a string.
func (h *Handler) renderConsolidatedHTML(ctx context.Context, teamID string, siteIDs []string, from, to time.Time, hourly, monthly bool, tz string) (string, error) {
	topN := 10
	type result struct {
		site  *Site
		stats *Stats
		err   error
	}
	results := make([]result, len(siteIDs))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)

	for i, siteID := range siteIDs {
		if _, err := uuid.Parse(siteID); err != nil {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(idx int, sid string) {
			defer func() { <-sem }()
			defer wg.Done()
			site, siteErr := h.userDB.GetSite(sid)
			if siteErr != nil || site == nil || site.TeamID != teamID {
				results[idx] = result{err: fmt.Errorf("not authorized")}
				return
			}
			stats, statsErr := h.store.GetStats(ctx, sid, from, to, hourly, monthly, topN, StatsFilters{}, tz, true)
			results[idx] = result{site: site, stats: stats, err: statsErr}
		}(i, siteID)
	}
	wg.Wait()

	var siteVMs []templates.ConsolidatedSiteViewModel
	var totalVisitors, totalViews, sumDuration, sumScroll int
	for _, r := range results {
		if r.err != nil || r.stats == nil {
			continue
		}
		chartJSON := denseChartJSON(r.stats.DailyViews)
		siteVMs = append(siteVMs, templates.ConsolidatedSiteViewModel{
			ID:          r.site.ID,
			Name:        r.site.Name,
			ChartData:   string(chartJSON),
			ChartRange:  r.stats.ChartRange,
			Visitors:    clampNonNeg(r.stats.UniqueVisitors),
			Views:       clampNonNeg(r.stats.TotalViews),
			AvgDuration: clampNonNeg(r.stats.AvgDuration),
			AvgScroll:   clampNonNeg(r.stats.AvgScrollDepth),
		})
		totalVisitors += clampNonNeg(r.stats.UniqueVisitors)
		totalViews += clampNonNeg(r.stats.TotalViews)
		sumDuration += clampNonNeg(r.stats.AvgDuration)
		sumScroll += clampNonNeg(r.stats.AvgScrollDepth)
	}

	count := len(siteVMs)
	avgDuration, avgScroll := 0, 0
	if count > 0 {
		avgDuration = sumDuration / count
		avgScroll = sumScroll / count
	}

	var buf bytes.Buffer
	if err := templates.ConsolidatedFragment(siteVMs, totalVisitors, totalViews, avgDuration, avgScroll).Render(ctx, &buf); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// subscriptionFromQuery builds a wsSub from echo query params (used by HTTP fragment handlers).
func subscriptionFromQuery(c echo.Context) wsSub {
	return wsSub{
		siteID:     c.QueryParam("site"),
		tab:        c.QueryParam("tab"),
		period:     c.QueryParam("period"),
		tz:         c.QueryParam("tz"),
		customFrom: c.QueryParam("from"),
		customTo:   c.QueryParam("to"),
		filters:    parseStatsFiltersFromQuery(c),
		combinedSites: func() []string {
			s := c.QueryParam("sites")
			if s == "" {
				return nil
			}
			return strings.Split(s, ",")
		}(),
	}
}

// Wait for any in-flight push before completing a local membership change.
func (h *Handler) disconnectTeamClients(teamID, userID string) {
	if h.wsHub == nil {
		return
	}
	h.wsHub.clients.Range(func(key, _ any) bool {
		client := key.(*wsClient)
		if client.teamID == teamID && (userID == "" || client.userID == userID) {
			client.pushMu.Lock()
			client.cancel()
			client.conn.CloseNow()
			client.pushMu.Unlock()
		}
		return true
	})
}
