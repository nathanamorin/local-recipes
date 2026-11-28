package main

import (
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/labstack/echo/v4"
)

// staticHandler serves the built SPA from dir, falling back to index.html
// for client-side routes. The request path is cleaned as an absolute URL
// path before joining, so "../" segments can't escape dir.
func staticHandler(dir string) echo.HandlerFunc {
	return func(c echo.Context) error {
		rel := path.Clean("/" + c.Param("*"))
		p := filepath.Join(dir, filepath.FromSlash(rel))
		h := c.Response().Header()

		info, err := os.Stat(p)
		if err != nil || info.IsDir() {
			// SPA route: always revalidate so a deploy is picked up.
			h.Set("Cache-Control", "no-cache")
			return c.File(filepath.Join(dir, "index.html"))
		}

		switch {
		case strings.HasPrefix(rel, "/assets/"):
			// Vite content-hashes these file names.
			h.Set("Cache-Control", "public, max-age=31536000, immutable")
		case rel == "/sw.js", rel == "/index.html":
			h.Set("Cache-Control", "no-cache")
		case rel == "/manifest.json":
			h.Set("Content-Type", "application/manifest+json")
			h.Set("Cache-Control", "no-cache")
		default:
			h.Set("Cache-Control", "public, max-age=3600")
		}
		return c.File(p)
	}
}
