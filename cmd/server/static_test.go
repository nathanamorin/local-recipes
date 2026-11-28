package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/labstack/echo/v4"
)

func TestStaticHandler(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "build")
	for name, body := range map[string]string{
		"index.html":          "<html>app</html>",
		"sw.js":               "// sw",
		"manifest.json":       "{}",
		"assets/index-abc.js": "js",
		"icons/icon-192.png":  "png",
		"../secret.txt":       "top secret",
	} {
		p := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(body), 0o644)
	}
	e := echo.New()
	e.GET("/*", staticHandler(dir))

	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.URL.Path = path // bypass client-side normalization, like a raw request would
		e.ServeHTTP(rec, req)
		return rec
	}

	cases := []struct {
		path, body, cache, ctype string
	}{
		{"/", "<html>app</html>", "no-cache", ""},
		{"/plan", "<html>app</html>", "no-cache", ""},
		{"/sw.js", "// sw", "no-cache", ""},
		{"/manifest.json", "{}", "no-cache", "application/manifest+json"},
		{"/assets/index-abc.js", "js", "public, max-age=31536000, immutable", ""},
		{"/icons/icon-192.png", "png", "public, max-age=3600", ""},
		// Traversal attempts fall back to the SPA instead of leaking files.
		{"/../secret.txt", "<html>app</html>", "no-cache", ""},
		{"/assets/../../secret.txt", "<html>app</html>", "no-cache", ""},
	}
	for _, c := range cases {
		rec := get(c.path)
		if rec.Code != http.StatusOK || rec.Body.String() != c.body {
			t.Errorf("GET %s: %d %q, want %q", c.path, rec.Code, rec.Body.String(), c.body)
		}
		if got := rec.Header().Get("Cache-Control"); got != c.cache {
			t.Errorf("GET %s: Cache-Control %q, want %q", c.path, got, c.cache)
		}
		if c.ctype != "" && rec.Header().Get("Content-Type") != c.ctype {
			t.Errorf("GET %s: Content-Type %q, want %q", c.path, rec.Header().Get("Content-Type"), c.ctype)
		}
	}
}
