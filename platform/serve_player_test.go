package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestServePlayerHTMLOnlyKnownPages(t *testing.T) {
	root := t.TempDir()
	players := filepath.Join(root, "players")
	if err := os.MkdirAll(players, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(players, "demo.html"), []byte("demo __ORYX_VER__"), 0644); err != nil {
		t.Fatal(err)
	}

	get := func(path string) int {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		servePlayerHTML(context.Background(), w, req, root)
		if w.Code == http.StatusOK && (strings.Contains(w.Body.String(), "__ORYX_VER__") || !strings.Contains(w.Body.String(), "demo ")) {
			t.Fatalf("GET %s: body was not stamped: %q", path, w.Body.String())
		}
		return w.Code
	}

	if code := get("/players/demo.html"); code != http.StatusOK {
		t.Fatalf("known page status = %v, want 200", code)
	}
	for _, path := range []string{
		"/players/missing.html",
		"/players/../secret.html",
		"/players/%2e%2e/secret.html",
		"/players/sub/demo.html",
		"/other/demo.html",
	} {
		if code := get(path); code != http.StatusNotFound {
			t.Fatalf("GET %s status = %v, want 404", path, code)
		}
	}
}
