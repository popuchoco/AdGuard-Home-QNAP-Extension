package bridge

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/popuchoco/AdGuard-Home-QNAP-Extension/internal/config"
)

func TestAPIRequiresBearerTokenAndServesEmbeddedUI(t *testing.T) {
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "token")
	if err := os.WriteFile(tokenFile, []byte("0123456789abcdef0123456789abcdef"), 0600); err != nil {
		t.Fatal(err)
	}
	app, err := New(config.Config{BasePath: "/extension", Auth: config.Auth{TokenFile: tokenFile}, Cache: config.CacheConfig{}})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	handler := app.Handler()
	unauthorized := httptest.NewRecorder()
	handler.ServeHTTP(unauthorized, httptest.NewRequest(http.MethodGet, "/extension/api/v1/summary", nil))
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized status = %d", unauthorized.Code)
	}
	authorized := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/extension/api/v1/summary", nil)
	req.Header.Set("Authorization", "Bearer 0123456789abcdef0123456789abcdef")
	handler.ServeHTTP(authorized, req)
	if authorized.Code != http.StatusOK {
		t.Fatalf("authorized status = %d: %s", authorized.Code, authorized.Body.String())
	}
	ui := httptest.NewRecorder()
	handler.ServeHTTP(ui, httptest.NewRequest(http.MethodGet, "/extension/", nil))
	if ui.Code != http.StatusOK || !strings.Contains(ui.Body.String(), "<html lang=") {
		t.Fatalf("embedded UI response = %d", ui.Code)
	}
}

func TestKumaHeartbeatTimestampFormats(t *testing.T) {
	for _, value := range []string{`"2026-11-27 02:13:22.013"`, `"2026-11-27T02:13:22.013Z"`} {
		var parsed kumaTime
		if err := json.Unmarshal([]byte(value), &parsed); err != nil {
			t.Fatalf("parse %s: %v", value, err)
		}
		if parsed.Location() != time.UTC || parsed.Year() != 2026 {
			t.Fatalf("unexpected timestamp for %s: %v", value, parsed.Time)
		}
	}
}
