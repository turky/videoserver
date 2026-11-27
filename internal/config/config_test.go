package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const baseTOML = `
[[tuners]]
device = "/dev/pt3video2"
types = ["GR"]

[paths]
data_dir = "data"
recording_dir = "recordings"
`

func write(t *testing.T, path, s string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadOverlay(t *testing.T) {
	repo, home := t.TempDir(), t.TempDir()
	base := write(t, filepath.Join(repo, "config.toml"), baseTOML)
	local := write(t, filepath.Join(home, "conf", LocalFileName), `
[record]
min_free_gb = 50
stop_free_gb = 5

[paths]
recording_dir = "/media/disk/video/ts"
tmp_dir = "tmp"
encode_dir = "mp4"
`)
	cfg, err := Load(base, local)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Paths.RecordingDir != "/media/disk/video/ts" {
		t.Errorf("recording_dir = %s", cfg.Paths.RecordingDir)
	}
	// 相対パスは、それを書いたファイルの場所が基準
	if cfg.Paths.DataDir != filepath.Join(repo, "data") || cfg.Paths.TmpDir != filepath.Join(home, "conf", "tmp") ||
		cfg.Paths.EncodeDir != filepath.Join(home, "conf", "mp4") {
		t.Errorf("paths = %+v", cfg.Paths)
	}
	// 上書きしなかった設定は残る
	if len(cfg.Tuners) != 1 || cfg.Record.MinFreeGB != 50 || cfg.Record.PreMarginSeconds != 5 {
		t.Errorf("cfg = %+v", cfg)
	}
	if len(cfg.Sources) != 2 || cfg.Sources[1] != local {
		t.Errorf("sources = %v", cfg.Sources)
	}
}

func TestLoadUnknownKey(t *testing.T) {
	dir := t.TempDir()
	base := write(t, filepath.Join(dir, "config.toml"), baseTOML)
	local := write(t, filepath.Join(dir, LocalFileName), "[paths]\nrecording_directory = \"/x\"\n")
	if _, err := Load(base, local); err == nil || !strings.Contains(err.Error(), "recording_directory") {
		t.Errorf("err = %v", err)
	}
}

func TestLocalPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv(LocalEnv, "")
	if p, err := LocalPath(); err != nil || (p != "" && !strings.HasPrefix(p, "/etc/")) {
		t.Errorf("none: %q %v", p, err)
	}
	want := write(t, filepath.Join(home, "videoserver", LocalFileName), "")
	if p, err := LocalPath(); err != nil || p != want {
		t.Errorf("xdg: %q %v", p, err)
	}
	other := write(t, filepath.Join(t.TempDir(), "any.toml"), "")
	t.Setenv(LocalEnv, other)
	if p, err := LocalPath(); err != nil || p != other {
		t.Errorf("env: %q %v", p, err)
	}
	t.Setenv(LocalEnv, filepath.Join(home, "missing.toml"))
	if _, err := LocalPath(); err == nil {
		t.Error("missing env file: want error")
	}
}

func TestBasePath(t *testing.T) {
	for in, want := range map[string]string{
		"": "", "/": "", "/videoserver": "/videoserver", "/videoserver/": "/videoserver",
		"videoserver": "/videoserver", " /tv/rec/ ": "/tv/rec",
	} {
		s := ServerConfig{Listen: "127.0.0.1:8080", BasePath: in}
		if got := s.Base(); got != want {
			t.Errorf("Base(%q) = %q, want %q", in, got, want)
		}
		if got := s.LocalURL(); got != "http://127.0.0.1:8080"+want {
			t.Errorf("LocalURL(%q) = %q", in, got)
		}
	}
	for _, bad := range []string{"/a?b", "/a#b", "/../x", "/a b"} {
		c := Default()
		c.Tuners = []Tuner{{Device: "t0", Types: []BroadcastType{GR}}}
		c.Server.BasePath = bad
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "base_path") {
			t.Errorf("Validate(%q) = %v", bad, err)
		}
	}
}

func TestUILinks(t *testing.T) {
	repo, home := t.TempDir(), t.TempDir()
	base := write(t, filepath.Join(repo, "config.toml"), baseTOML+`
[ui]
[[ui.links]]
label = "HOME"
url = "/"
`)
	cfg, err := Load(base)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.UI.Links) != 1 || cfg.UI.Links[0] != (Link{Label: "HOME", URL: "/"}) {
		t.Errorf("links = %+v", cfg.UI.Links)
	}
	// 上書きするファイルに書くと丸ごと置き換わる
	local := write(t, filepath.Join(home, "a", LocalFileName), `
[[ui.links]]
label = "NAS"
url = "http://nas.local/"
new_tab = true

[[ui.links]]
label = "TOP"
url = "/"
`)
	cfg, err = Load(base, local)
	if err != nil {
		t.Fatal(err)
	}
	want := []Link{{Label: "NAS", URL: "http://nas.local/", NewTab: true}, {Label: "TOP", URL: "/"}}
	if !slices.Equal(cfg.UI.Links, want) {
		t.Errorf("links = %+v", cfg.UI.Links)
	}
	// links = [] で消せる
	none := write(t, filepath.Join(home, "b", LocalFileName), "[ui]\nlinks = []\n")
	if cfg, err = Load(base, none); err != nil || len(cfg.UI.Links) != 0 {
		t.Errorf("links = %+v, err = %v", cfg.UI.Links, err)
	}
	// 既定は HOME → /
	if d := Default().UI.Links; len(d) != 1 || d[0].Label != "HOME" || d[0].URL != "/" {
		t.Errorf("default links = %+v", d)
	}
	bad := write(t, filepath.Join(home, "c", LocalFileName), "[[ui.links]]\nlabel = \"x\"\n")
	if _, err := Load(base, bad); err == nil || !strings.Contains(err.Error(), "ui: links[0]") {
		t.Errorf("err = %v", err)
	}
}

// 上書きファイルの [[tuners]] は既存の要素の項目を引き継がない
func TestOverlayReplacesTables(t *testing.T) {
	repo, home := t.TempDir(), t.TempDir()
	base := write(t, filepath.Join(repo, "config.toml"), baseTOML)
	local := write(t, filepath.Join(home, LocalFileName), "[[tuners]]\ndevice = \"/dev/x\"\n")
	if _, err := Load(base, local); err == nil {
		t.Error("tuner without types must be rejected, not inherit them")
	}
}
