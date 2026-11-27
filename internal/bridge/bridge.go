package bridge

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/popuchoco/AdGuard-Home-QNAP-Extension/collectors/qtassh"
	"github.com/popuchoco/AdGuard-Home-QNAP-Extension/collectors/qtscgi"
	"github.com/popuchoco/AdGuard-Home-QNAP-Extension/collectors/qurouterssh"
	"github.com/popuchoco/AdGuard-Home-QNAP-Extension/internal/config"
	"golang.org/x/crypto/ssh/knownhosts"
)

//go:embed web/*
var webFiles embed.FS

type Snapshot struct {
	Status      string    `json:"status"`
	ObservedAt  time.Time `json:"observed_at"`
	AgeSeconds  int64     `json:"age_seconds"`
	Data        any       `json:"data"`
	Limitations []string  `json:"limitations,omitempty"`
	Error       string    `json:"error,omitempty"`
}
type Summary struct {
	SchemaVersion int                 `json:"schema_version"`
	GeneratedAt   time.Time           `json:"generated_at"`
	Sources       map[string]Snapshot `json:"sources"`
}
type record struct {
	snapshot    Snapshot
	updated     time.Time
	lastAttempt time.Time
	running     bool
}
type App struct {
	cfg            config.Config
	ctx            context.Context
	token          []byte
	mu             sync.RWMutex
	records        map[string]*record
	collectors     map[string]func(context.Context) (any, []string, error)
	cancel         context.CancelFunc
	client         *http.Client
	qtsStorage     qtscgi.Storage
	qtsStorageAt   time.Time
	qtsSSH         any
	qtsSSHAt       time.Time
	adguardStats   map[string]any
	adguardStatsAt time.Time
}

func New(c config.Config) (*App, error) {
	token, err := os.ReadFile(c.Auth.TokenFile)
	if err != nil {
		return nil, fmt.Errorf("read API token: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	if len(strings.TrimSpace(string(token))) < 32 {
		cancel()
		return nil, errors.New("API token must contain at least 32 characters")
	}
	a := &App{cfg: c, ctx: ctx, token: []byte(strings.TrimSpace(string(token))), records: map[string]*record{}, collectors: map[string]func(context.Context) (any, []string, error){}, cancel: cancel, client: &http.Client{Timeout: 8 * time.Second}}
	for _, name := range []string{"adguard", "uptime_kuma", "qts", "qurouter"} {
		a.records[name] = &record{snapshot: Snapshot{Status: "unavailable", ObservedAt: time.Now().UTC(), Data: map[string]any{}, Limitations: []string{"no successful snapshot yet"}}}
	}
	a.collectors["adguard"] = a.collectAdGuard
	a.collectors["uptime_kuma"] = a.collectKuma
	a.collectors["qts"] = a.collectQTS
	a.collectors["qurouter"] = a.collectQuRouter
	for name := range a.records {
		go a.loop(ctx, name)
	}
	return a, nil
}
func (a *App) Close() { a.cancel() }

func (a *App) loop(ctx context.Context, name string) {
	interval := a.interval(name)
	if interval <= 0 {
		interval = 60 * time.Second
	}
	_ = a.collect(ctx, name)
	for {
		jitter := time.Duration(0)
		if p := a.cfg.Cache.JitterPercent; p > 0 {
			jitter = time.Duration(rand.Int63n(int64(interval*time.Duration(p)/100 + 1)))
		}
		timer := time.NewTimer(interval + jitter)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
			_ = a.collect(ctx, name)
		}
	}
}
func (a *App) interval(name string) time.Duration {
	switch name {
	case "adguard":
		return minDuration(a.cfg.AdGuard.StatusTTL.Value(), a.cfg.AdGuard.StatsTTL.Value())
	case "uptime_kuma":
		return a.cfg.Kuma.TTL.Value()
	case "qts":
		return a.cfg.QTS.SystemTTL.Value()
	default:
		return a.cfg.Kuma.TTL.Value()
	}
}
func minDuration(x, y time.Duration) time.Duration {
	if x <= 0 {
		return y
	}
	if y <= 0 || x < y {
		return x
	}
	return y
}

func (a *App) collect(ctx context.Context, name string) error {
	a.mu.Lock()
	r := a.records[name]
	if r.running {
		a.mu.Unlock()
		return nil
	}
	r.running = true
	r.lastAttempt = time.Now()
	a.mu.Unlock()
	return a.collectClaimed(ctx, name, r)
}

