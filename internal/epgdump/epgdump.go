// Package epgdump runs epgdump (json mode) and parses its output.
package epgdump

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Channel is one service as emitted by `epgdump json`.
type Channel struct {
	ID                string         `json:"id"` // e.g. "GR1_1024", "BS_101" (epgdump internal; not a recpt1 channel)
	TransportStreamID int            `json:"transport_stream_id"`
	NetworkID         int            `json:"original_network_id"`
	ServiceID         int            `json:"service_id"`
	Name              string         `json:"name"`
	Satellite         *SatelliteInfo `json:"satelliteinfo,omitempty"` // BS/CS only
	Programs          []Program      `json:"programs"`
}

// SatelliteInfo identifies the transponder carrying a BS/CS service.
type SatelliteInfo struct {
	TP   string `json:"TP"`   // "BS15", "CS2"
	Slot int    `json:"SLOT"` // relative TS number inside the TP
}

// Recpt1Channel returns the recpt1 channel name for a BS/CS service
// ("BS15_0" for BS, "CS2" for CS), or "" when unknown.
func (c Channel) Recpt1Channel() string {
	if c.Satellite == nil || c.Satellite.TP == "" {
		return ""
	}
	if strings.HasPrefix(c.Satellite.TP, "BS") {
		return fmt.Sprintf("%s_%d", c.Satellite.TP, c.Satellite.Slot)
	}
	return c.Satellite.TP
}

type Program struct {
	Channel   string      `json:"channel"`
	EventID   int         `json:"event_id"`
	Title     string      `json:"title"`
	Detail    string      `json:"detail"`
	ExtDetail []ExtDetail `json:"extdetail"`
	StartMs   int64       `json:"start"`    // epoch milliseconds
	EndMs     int64       `json:"end"`      // epoch milliseconds
	Duration  int         `json:"duration"` // seconds
	Category  []Category  `json:"category"`
	Video     *Video      `json:"video,omitempty"`
	Audio     []Audio     `json:"audio"`
	FreeCA    bool        `json:"freeCA"`
}

func (p Program) Start() time.Time { return time.UnixMilli(p.StartMs) }
func (p Program) End() time.Time   { return time.UnixMilli(p.EndMs) }

type ExtDetail struct {
	Description string `json:"item_description"`
	Item        string `json:"item"`
}

type Category struct {
	Large  LocalizedText `json:"large"`
	Middle LocalizedText `json:"middle"`
}

type LocalizedText struct {
	Ja string `json:"ja_JP"`
	En string `json:"en"`
}

type Video struct {
	Resolution string `json:"resolution"`
	Aspect     string `json:"aspect"`
}

type Audio struct {
	Type     string `json:"type"`
	LangCode string `json:"langcode"`
	ExtDesc  string `json:"extdesc"`
}

// Parse decodes epgdump JSON output.
func Parse(r io.Reader) ([]Channel, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("epgdump: %w", err)
	}
	var chs []Channel
	if err := json.Unmarshal(repairJSON(b), &chs); err != nil {
		return nil, fmt.Errorf("epgdump: decode json: %w", err)
	}
	return chs, nil
}

// repairJSON fixes the strings epgdump writes without proper escaping.
// epgdump only turns " into \" in program text and copies everything else
// as is, so a backslash in a title or description (e.g. "\e") or a control
// character makes the whole output invalid JSON. Inside strings, a
// backslash that is not followed by " is therefore literal text and is
// doubled, and control characters are written as \u00XX.
func repairJSON(b []byte) []byte {
	out := make([]byte, 0, len(b)+64)
	inStr := false
	for i := 0; i < len(b); i++ {
		c := b[i]
		switch {
		case !inStr:
			if c == '"' {
				inStr = true
			}
			out = append(out, c)
		case c == '\\':
			if i+1 < len(b) && b[i+1] == '"' {
				out = append(out, '\\', '"')
				i++
			} else {
				out = append(out, '\\', '\\')
			}
		case c == '"':
			inStr = false
			out = append(out, c)
		case c < 0x20:
			out = fmt.Appendf(out, `\u%04x`, c)
		default:
			out = append(out, c)
		}
	}
	return out
}

type Runner struct {
	Path string
}

// Dump runs `epgdump json tsPath <tmp>` and returns the parsed result.
// The intermediate JSON file is written next to tsPath and removed afterwards.
func (r Runner) Dump(ctx context.Context, tsPath string) ([]Channel, error) {
	out := tsPath + ".json"
	defer os.Remove(out)
	cmd := exec.CommandContext(ctx, r.Path, "json", tsPath, out)
	if b, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("epgdump: %w: %s", err, strings.TrimSpace(string(b)))
	}
	f, err := os.Open(out)
	if err != nil {
		return nil, fmt.Errorf("epgdump: %w", err)
	}
	defer f.Close()
	return Parse(f)
}
