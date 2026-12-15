package server_test

import (
	"os"
	"path/filepath"
	"testing"

	"fold/internal/server"
)

func TestHostedDemoKeepsTheOutboxOnAPublicAddress(t *testing.T) {
	dir := t.TempDir()
	get := func(k string) string {
		return map[string]string{
			"FOLD_HOSTED_DEMO": "1",
			"DATA_DIR":         dir,
			"SITE_URL":         "https://fold.example.org",
			"LISTEN":           "0.0.0.0:8080",
		}[k]
	}
	env, err := server.ReadEnv(get)
	if err != nil {
		t.Fatal(err)
	}
	if !env.Dev || env.SiteURL.String() != "https://fold.example.org" || env.Listen != "0.0.0.0:8080" {
		t.Fatalf("hosted demo: dev %v site %s listen %s", env.Dev, env.SiteURL, env.Listen)
	}
	if _, err := os.Stat(filepath.Join(dir, "dev-secret.key")); err != nil {
		t.Fatal("hosted demo should keep its own key in the data folder, not in the repo")
	}
	publicDev := func(k string) string {
		return map[string]string{
			"DEV": "1", "DATA_DIR": dir, "SITE_URL": "https://fold.example.org", "LISTEN": "0.0.0.0:8080",
		}[k]
	}
	if _, err := server.ReadEnv(publicDev); err == nil {
		t.Fatal("DEV=1 accepted a public address")
	}
	if _, err := server.ReadEnv(func(k string) string {
		return map[string]string{"FOLD_HOSTED_DEMO": "1", "DATA_DIR": dir}[k]
	}); err == nil {
		t.Fatal("hosted demo started without SITE_URL")
	}
}

func TestDevelopmentNeedsAPersistentKey(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "dev-secret.key")
	get := func(k string) string { return map[string]string{"DEV": "1", "DATA_DIR": dir}[k] }
	if err := os.Mkdir(key, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := server.ReadEnv(get); err == nil {
		t.Fatal("started with a key that cannot be read or saved")
	}
	if err := os.Remove(key); err != nil {
		t.Fatal(err)
	}
	var saved string
	for range 2 {
		if _, err := server.ReadEnv(get); err != nil {
			t.Fatal(err)
		}
		keyData, err := os.ReadFile(key)
		if err != nil {
			t.Fatal(err)
		}
		if saved != "" && saved != string(keyData) {
			t.Fatal("restart replaced the development key")
		}
		saved = string(keyData)
	}
}