func (a *App) collectClaimed(ctx context.Context, name string, r *record) error {
	defer func() { a.mu.Lock(); r.running = false; a.mu.Unlock() }()
	collector := a.collectors[name]
	if collector == nil {
		return fmt.Errorf("unknown source %q", name)
	}
	collectCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	data, limits, err := collector(collectCtx)
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now().UTC()
	if err == nil {
		r.updated = now
		r.snapshot = Snapshot{Status: "ok", ObservedAt: now, AgeSeconds: 0, Data: data, Limitations: limits}
		return nil
	}
	if !r.updated.IsZero() && time.Since(r.updated) <= a.cfg.Cache.MaxAge.Value() {
		r.snapshot.Status = "stale"
		r.snapshot.Error = safeError(err)
		r.snapshot.AgeSeconds = int64(time.Since(r.updated).Seconds())
		r.snapshot.Limitations = append(r.snapshot.Limitations, "last refresh failed; showing last known good data")
		return err
	}
	r.snapshot = Snapshot{Status: "unavailable", ObservedAt: now, AgeSeconds: 0, Data: map[string]any{}, Error: safeError(err), Limitations: limits}
	return err
}

func (a *App) get(name string) Snapshot {
	a.mu.RLock()
	defer a.mu.RUnlock()
	r := a.records[name]
	s := r.snapshot
	if !r.updated.IsZero() {
		s.AgeSeconds = int64(time.Since(r.updated).Seconds())
	}
	return s
}
func (a *App) summary() Summary {
	sources := map[string]Snapshot{}
	for _, n := range []string{"adguard", "uptime_kuma", "qts", "qurouter"} {
		sources[n] = a.get(n)
	}
	return Summary{SchemaVersion: 1, GeneratedAt: time.Now().UTC(), Sources: sources}
}

func (a *App) Handler() http.Handler {
	mux := http.NewServeMux()
	prefix := a.cfg.BasePath
	mux.HandleFunc("GET "+prefix, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, prefix+"/", http.StatusTemporaryRedirect)
	})
	mux.HandleFunc("GET "+prefix+"/api/v1/summary", a.authorize(a.handleSummary))
	mux.HandleFunc("GET "+prefix+"/api/v1/sources/{source}", a.authorize(a.handleSource))
	mux.HandleFunc("POST "+prefix+"/api/v1/refresh/{source}", a.authorize(a.handleRefresh))
	mux.Handle(prefix+"/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" && r.Method != "HEAD" {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(path.Clean(r.URL.Path), prefix)
		if name == "" || name == "/" || name == "." {
			name = "/index.html"
		}
		if !strings.HasPrefix(name, "/") {
			name = "/" + name
		}
		b, err := webFiles.ReadFile("web" + name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(name, ".html") {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
		} else if strings.HasSuffix(name, ".css") {
			w.Header().Set("Content-Type", "text/css; charset=utf-8")
		} else if strings.HasSuffix(name, ".js") {
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		}
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		if r.Method == "GET" {
			_, _ = w.Write(b)
		}
	}))
	return securityHeaders(mux)
}
func (a *App) authorize(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		header := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		if header == r.Header.Get("Authorization") || len(header) != len(a.token) || subtle.ConstantTimeCompare([]byte(header), a.token) != 1 {
			writeError(w, http.StatusUnauthorized, "unauthorized", "valid bearer token required")
			return
		}
		next(w, r)
	}
}
func (a *App) handleSummary(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, a.summary())
}
func (a *App) handleSource(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("source")
	if _, ok := a.records[name]; !ok {
		writeError(w, http.StatusNotFound, "unknown_source", "source must be adguard, uptime_kuma, qts, or qurouter")
		return
	}
	writeJSON(w, http.StatusOK, a.get(name))
}
func (a *App) handleRefresh(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("source")
	if name == "qurouter" { /* router projection refreshes its Kuma dependency */
	} else if _, ok := a.records[name]; !ok {
		writeError(w, http.StatusNotFound, "unknown_source", "unknown source")
		return
	}
	a.mu.Lock()
	record := a.records[name]
	last := record.lastAttempt
	busy := record.running
	if busy {
		a.mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if !last.IsZero() && time.Since(last) < a.cfg.Cache.RefreshWait.Value() {
		retry := int(a.cfg.Cache.RefreshWait.Value().Seconds() - time.Since(last).Seconds())
		if retry < 1 {
			retry = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(retry))
		a.mu.Unlock()
		writeError(w, http.StatusTooManyRequests, "cooldown", "source refresh cooldown is active")
		return
	}
	record.running = true
	record.lastAttempt = time.Now()
	a.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
		defer cancel()
		if err := a.collectClaimed(ctx, name, record); err != nil {
			log.Printf("refresh %s: %s", name, safeError(err))
		}
	}()
	w.WriteHeader(http.StatusAccepted)
}

