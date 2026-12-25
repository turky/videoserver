package search

import (
	"slices"
	"testing"
	"time"

	"videoserver/internal/model"
)

func TestTags(t *testing.T) {
	for title, want := range map[string][]string{
		"【連続テレビ小説】ほんまもん（２５）【解】【字】【再】": {"解", "字", "再"},
		"町中華で飲ろうぜ【Ｓ】":                 {"S"},
		"映画[字][SS][無料]":               {"字", "SS", "無料"},
		"ドラマ【Ｒ－１５】【字】【字】":             {"R15+", "字"},
		"ニュース":    nil,
		"【特集】【字】": {"字"},
	} {
		if got := Tags(title); !slices.Equal(got, want) {
			t.Errorf("Tags(%q) = %q, want %q", title, got, want)
		}
	}
}

func TestPlainTitle(t *testing.T) {
	for title, want := range map[string]string{
		"【連続テレビ小説】ほんまもん（２５）【解】【字】【再】": "【連続テレビ小説】ほんまもん（２５）",
		"【字】ニュース": "ニュース",
		"番組":      "番組",
	} {
		if got := PlainTitle(title); got != want {
			t.Errorf("PlainTitle(%q) = %q, want %q", title, got, want)
		}
	}
}

func TestMatch(t *testing.T) {
	p := model.Program{
		Title:    "偉人の年収　Ｈｏｗ　ｍｕｃｈ？　作家　林芙美子【解】【字】",
		Detail:   "「放浪記」で知られる作家の生涯",
		Extended: []model.ExtItem{{Description: "出演者", Item: "鈴木一郎"}},
	}
	for q, want := range map[string]bool{
		"":           true,
		"how much":   true, // 全角・大文字を区別しない
		"HOW":        true,
		"ほうろうき":      false,
		"放浪記":        true,  // 概要
		"ﾊﾔｼ":        false, // 半角カナは対象外（漢字なので）
		"作家 林芙美子":    true,
		"作家 -林芙美子":   false,
		"作家 -ドラマ":    true,
		"鈴木":         false, // 詳細は ext のときだけ
		`"how much"`: true,
		`"much how"`: false,
		"作家　林芙美子":    true, // 全角スペース
	} {
		if got := Parse(q).Match(p, false); got != want {
			t.Errorf("Match(%q) = %v, want %v", q, got, want)
		}
	}
	if !Parse("鈴木").Match(p, true) {
		t.Error("extended text should match with extended=true")
	}
	// ひらがな・カタカナを区別しない
	k := model.Program{Title: "ひつじのショーン"}
	if !Parse("ヒツジ しょーん").Match(k, false) {
		t.Error("hiragana/katakana folding")
	}
}

func TestEpisode(t *testing.T) {
	base := EpisodeOf("アニメ　忍たま乱太郎「同室の探し物の段」【字】", "乱太郎・きり丸・しんベヱは")
	for _, c := range []struct {
		title, detail string
		want          bool
	}{
		{"アニメ 忍たま乱太郎「同室の探し物の段」【字】【再】", "乱太郎・きり丸・しんベヱは", true},
		{"アニメ　忍たま乱太郎「同室の探し物の段」（再）", "乱太郎・きり丸・しんベヱは", true},
		{"アニメ　忍たま乱太郎「同室の探し物の段」", "", true}, // 概要がなければタイトルだけで判定
		{"アニメ　忍たま乱太郎「同室の探し物の段」", "乱太郎・きり丸・しんベヱは　", true},
		{"アニメ　忍たま乱太郎「最後の授業の段」【字】", "乱太郎・きり丸・しんベヱは", false},
		{"アニメ　忍たま乱太郎「同室の探し物の段」【字】", "別の概要", false}, // 毎回同じタイトルの番組
	} {
		if got := base.Same(EpisodeOf(c.title, c.detail)); got != c.want {
			t.Errorf("Same(%q, %q) = %v, want %v", c.title, c.detail, got, c.want)
		}
	}
	if (Episode{}).Same(Episode{}) {
		t.Error("empty titles are the same episode")
	}
}

func TestEpisodeTitleVariants(t *testing.T) {
	const izakaya = "フランス北西部ブルターニュ地方の港町で、大西洋の豪快な海鮮料理を出す居酒屋を訪ねる。"
	const ninja = "乱太郎・きり丸・しんベヱは、忍術学園で学ぶ忍者のたまご「忍たま」。"
	for _, c := range []struct {
		name         string
		a, ad, b, bd string
		want         bool
	}{
		{"選が付いた再放送",
			"世界入りにくい居酒屋　フランス・ブルターニュ大西洋の豪快海鮮オンパレード！【解】【字】", izakaya,
			"世界入りにくい居酒屋　選フランス・ブルターニュ大西洋の豪快海鮮オンパレード！【解】", izakaya, true},
		{"後ろに語が付いた再放送",
			"居酒屋紀行　フランス・ブルターニュ編", izakaya, "居酒屋紀行　フランス・ブルターニュ編アンコール", izakaya, true},
		{"概要が違えば別の回",
			"世界入りにくい居酒屋　フランス・ブルターニュ", izakaya,
			"世界入りにくい居酒屋　選フランス・ブルターニュ", "別の回の概要で、こちらもそれなりに長い文章です。", false},
		{"概要が短いと判定しない",
			"世界入りにくい居酒屋　フランス・ブルターニュ", "港町の居酒屋",
			"世界入りにくい居酒屋　選フランス・ブルターニュ", "港町の居酒屋", false},
		{"概要が毎回同じでもサブタイトルが違えば別の回",
			"アニメ　忍たま乱太郎「同室の探し物の段」", ninja, "アニメ　忍たま乱太郎「最後の授業の段」", ninja, false},
		{"回の番号が違えば別の回",
			"ドラマ　ほんまもん　＃１", izakaya, "ドラマ　ほんまもん　＃１１", izakaya, false},
		{"番組名が違えば別の回",
			"居酒屋紀行　フランス編", izakaya, "酒場紀行　選フランス編", izakaya, false},
		{"短い語だけの違いでは決めない",
			"あちこちオードリー　予習復習スペシャル", izakaya, "あちこちオードリー　スペシャル", izakaya, false},
	} {
		if got := EpisodeOf(c.a, c.ad).Same(EpisodeOf(c.b, c.bd)); got != c.want {
			t.Errorf("%s: Same = %v, want %v", c.name, got, c.want)
		}
		if got := EpisodeOf(c.b, c.bd).Same(EpisodeOf(c.a, c.ad)); got != c.want {
			t.Errorf("%s (reversed): Same = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestEpisodeDigestIsNotTheEpisode(t *testing.T) {
	const detail = "京都の四季を、美しい映像でめぐる。春の桜から冬の雪景色まで。"
	at := func(title string, min int) Airing {
		start := time.Date(2026, 12, 24, 9, 0, 0, 0, time.Local)
		return ProgramAiring(model.Program{Title: title, Detail: detail, Start: start, End: start.Add(time.Duration(min) * time.Minute)})
	}
	full, mini := at("【字】京の絶景　＃4「京の四季」", 30), at("【字】京の絶景 mini　＃4「京の四季」", 5)
	if full.Episode.Same(mini.Episode) || mini.Episode.Same(full.Episode) {
		t.Error("a 5-minute digest is the same episode as the 30-minute program")
	}
	if !full.Episode.Same(at("【字】京の絶景　選＃4「京の四季」", 29).Episode) {
		t.Error("a rebroadcast of about the same length is not the same episode")
	}
}
