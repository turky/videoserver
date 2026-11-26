package scan

import (
	"io"
	"log/slog"
	"strconv"
	"testing"

	"videoserver/internal/config"
	"videoserver/internal/model"
)

func TestIsTVServiceGR(t *testing.T) {
	for sid, want := range map[int]bool{
		1024:  true,  // 0x0400 NHK総合1・東京
		1025:  true,  // 0x0401 NHK総合2
		1032:  true,  // 0x0408 NHK Eテレ1東京
		1048:  true,  // 0x0418 TBS1
		23608: true,  // 0x5C38 TOKYO MX1
		1408:  false, // 0x0580 ワンセグ（partial reception）
		1152:  false, // 0x0480 データ
	} {
		if got := model.IsTVService(config.GR, sid); got != want {
			t.Errorf("IsTVService(%d) = %v, want %v", sid, got, want)
		}
	}
}

func TestDedupeAndSort(t *testing.T) {
	chs := []model.Channel{
		{Type: config.BS, Channel: "BS15_0", NetworkID: 4, ServiceID: 200},
		{Type: config.GR, Channel: "27", NetworkID: 32736, ServiceID: 1025},
		{Type: config.BS, Channel: "BS15_0", NetworkID: 4, ServiceID: 101},
		{Type: config.GR, Channel: "16", NetworkID: 32391, ServiceID: 23608},
		{Type: config.GR, Channel: "27", NetworkID: 32736, ServiceID: 1024},
		{Type: config.GR, Channel: "40", NetworkID: 32736, ServiceID: 1024}, // 中継局で重複
	}
	got := dedupe(slog.New(slog.NewTextHandler(io.Discard, nil)), chs)
	want := []string{"GR/16/23608", "GR/27/1024", "GR/27/1025", "BS/BS15_0/101", "BS/BS15_0/200"}
	if len(got) != len(want) {
		t.Fatalf("got %d channels, want %d: %+v", len(got), len(want), got)
	}
	for i, c := range got {
		if s := string(c.Type) + "/" + c.Channel + "/" + strconv.Itoa(c.ServiceID); s != want[i] {
			t.Errorf("[%d] = %s, want %s", i, s, want[i])
		}
	}
}