type apiError struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, apiError{Error: code, Message: message})
}
func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; connect-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}
func safeError(err error) string {
	if err == nil {
		return ""
	}
	message := err.Error()
	if strings.HasPrefix(message, "upstream returned HTTP ") {
		return message
	}
	var netErr interface{ Timeout() bool }
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "upstream request timed out"
	}
	return "upstream request failed"
}

func (a *App) collectAdGuard(ctx context.Context) (any, []string, error) {
	if !a.cfg.AdGuard.Enabled {
		return nil, []string{"source disabled in configuration"}, errors.New("source disabled")
	}
	password, err := readSecret(a.cfg.AdGuard.PasswordFile)
	if err != nil {
		return nil, nil, err
	}
	var status map[string]any
	if err = a.getJSON(ctx, strings.TrimRight(a.cfg.AdGuard.BaseURL, "/")+"/control/status", a.cfg.AdGuard.Username, password, &status); err != nil {
		return nil, nil, err
	}
	a.mu.RLock()
	stats := a.adguardStats
	statsAt := a.adguardStatsAt
	a.mu.RUnlock()
	limits := []string{}
	if statsAt.IsZero() || time.Since(statsAt) >= a.cfg.AdGuard.StatsTTL.Value() {
		var fresh map[string]any
		if err = a.getJSON(ctx, strings.TrimRight(a.cfg.AdGuard.BaseURL, "/")+"/control/stats", a.cfg.AdGuard.Username, password, &fresh); err != nil {
			limits = append(limits, "AdGuard statistics refresh failed; the DNS service status is current")
		} else {
			stats = map[string]any{"num_dns_queries": fresh["num_dns_queries"], "num_blocked_filtering": fresh["num_blocked_filtering"], "avg_processing_time": fresh["avg_processing_time"], "dns_queries": fresh["dns_queries"], "blocked_filtering": fresh["blocked_filtering"]}
			statsAt = time.Now()
			a.mu.Lock()
			a.adguardStats, a.adguardStatsAt = stats, statsAt
			a.mu.Unlock()
		}
	}
	data := map[string]any{"status": status, "stats": stats, "stats_observed_at": statsAt}
	return data, limits, nil
}
func (a *App) getJSON(ctx context.Context, endpoint, username, password string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	if username != "" {
		req.SetBasicAuth(username, password)
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("upstream returned HTTP %d", resp.StatusCode)
	}
	limit := a.cfg.Cache.MaxResponseBytes
	if limit <= 0 {
		limit = 1024 * 1024
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return err
	}
	if int64(len(body)) > limit {
		return errors.New("upstream response exceeded configured size limit")
	}
	if err = json.Unmarshal(body, out); err != nil {
		return err
	}
	return nil
}
func readSecret(file string) (string, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	s := strings.TrimSpace(string(b))
	if s == "" {
		return "", errors.New("secret file is empty")
	}
	return s, nil
}

type kumaPage struct {
	PublicGroupList []struct {
		ID          int    `json:"id"`
		Name        string `json:"name"`
		MonitorList []struct {
			ID   int    `json:"id"`
			Name string `json:"name"`
			URL  string `json:"url"`
		} `json:"monitorList"`
	} `json:"publicGroupList"`
	Config struct {
		Title       string `json:"title"`
		Description string `json:"description"`
	} `json:"config"`
}
type heartbeatResponse struct {
	HeartbeatList map[string][]kumaHeartbeat `json:"heartbeatList"`
}
type kumaHeartbeat struct {
	Status int      `json:"status"`
	Ping   *float64 `json:"ping"`
	Time   kumaTime `json:"time"`
}
type kumaTime struct{ time.Time }

func (t *kumaTime) UnmarshalJSON(data []byte) error {
	value := strings.Trim(string(data), `"`)
	if value == "null" || value == "" {
		t.Time = time.Time{}
		return nil
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05.999", "2006-01-02 15:04:05"} {
		parsed, err := time.ParseInLocation(layout, value, time.UTC)
		if err == nil {
			t.Time = parsed.UTC()
			return nil
		}
	}
	return fmt.Errorf("unsupported Uptime Kuma heartbeat timestamp")
}

