package server_test

import (
	"os"
	"path/filepath"
	"testing"

	"fold/internal/server"
)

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
