// Package config loads the TOML configuration for videoserver.
package config

import (
	"fmt"
	"net"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// Broadcast type of a channel / tuner capability.
type BroadcastType string

const (
	GR BroadcastType = "GR" // 地上デジタル
	BS BroadcastType = "BS"
	CS BroadcastType = "CS"
)

func (t BroadcastType) Valid() bool { return t == GR || t == BS || t == CS }

type Config struct {
	Recpt1  Recpt1Config  `toml:"recpt1"`
	Epgdump EpgdumpConfig `toml:"epgdump"`
	Tuners  []Tuner       `toml:"tuners"`
	Scan    ScanConfig    `toml:"scan"`
	EPG     EPGConfig     `toml:"epg"`
	Record  RecordConfig  `toml:"record"`
	Server  ServerConfig  `toml:"server"`
	Paths   PathsConfig   `toml:"paths"`
	Encode  EncodeConfig  `toml:"encode"`
	UI      UIConfig      `toml:"ui"`

	// Sources lists the files read, in order (not a setting).
	Sources []string `toml:"-"`
}

type Recpt1Config struct {
	Path string `toml:"path"`
}

type EpgdumpConfig struct {
	Path string `toml:"path"`
}

type Tuner struct {
	Device string          `toml:"device"`
	Types  []BroadcastType `toml:"types"`
}

func (t Tuner) Supports(bt BroadcastType) bool { return slices.Contains(t.Types, bt) }

type ScanConfig struct {
	GRChannelFrom int      `toml:"gr_channel_from"`
	GRChannelTo   int      `toml:"gr_channel_to"`
	GRSeconds     int      `toml:"gr_seconds"`  // 1chあたりの受信秒数
	BSChannels    []string `toml:"bs_channels"` // 探索するBSトランスポンダ
	BSSeconds     int      `toml:"bs_seconds"`
}

type EPGConfig struct {
	DailyAt        string   `toml:"daily_at"`        // 毎日の取得時刻 "04:00"
	GRSeconds      int      `toml:"gr_seconds"`      // 地デジ: 物理chごとの受信秒数
	BSChannels     []string `toml:"bs_channels"`     // BS: 受信するTS（結果は合算）
	BSSeconds      int      `toml:"bs_seconds"`      // BS: TSごとの受信秒数
	RetentionHours int      `toml:"retention_hours"` // 終了後この時間を過ぎた番組を消す
}

type RecordConfig struct {
	PreMarginSeconds  int `toml:"pre_margin_seconds"`  // 番組開始の何秒前から録るか
	PostMarginSeconds int `toml:"post_margin_seconds"` // 番組終了後に何秒余分に録るか
	// 空き容量: min_free_gb を下回っていたら録画を始めない。
	// 録画中に stop_free_gb を下回ったら録画を止める（0 = 確認しない）
	MinFreeGB  float64 `toml:"min_free_gb"`
	StopFreeGB float64 `toml:"stop_free_gb"`
}

func (r RecordConfig) MinFreeBytes() uint64  { return uint64(r.MinFreeGB * 1e9) }
func (r RecordConfig) StopFreeBytes() uint64 { return uint64(r.StopFreeGB * 1e9) }

// EncodeConfig: 録画を MP4 にする ffmpeg の設定。
// 実行されるのは ffmpeg <input_args> -i <ts> <output_args> -f mp4 <出力>
type EncodeConfig struct {
	FFmpegPath  string   `toml:"ffmpeg_path"`
	Concurrency int      `toml:"concurrency"` // 同時に動かす ffmpeg の数
	InputArgs   []string `toml:"input_args"`
	OutputArgs  []string `toml:"output_args"`
}

// UIConfig: Web 画面の設定。
type UIConfig struct {
	// Links はメニューの右端に出すリンク（書いた順）。空にすると何も出さない
	Links []Link `toml:"links"`
}

type Link struct {
	Label  string `toml:"label" json:"label"`
	URL    string `toml:"url" json:"url"`
	NewTab bool   `toml:"new_tab" json:"new_tab"` // 新しいタブで開く
}

type ServerConfig struct {
	Listen string `toml:"listen"` // ":8080" = 全インタフェース、"127.0.0.1:8080" = このPCのみ
	// BasePath はアプリケーションのルート URL（例 "/videoserver"）。nginx などで
	// パスを変えずに転送するときに使う。空なら "/"
	BasePath string `toml:"base_path"`
}

// Base returns BasePath normalized to "" or "/a/b" (no trailing slash).
func (s ServerConfig) Base() string {
	b := strings.TrimSpace(s.BasePath)
	if b == "" {
		return ""
	}
	b = path.Clean("/" + b)
	if b == "/" {
		return ""
	}
	return b
}

// LocalURL is the base URL to reach the server from this machine
// (including the base path).
func (s ServerConfig) LocalURL() string {
	host, port, err := net.SplitHostPort(s.Listen)
	if err != nil {
		return "http://127.0.0.1:8080"
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + s.Base()
}

type PathsConfig struct {
	DataDir      string `toml:"data_dir"`      // videoserver.db など
	TmpDir       string `toml:"tmp_dir"`       // EPG取得用の一時TS
	RecordingDir string `toml:"recording_dir"` // 録画ファイルの保存先
	EncodeDir    string `toml:"encode_dir"`    // MP4 の保存先（空なら TS と同じ場所）
}

func Default() Config {
	return Config{
		Recpt1:  Recpt1Config{Path: "recpt1"},
		Epgdump: EpgdumpConfig{Path: "epgdump"},
		Scan: ScanConfig{
			GRChannelFrom: 13, GRChannelTo: 62, GRSeconds: 15,
			BSChannels: []string{"BS1_0", "BS3_0", "BS5_0", "BS9_0", "BS13_0", "BS15_0", "BS19_0", "BS21_0", "BS23_0"},
			BSSeconds:  20,
		},
		EPG: EPGConfig{
			DailyAt: "04:00", GRSeconds: 60,
			BSChannels: []string{"BS15_0", "BS13_0"}, BSSeconds: 240,
			RetentionHours: 24,
		},
		Record: RecordConfig{PreMarginSeconds: 5, PostMarginSeconds: 0, MinFreeGB: 10, StopFreeGB: 2},
		Server: ServerConfig{Listen: ":8080"},
		Encode: EncodeConfig{
			FFmpegPath:  "ffmpeg",
			Concurrency: 1,
			InputArgs:   []string{"-analyzeduration", "10M", "-probesize", "10M", "-fflags", "+genpts+discardcorrupt"},
			OutputArgs: []string{
				"-map", "0:v:0", "-map", "0:a:0", "-sn", "-dn",
				"-vf", "bwdif=mode=send_frame:parity=auto",
				"-c:v", "libx264", "-preset", "veryfast", "-crf", "23",
				"-c:a", "aac", "-b:a", "192k", "-movflags", "+faststart",
			},
		},
		UI:    UIConfig{Links: []Link{{Label: "HOME", URL: "/"}}},
		Paths: PathsConfig{DataDir: "data", TmpDir: "data/tmp", RecordingDir: "recordings"},
	}
}

// LocalFileName is the machine-specific config file that, when found,
// is read on top of the main config (see LocalPath).
const LocalFileName = "videoserver_conf.toml"

// LocalEnv names an environment variable holding the path of the local
// config file. When it is set the file must exist.
const LocalEnv = "VIDEOSERVER_CONF"

// LocalPath finds the local config file. The first existing one of
//
//	$VIDEOSERVER_CONF
//	$XDG_CONFIG_HOME/videoserver/videoserver_conf.toml (~/.config/...)
//	/etc/videoserver/videoserver_conf.toml
//
// is returned; "" means there is none.
func LocalPath() (string, error) {
	if p := os.Getenv(LocalEnv); p != "" {
		if _, err := os.Stat(p); err != nil {
			return "", fmt.Errorf("%s=%s: %w", LocalEnv, p, err)
		}
		return p, nil
	}
	var cands []string
	if dir, err := os.UserConfigDir(); err == nil {
		cands = append(cands, filepath.Join(dir, "videoserver", LocalFileName))
	}
	cands = append(cands, filepath.Join("/etc/videoserver", LocalFileName))
	for _, p := range cands {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	return "", nil
}

// Load reads path on top of the defaults, then each of overlays on top of
// that, and validates the result. Settings in a later file win; arrays
// such as [[tuners]] are replaced as a whole. Relative paths in [paths]
// are relative to the directory of the file that sets them.
func Load(path string, overlays ...string) (Config, error) {
	cfg := Default()
	for _, p := range append([]string{path}, overlays...) {
		if err := cfg.decodeFile(p); err != nil {
			return cfg, err
		}
	}
	return cfg, cfg.Validate()
}

func (c *Config) decodeFile(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	// [[tuners]] や [[ui.links]] のような表の配列は、書いたファイルで丸ごと
	// 置き換える。toml は既存の要素を再利用して書かれていない項目を残すので、
	// 先に空にしておく
	var raw map[string]any
	if _, err := toml.Decode(string(b), &raw); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	if _, ok := raw["tuners"]; ok {
		c.Tuners = nil
	}
	if ui, ok := raw["ui"].(map[string]any); ok {
		if _, ok := ui["links"]; ok {
			c.UI.Links = nil
		}
	}
	md, err := toml.Decode(string(b), c)
	if err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	if und := md.Undecoded(); len(und) > 0 {
		return fmt.Errorf("%s: unknown setting %s", path, und[0])
	}
	// 相対パスは設定ファイルのあるディレクトリを基準にする（systemd などで
	// 作業ディレクトリが違っても同じ場所を使うように）。最初のファイルの
	// 時点で既定値も含めて絶対パスになるので、後のファイルで相対のまま
	// 残っているのはそのファイルで書かれたものだけ
	base, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return err
	}
	for _, p := range []*string{&c.Paths.DataDir, &c.Paths.TmpDir, &c.Paths.RecordingDir, &c.Paths.EncodeDir} {
		if *p != "" && !filepath.IsAbs(*p) {
			*p = filepath.Join(base, *p)
		}
	}
	c.Sources = append(c.Sources, path)
	return nil
}

func (c Config) Validate() error {
	if len(c.Tuners) == 0 {
		return fmt.Errorf("no [[tuners]] configured")
	}
	seen := map[string]bool{}
	for _, t := range c.Tuners {
		if t.Device == "" {
			return fmt.Errorf("tuner without device")
		}
		if seen[t.Device] {
			return fmt.Errorf("duplicate tuner device %s", t.Device)
		}
		seen[t.Device] = true
		if len(t.Types) == 0 {
			return fmt.Errorf("tuner %s: no types", t.Device)
		}
		for _, bt := range t.Types {
			if !bt.Valid() {
				return fmt.Errorf("tuner %s: invalid type %q", t.Device, bt)
			}
		}
	}
	if _, err := time.Parse("15:04", c.EPG.DailyAt); err != nil {
		return fmt.Errorf("epg: daily_at %q: want HH:MM", c.EPG.DailyAt)
	}
	if c.EPG.GRSeconds <= 0 || c.EPG.BSSeconds <= 0 {
		return fmt.Errorf("epg: gr_seconds and bs_seconds must be > 0")
	}
	if c.Record.PreMarginSeconds < 0 || c.Record.PostMarginSeconds < 0 {
		return fmt.Errorf("record: margins must be >= 0")
	}
	if c.Encode.Concurrency < 1 {
		return fmt.Errorf("encode: concurrency must be >= 1")
	}
	if c.Record.MinFreeGB < 0 || c.Record.StopFreeGB < 0 {
		return fmt.Errorf("record: min_free_gb and stop_free_gb must be >= 0")
	}
	if c.Record.StopFreeGB > c.Record.MinFreeGB && c.Record.MinFreeGB > 0 {
		return fmt.Errorf("record: stop_free_gb must not exceed min_free_gb")
	}
	if _, _, err := net.SplitHostPort(c.Server.Listen); err != nil {
		return fmt.Errorf("server: listen %q: %w", c.Server.Listen, err)
	}
	if b := c.Server.BasePath; strings.ContainsAny(b, "?#%\\ ") || strings.Contains(b, "..") {
		return fmt.Errorf("server: base_path %q: use a plain path such as \"/videoserver\"", b)
	}
	for i, l := range c.UI.Links {
		if strings.TrimSpace(l.Label) == "" || strings.TrimSpace(l.URL) == "" {
			return fmt.Errorf("ui: links[%d]: label and url are required", i)
		}
	}
	if c.Scan.GRChannelFrom > c.Scan.GRChannelTo {
		return fmt.Errorf("scan: gr_channel_from > gr_channel_to")
	}
	return nil
}

// DBPath is the SQLite database file.
func (c Config) DBPath() string { return filepath.Join(c.Paths.DataDir, "videoserver.db") }

// TunersFor returns the tuners that can receive bt, in config order.
func (c Config) TunersFor(bt BroadcastType) []Tuner {
	var out []Tuner
	for _, t := range c.Tuners {
		if t.Supports(bt) {
			out = append(out, t)
		}
	}
	return out
}
