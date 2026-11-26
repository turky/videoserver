// Package config loads the TOML configuration for videoserver.
package config

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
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

type ServerConfig struct {
	Listen string `toml:"listen"` // ":8080" = 全インタフェース、"127.0.0.1:8080" = このPCのみ
}

// LocalURL is the base URL to reach the server from this machine.
func (s ServerConfig) LocalURL() string {
	host, port, err := net.SplitHostPort(s.Listen)
	if err != nil {
		return "http://127.0.0.1:8080"
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}

type PathsConfig struct {
	DataDir      string `toml:"data_dir"`      // videoserver.db など
	TmpDir       string `toml:"tmp_dir"`       // EPG取得用の一時TS
	RecordingDir string `toml:"recording_dir"` // 録画ファイルの保存先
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
		Paths:  PathsConfig{DataDir: "data", TmpDir: "data/tmp", RecordingDir: "recordings"},
	}
}

// Load reads path on top of the defaults and validates the result.
func Load(path string) (Config, error) {
	cfg := Default()
	b, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	if err := toml.Unmarshal(b, &cfg); err != nil {
		return cfg, fmt.Errorf("parse %s: %w", path, err)
	}
	// 相対パスは設定ファイルのあるディレクトリを基準にする（systemd などで
	// 作業ディレクトリが違っても同じ場所を使うように）
	base, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return cfg, err
	}
	for _, p := range []*string{&cfg.Paths.DataDir, &cfg.Paths.TmpDir, &cfg.Paths.RecordingDir} {
		if *p != "" && !filepath.IsAbs(*p) {
			*p = filepath.Join(base, *p)
		}
	}
	return cfg, cfg.Validate()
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
	if c.Record.MinFreeGB < 0 || c.Record.StopFreeGB < 0 {
		return fmt.Errorf("record: min_free_gb and stop_free_gb must be >= 0")
	}
	if c.Record.StopFreeGB > c.Record.MinFreeGB && c.Record.MinFreeGB > 0 {
		return fmt.Errorf("record: stop_free_gb must not exceed min_free_gb")
	}
	if _, _, err := net.SplitHostPort(c.Server.Listen); err != nil {
		return fmt.Errorf("server: listen %q: %w", c.Server.Listen, err)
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