type kumaMonitor struct {
	ID       int        `json:"id"`
	Name     string     `json:"name"`
	URL      string     `json:"url,omitempty"`
	Group    string     `json:"group,omitempty"`
	Status   string     `json:"status"`
	Ping     *float64   `json:"ping,omitempty"`
	LastSeen *time.Time `json:"last_seen,omitempty"`
}
type kumaData struct {
	Title       string           `json:"title,omitempty"`
	Description string           `json:"description,omitempty"`
	Monitors    []kumaMonitor    `json:"monitors"`
	Groups      []map[string]any `json:"groups"`
}

func (a *App) collectKuma(ctx context.Context) (any, []string, error) {
	if !a.cfg.Kuma.Enabled {
		return nil, []string{"source disabled in configuration"}, errors.New("source disabled")
	}
	base := strings.TrimRight(a.cfg.Kuma.BaseURL, "/")
	slug := url.PathEscape(a.cfg.Kuma.Slug)
	var page kumaPage
	if err := a.getJSON(ctx, base+"/api/status-page/"+slug, "", "", &page); err != nil {
		return nil, nil, err
	}
	var hb heartbeatResponse
	if err := a.getJSON(ctx, base+"/api/status-page/heartbeat/"+slug, "", "", &hb); err != nil {
		return nil, nil, err
	}
	result := kumaData{Title: page.Config.Title, Description: page.Config.Description, Groups: []map[string]any{}, Monitors: []kumaMonitor{}}
	for _, group := range page.PublicGroupList {
		result.Groups = append(result.Groups, map[string]any{"id": group.ID, "name": group.Name})
		for _, monitor := range group.MonitorList {
			item := kumaMonitor{ID: monitor.ID, Name: monitor.Name, URL: monitor.URL, Group: group.Name, Status: "pending"}
			list := hb.HeartbeatList[strconv.Itoa(monitor.ID)]
			if len(list) > 0 {
				last := list[len(list)-1]
				item.Status = heartbeatStatus(last.Status)
				item.Ping = last.Ping
				item.LastSeen = &last.Time.Time
			}
			result.Monitors = append(result.Monitors, item)
		}
	}
	return result, nil, nil
}
func heartbeatStatus(status int) string {
	switch status {
	case 1:
		return "up"
	case 0:
		return "down"
	default:
		return "pending"
	}
}

