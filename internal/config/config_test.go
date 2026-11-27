package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestLoadDurationAndSecretRequirements(t *testing.T) {
	dir := t.TempDir()
	token := filepath.Join(dir, "token")
	if err := os.WriteFile(token, []byte("0123456789abcdef0123456789abcdef"), 0600); err != nil {
		t.Fatal(err)
	}
	configFile := filepath.Join(dir, "config.yaml")
	body := "listen: 127.0.0.1:8787\nbase_path: /extension\nauth:\n  token_file: " + token + "\ntimeouts:\n  request_header: 5s\ncache:\n  stale_max_age: 30m\n  refresh_cooldown: 15s\nadguard:\n  enabled: true\n  base_url: http://127.0.0.1:3000\n  username: monitor\n  password_file: /secret/adguard\n  status_ttl: 15s\n  stats_ttl: 30s\n"
	if err := os.WriteFile(configFile, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(configFile)
	if err != nil {
		t.Fatal(err)
	}
	if c.Timeouts.RequestHeader.Value().Seconds() != 5 || c.Cache.RefreshWait.Value().Seconds() != 15 || c.AdGuard.StatsTTL.Value().Seconds() != 30 {
		t.Fatalf("duration values were not parsed: %+v", c)
	}
}

func TestLoadRejectsShortToken(t *testing.T) {
	dir := t.TempDir()
	token := filepath.Join(dir, "token")
	if err := os.WriteFile(token, []byte("short"), 0600); err != nil {
		t.Fatal(err)
	}
	configFile := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(configFile, []byte("auth:\n  token_file: "+token+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(configFile); err == nil {
		t.Fatal("expected short token to be rejected")
	}
}

func TestCheckedInExamplesAreValidYAMLAndLoad(t *testing.T) {
	dir := t.TempDir()
	token := filepath.Join(dir, "token")
	if err := os.WriteFile(token, []byte("0123456789abcdef0123456789abcdef"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	for _, example := range []string{filepath.Join(root, "config.example.yaml"), filepath.Join(root, "deploy", "extension", "config.example.yaml")} {
		b, err := os.ReadFile(example)
		if err != nil {
			t.Fatal(err)
		}
		b = []byte(strings.ReplaceAll(string(b), `"/run/secrets/extension_token"`, strconv.Quote(token)))
		configFile := filepath.Join(dir, filepath.Base(filepath.Dir(example))+"-config.yaml")
		if err := os.WriteFile(configFile, b, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(configFile); err != nil {
			t.Fatalf("load %s: %v", example, err)
		}
	}
	compose, err := os.ReadFile(filepath.Join(root, "deploy", "extension.compose.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var value map[string]any
	if err := yaml.Unmarshal(compose, &value); err != nil {
		t.Fatalf("parse compose YAML: %v", err)
	}
}
