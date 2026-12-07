// Package web embeds the built web UI (web/dist, made by `make web`).
package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

//go:embed all:dist
var dist embed.FS

// Handler serves the web UI, or returns nil if it has not been built
// (dist holds only the placeholder).
func Handler() http.Handler {
	root, err := fs.Sub(dist, "dist")
	if err != nil {
		return nil
	}
	index, err := fs.ReadFile(root, "index.html")
	if err != nil {
		return nil
	}
	sum := sha256.Sum256(index)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`
	files := http.FileServerFS(root)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if p == "" || p == "index.html" {
			// index.html は毎回サーバーに確かめさせる（新しいビルドの JS を参照するため）
			// (ServeFileFS は /index.html を / にリダイレクトするので使わない)
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("ETag", etag)
			http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(index))
			return
		}
		if fi, err := fs.Stat(root, p); err != nil || fi.IsDir() {
			// 画面の切り替えは #/guide のようにハッシュで行うので、ほかのパスに
			// index.html を返す必要はない。JS や CSS の代わりに HTML を返すと
			// 白い画面になるうえ、ブラウザに残ることがあるので 404 にする
			w.Header().Set("Cache-Control", "no-store")
			http.NotFound(w, r)
			return
		}
		if strings.HasPrefix(p, "assets/") {
			// ファイル名にハッシュが付いているので長期キャッシュしてよい
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		files.ServeHTTP(w, r)
	})
}
