package bridge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/popuchoco/AdGuard-Home-QNAP-Extension/collectors/qtscgi"
	"github.com/popuchoco/AdGuard-Home-QNAP-Extension/internal/config"
)

// This opt-in test talks to the configured home-lab devices using read-only APIs.
// It is skipped in normal CI and requires explicit BRIDGE_LIVE=1.
func TestLiveReadOnlyIntegration(t *testing.T) {
	if os.Getenv("BRIDGE_LIVE") != "1" {
		t.Skip("set BRIDGE_LIVE=1 to contact live services")
	}
	dir := t.TempDir()
	passFile := filepath.Join(dir, "adguard-password")
	qtsFile := filepath.Join(dir, "qts-password")
	if err := os.WriteFile(passFile, []byte(requiredEnv(t, "BRIDGE_AGH_PASSWORD")), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(qtsFile, []byte(requiredEnv(t, "BRIDGE_QTS_PASSWORD")), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		Cache:    config.CacheConfig{MaxAge: config.Duration(30 * time.Minute), MaxResponseBytes: 1024 * 1024},
		AdGuard:  config.AdGuard{Enabled: true, BaseURL: requiredEnv(t, "BRIDGE_AGH_URL"), Username: requiredEnv(t, "BRIDGE_AGH_USER"), PasswordFile: passFile, StatusTTL: config.Duration(15 * time.Second), StatsTTL: config.Duration(30 * time.Second)},
		Kuma:     config.Kuma{Enabled: true, BaseURL: requiredEnv(t, "BRIDGE_KUMA_URL"), Slug: requiredEnv(t, "BRIDGE_KUMA_SLUG"), TTL: config.Duration(time.Minute)},
		QTS:      config.QTS{Enabled: true, BaseURL: requiredEnv(t, "BRIDGE_QTS_URL"), Username: requiredEnv(t, "BRIDGE_QTS_USER"), PasswordFile: qtsFile, VerifyTLS: false, StorageTTL: config.Duration(5 * time.Minute)},
		QuRouter: config.QuRouter{Mode: "uptime_kuma", PingMonitor: "QHora Ping", WebMonitor: "QuRouter Web", ManagementURL: "http://192.168.100.1"},
	}
	a := &App{cfg: cfg, client: &http.Client{Timeout: 8 * time.Second}}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	agData, _, err := a.collectAdGuard(ctx)
	if err != nil {
		t.Fatalf("AdGuard collector: %v", err)
	}
	kumaResult, _, err := a.collectKuma(ctx)
	if err != nil {
		t.Fatalf("Uptime Kuma collector: %v", err)
	}
	qtsResult, _, err := a.collectQTS(ctx)
	if err != nil {
		t.Fatalf("QTS collector: %v", err)
	}
	ag := agData.(map[string]any)
	if ag["status"].(map[string]any)["running"] != true {
		t.Fatal("AdGuard Home did not report running")
	}
	kuma := kumaResult.(kumaData)
	if len(kuma.Monitors) != 5 {
		t.Fatalf("expected five status page monitors, got %d", len(kuma.Monitors))
	}
	qts := qtsResult.(map[string]any)
	system, ok := qts["system"].(qtscgi.System)
	if !ok || system.Model == "" || system.Firmware == "" {
		t.Fatal("QTS system snapshot is missing model or firmware")
	}
	storage, ok := qts["storage"].(qtscgi.Storage)
	if !ok || len(storage.Volumes) == 0 || len(storage.Disks) == 0 || storage.Disks[0].TemperatureC == "" {
		t.Fatal("QTS storage snapshot is missing volume, disk, or nested temperature data")
	}
	tokenFile := filepath.Join(dir, "extension-token")
	if err := os.WriteFile(tokenFile, []byte("0123456789abcdef0123456789abcdef"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg.Auth = config.Auth{TokenFile: tokenFile}
	cfg.BasePath = "/extension"
	app, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if app.get("adguard").Status == "ok" && app.get("uptime_kuma").Status == "ok" && app.get("qts").Status == "ok" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if app.get("qts").Status != "ok" {
		t.Fatal("QTS source did not become available in the running bridge")
	}
	for {
		app.mu.RLock()
		routerRunning := app.records["qurouter"].running
		app.mu.RUnlock()
		if !routerRunning {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := app.collect(ctx, "qurouter"); err != nil {
		t.Fatalf("QuRouter projection: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/extension/api/v1/summary", nil)
	req.Header.Set("Authorization", "Bearer 0123456789abcdef0123456789abcdef")
	response := httptest.NewRecorder()
	app.Handler().ServeHTTP(response, req)
	if response.Code != http.StatusOK {
		t.Fatalf("summary endpoint returned HTTP %d", response.Code)
	}
	var summary Summary
	if err := json.Unmarshal(response.Body.Bytes(), &summary); err != nil {
		t.Fatal(err)
	}
	if summary.Sources["adguard"].Status != "ok" || summary.Sources["uptime_kuma"].Status != "ok" || summary.Sources["qts"].Status != "ok" {
		t.Fatalf("live summary source states are incomplete: %+v", summary.Sources)
	}
	if summary.Sources["qurouter"].Status != "ok" {
		t.Fatal("QuRouter Kuma projection did not return ok")
	}
	t.Logf("live collectors: AdGuard=ok KumaMonitors=%d QTS=ok", len(kuma.Monitors))
}

func requiredEnv(t *testing.T, name string) string {
	t.Helper()
	value := os.Getenv(name)
	if value == "" {
		t.Fatalf("%s is required when BRIDGE_LIVE=1", name)
	}
	return value
}
