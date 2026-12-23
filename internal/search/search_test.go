package search

import (
	"slices"
	"testing"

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