func (a *App) collectQTS(ctx context.Context) (any, []string, error) {
	s := a.cfg.QTS.SSH
	data := map[string]any{}
	limitations := []string{}
	var primaryErr error
	if a.cfg.QTS.Enabled && a.cfg.QTS.BaseURL != "" {
		password, err := readSecret(a.cfg.QTS.PasswordFile)
		if err != nil {
			primaryErr = err
		} else {
			collector, err := qtscgi.New(qtscgi.Config{BaseURL: a.cfg.QTS.BaseURL, Username: a.cfg.QTS.Username, Password: password, VerifyTLS: a.cfg.QTS.VerifyTLS, CAFile: a.cfg.QTS.CAFile, Timeout: 8 * time.Second})
			if err != nil {
				primaryErr = err
			} else {
				system, err := collector.CollectSystem(ctx)
				if err != nil {
					primaryErr = err
				} else {
					data["system"] = system
					var storage qtscgi.Storage
					a.mu.RLock()
					storage, storageAt := a.qtsStorage, a.qtsStorageAt
					a.mu.RUnlock()
					if storageAt.IsZero() || time.Since(storageAt) >= a.cfg.QTS.StorageTTL.Value() {
						fresh, storageErr := collector.CollectStorage(ctx)
						if storageErr != nil {
							limitations = append(limitations, "storage/SMART refresh failed; retaining prior storage snapshot")
							if storageAt.IsZero() {
								limitations = append(limitations, safeError(storageErr))
							}
						} else {
							storage = fresh
							a.mu.Lock()
							a.qtsStorage, a.qtsStorageAt = fresh, time.Now()
							a.mu.Unlock()
						}
					}
					if !storageAt.IsZero() || len(storage.Volumes) > 0 || len(storage.Disks) > 0 {
						data["storage"] = storage
					}
				}
			}
		}
	}
	if s.Enabled {
		a.mu.RLock()
		sshSnapshot, sshAt := a.qtsSSH, a.qtsSSHAt
		a.mu.RUnlock()
		if sshAt.IsZero() || time.Since(sshAt) >= a.cfg.QTS.RAIDTTL.Value() {
			collector, err := newQTSCollector(s)
			if err == nil {
				var snapshot qtassh.Snapshot
				snapshot, err = collector.Collect(ctx)
				if err == nil {
					sshSnapshot, sshAt = snapshot, time.Now()
					a.mu.Lock()
					a.qtsSSH, a.qtsSSHAt = sshSnapshot, sshAt
					a.mu.Unlock()
				}
			}
			if err != nil {
				limitations = append(limitations, "QTS SSH probe failed")
				if primaryErr == nil {
					primaryErr = err
				}
			}
		}
		if sshSnapshot != nil {
			data["ssh_read_only"] = sshSnapshot
			if snapshot, ok := sshSnapshot.(qtassh.Snapshot); ok {
				limitations = append(limitations, snapshot.Limitations...)
			}
		}
	}
	if len(data) == 0 {
		if primaryErr != nil {
			return nil, limitations, primaryErr
		}
		return nil, []string{"enable QTS CGI or SSH with pinned host-key verification"}, errors.New("QTS collector disabled")
	}
	if data["system"] == nil {
		if data["ssh_read_only"] != nil {
			limitations = append(limitations, "QTS CGI system snapshot is unavailable; showing the SSH-only summary")
			return data, limitations, nil
		}
		return data, limitations, primaryErr
	}
	return data, limitations, nil
}
func newQTSCollector(s config.SSH) (*qtassh.Collector, error) {
	key, err := os.ReadFile(s.IdentityFile)
	if err != nil {
		return nil, fmt.Errorf("read QTS SSH key: %w", err)
	}
	hosts, err := knownhosts.New(s.KnownHostsFile)
	if err != nil {
		return nil, fmt.Errorf("load QTS known_hosts: %w", err)
	}
	return qtassh.New(qtassh.Config{Host: s.Host, Port: s.Port, User: s.User, PrivateKey: key, KnownHosts: hosts, Timeout: s.Timeout.Value()})
}

func (a *App) collectQuRouter(ctx context.Context) (any, []string, error) {
	mode := a.cfg.QuRouter.Mode
	data := map[string]any{"management_url": a.cfg.QuRouter.ManagementURL, "mode": mode}
	limits := []string{}
	var kumaStatus string
	if mode != "ssh" {
		kumaSnap := a.get("uptime_kuma")
		data["availability"] = kumaSnap
		kumaStatus = kumaSnap.Status
		data["checks"] = []kumaMonitor{}
		if source, ok := kumaSnap.Data.(kumaData); ok {
			checks := []kumaMonitor{}
			for _, monitor := range source.Monitors {
				if monitor.Name == a.cfg.QuRouter.PingMonitor || monitor.Name == a.cfg.QuRouter.WebMonitor {
					checks = append(checks, monitor)
				}
			}
			data["checks"] = checks
		}
		if kumaSnap.Status != "ok" && kumaSnap.Status != "stale" {
			limits = append(limits, "QuRouter availability is waiting for the Uptime Kuma snapshot")
		}
	}
	if mode == "ssh" || mode == "uptime_kuma+ssh" {
		sshSnap, err := a.collectRouterSSH(ctx)
		if err != nil {
			limits = append(limits, "QuRouter SSH probe failed")
			if mode == "ssh" {
				return data, limits, err
			}
		} else {
			data["ssh_read_only"] = sshSnap
		}
	}
	if mode != "ssh" && kumaStatus != "ok" && kumaStatus != "stale" && data["ssh_read_only"] == nil {
		return data, limits, errors.New("Uptime Kuma router availability is unavailable")
	}
	return data, limits, nil
}
func (a *App) collectRouterSSH(ctx context.Context) (any, error) {
	s := a.cfg.QuRouter.SSH
	key, err := os.ReadFile(s.IdentityFile)
	if err != nil {
		return nil, fmt.Errorf("read QHora SSH key: %w", err)
	}
	hosts, err := knownhosts.New(s.KnownHostsFile)
	if err != nil {
		return nil, fmt.Errorf("load QHora known_hosts: %w", err)
	}
	collector, err := qurouterssh.New(qurouterssh.Config{Host: s.Host, Port: s.Port, User: s.User, PrivateKey: key, KnownHosts: hosts, Timeout: s.Timeout.Value()})
	if err != nil {
		return nil, err
	}
	return collector.Collect(ctx)
}
