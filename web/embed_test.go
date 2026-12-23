package web

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHandler(t *testing.T) {
	h := Handler()
	if h == nil {
		t.Skip("web UI not built")
	}
	var etag string
	for _, path := range []string{"/", "/index.html"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `<div id="root">`) ||
			rec.Header().Get("Cache-Control") != "no-cache" {
			t.Errorf("%s: %d %v %.80q", path, rec.Code, rec.Header(), rec.Body.String())
		}
		etag = rec.Header().Get("ETag")
	}
	// ETag で確かめれば 304
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("If-None-Match", etag)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if etag == "" || rec.Code != http.StatusNotModified {
		t.Errorf("revalidate: etag=%q code=%d", etag, rec.Code)
	}
	// 無いパスに index.html を返さない（JS の代わりに HTML が届くと白い画面になる）
	for _, path := range []string{"/assets/missing.js", "/videoserver/assets/index.js", "/no/such/page", "/assets"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "<div") ||
			rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d %v", path, rec.Code, rec.Header())
		}
	}
	// 実在する assets は長期キャッシュ
	entries, _ := fs.ReadDir(dist, "dist/assets")
	if len(entries) > 0 {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", "/assets/"+entries[0].Name(), nil))
		if rec.Code != 200 || !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
			t.Errorf("asset: %d %v", rec.Code, rec.Header())
		}
	}
}
