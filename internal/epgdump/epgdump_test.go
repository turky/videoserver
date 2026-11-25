package epgdump

import (
	"os"
	"testing"
	"time"
)

func parseFile(t *testing.T, name string) []Channel {
	t.Helper()
	f, err := os.Open("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	chs, err := Parse(f)
	if err != nil {
		t.Fatal(err)
	}
	return chs
}

func TestParseGR(t *testing.T) {
	chs := parseFile(t, "gr27.json")
	if len(chs) != 2 {
		t.Fatalf("channels = %d, want 2", len(chs))
	}
	c := chs[0]
	if c.ServiceID != 1024 || c.NetworkID != 32736 || c.TransportStreamID != 32736 || c.Name != "ＮＨＫ総合１・東京" {
		t.Errorf("channel = %+v", c)
	}
	if c.Satellite != nil || c.Recpt1Channel() != "" {
		t.Errorf("GR channel should have no satellite info: %+v", c.Satellite)
	}
	p := c.Programs[0]
	if p.EventID != 19968 || p.Duration != 420 {
		t.Errorf("program = %+v", p)
	}
	jst := time.FixedZone("JST", 9*3600)
	if got, want := p.Start().In(jst), time.Date(2026, 11, 25, 15, 0, 0, 0, jst); !got.Equal(want) {
		t.Errorf("start = %v, want %v", got, want)
	}
	if p.End().Sub(p.Start()) != 420*time.Second {
		t.Errorf("end-start = %v", p.End().Sub(p.Start()))
	}
	if len(p.Category) == 0 || p.Category[0].Large.Ja != "ニュース／報道" {
		t.Errorf("category = %+v", p.Category)
	}
	if ext := chs[1].Programs[0].ExtDetail; len(ext) != 2 || ext[0].Description == "" || ext[0].Item == "" {
		t.Errorf("extdetail = %+v", ext)
	}
}

func TestParseBS(t *testing.T) {
	chs := parseFile(t, "bs15.json")
	want := map[int]string{101: "BS15_0", 141: "BS13_0", 700: "BS15_0"}
	if len(chs) != len(want) {
		t.Fatalf("channels = %d, want %d", len(chs), len(want))
	}
	for _, c := range chs {
		if got := c.Recpt1Channel(); got != want[c.ServiceID] {
			t.Errorf("sid %d: recpt1 channel = %q, want %q", c.ServiceID, got, want[c.ServiceID])
		}
		if c.NetworkID != 4 {
			t.Errorf("sid %d: network id = %d, want 4", c.ServiceID, c.NetworkID)
		}
	}
}

func TestRecpt1ChannelCS(t *testing.T) {
	c := Channel{Satellite: &SatelliteInfo{TP: "CS4", Slot: 0}}
	if got := c.Recpt1Channel(); got != "CS4" {
		t.Errorf("got %q, want CS4", got)
	}
}
