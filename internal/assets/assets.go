package assets

import (
	"compress/gzip"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

var extContentTypes = map[string]string{
	".html":        "text/html; charset=utf-8",
	".js":          "application/javascript; charset=utf-8",
	".mjs":         "application/javascript; charset=utf-8",
	".css":         "text/css; charset=utf-8",
	".json":        "application/json; charset=utf-8",
	".webmanifest": "application/manifest+json; charset=utf-8",
	".svg":         "image/svg+xml",
	".png":         "image/png",
	".jpg":         "image/jpeg",
	".jpeg":        "image/jpeg",
	".webp":        "image/webp",
	".ico":         "image/x-icon",
	".woff2":       "font/woff2",
	".woff":        "font/woff",
}

func contentTypeFor(path string) string {
	ext := strings.ToLower(filepath.Ext(path))
	if ct, ok := extContentTypes[ext]; ok {
		return ct
	}
	if ct := mime.TypeByExtension(ext); ct != "" {
		return ct
	}
	return "application/octet-stream"
}

// Handler serves the compiled frontend dist directory, supporting pre-compressed .gz assets and SPA fallback.
func Handler(distDir string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.NotFound(w, r)
			return
		}
		cleanPath := filepath.Clean("/" + r.URL.Path)
		if cleanPath == "/" {
			cleanPath = "/index.html"
		}
		target := filepath.Join(distDir, filepath.FromSlash(cleanPath))

		// 1. Check uncompressed file first
		if info, err := os.Stat(target); err == nil && !info.IsDir() {
			w.Header().Set("Content-Type", contentTypeFor(target))
			http.ServeFile(w, r, target)
			return
		}

		// 2. Check pre-compressed .gz file
		if info, err := os.Stat(target + ".gz"); err == nil && !info.IsDir() {
			w.Header().Set("Content-Type", contentTypeFor(target))
			w.Header().Add("Vary", "Accept-Encoding")
			f, err := os.Open(target + ".gz")
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			defer f.Close()

			if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
				w.Header().Set("Content-Encoding", "gzip")
				http.ServeContent(w, r, filepath.Base(target), info.ModTime(), f)
				return
			}

			// Fallback: decompress on the fly if client doesn't accept gzip
			gz, err := gzip.NewReader(f)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			defer gz.Close()
			_, _ = io.Copy(w, gz)
			return
		}

		// 3. SPA fallback to index.html for client-side routes
		indexPath := filepath.Join(distDir, "index.html")
		if _, err := os.Stat(indexPath); err == nil {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			http.ServeFile(w, r, indexPath)
			return
		}
		http.NotFound(w, r)
	})
}
