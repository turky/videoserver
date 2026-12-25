// Package search implements keyword search over EPG programs.
//
// Keywords match the title and description (and optionally the extended
// description). Matching ignores full-width / half-width, upper / lower case
// and hiragana / katakana differences. Titles carry ARIB symbols such as
// 【字】【再】; they are extracted as tags for filtering.
package search

import (
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"videoserver/internal/model"
)

// TagInfo describes a known ARIB title symbol.
type TagInfo struct {
	Tag   string `json:"tag"`
	Label string `json:"label"`
}

// Known lists the title symbols treated as tags, in display order.
// Other bracketed words in titles (【連続テレビ小説】 etc.) are not tags.
var Known = []TagInfo{
	{"新", "新番組"}, {"終", "最終回"}, {"初", "初回"}, {"再", "再放送"}, {"生", "生放送"},
	{"字", "字幕"}, {"解", "解説放送"}, {"手", "手話"}, {"二", "二か国語"}, {"多", "多重音声"},
	{"吹", "吹替"}, {"映", "映画"}, {"S", "ステレオ"}, {"SS", "サラウンド"}, {"5.1", "5.1ch"},
	{"デ", "データ放送"}, {"双", "双方向"}, {"無", "無料"}, {"無料", "無料"}, {"料", "有料"},
	{"前", "前編"}, {"後", "後編"}, {"N", "ニュース"}, {"天", "天気"}, {"交", "交通"},
	{"HV", "ハイビジョン"}, {"2K", "2K"}, {"4K", "4K"}, {"PG12", "PG12"}, {"R15+", "R15+"},
}

var known = func() map[string]bool {
	m := map[string]bool{}
	for _, t := range Known {
		m[t.Tag] = true
	}
	return m
}()

// Tags returns the known symbols in a title (【字】, [字] or 【Ｓ】 → "字", "S"),
// without duplicates, in title order.
func Tags(title string) []string {
	var out []string
	for _, m := range brackets(title) {
		if t := tagName(m.inner); t != "" && !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}

// PlainTitle removes the known tag symbols from a title.
func PlainTitle(title string) string {
	var b strings.Builder
	last := 0
	for _, m := range brackets(title) {
		if tagName(m.inner) != "" {
			b.WriteString(title[last:m.start])
			last = m.end
		}
	}
	b.WriteString(title[last:])
	return strings.TrimSpace(b.String())
}

type bracket struct {
	start, end int // byte offsets of the whole 【...】
	inner      string
}

func brackets(s string) []bracket {
	var out []bracket
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		var closeRune rune
		switch r {
		case '【':
			closeRune = '】'
		case '[':
			closeRune = ']'
		case '［':
			closeRune = '］'
		}
		if closeRune != 0 {
			if j := strings.IndexRune(s[i+n:], closeRune); j >= 0 && j <= 16 {
				end := i + n + j + utf8.RuneLen(closeRune)
				out = append(out, bracket{start: i, end: end, inner: s[i+n : i+n+j]})
				i = end
				continue
			}
		}
		i += n
	}
	return out
}

func tagName(inner string) string {
	t := width(inner)
	if t == "R-15" || t == "R15" {
		t = "R15+"
	}
	if known[t] {
		return t
	}
	return ""
}

// width folds full-width ASCII to half-width (Ｓ → S, ５．１ → 5.1).
func width(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 0xFF01 && r <= 0xFF5E:
			return r - 0xFEE0
		case r == 0x3000:
			return ' '
		}
		return r
	}, s)
}

// Fold normalizes text for matching: full-width ASCII → half-width,
// lower case, hiragana → katakana, and wave dashes / long marks unified.
func Fold(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 0xFF01 && r <= 0xFF5E:
			r -= 0xFEE0
		case r == 0x3000:
			return ' '
		case r >= 0x3041 && r <= 0x3096: // ぁ..ゖ → ァ..ヶ
			return r + 0x60
		case r == '〜' || r == '～':
			return '~'
		case r == '－' || r == '−' || r == '‐' || r == '–' || r == '—':
			return '-'
		}
		return unicode.ToLower(r)
	}, s)
}

// Query is a parsed keyword query.
type Query struct {
	Include []string // all must match (folded)
	Exclude []string // none may match (folded)
}

// Parse splits a query on spaces. "-word" excludes; "two words" in double
// quotes is one term.
func Parse(q string) Query {
	var out Query
	for _, t := range splitTerms(q) {
		neg := false
		if strings.HasPrefix(t, "-") && len(t) > 1 {
			neg, t = true, t[1:]
		}
		t = strings.Trim(t, `"`)
		if t = Fold(strings.TrimSpace(t)); t == "" {
			continue
		}
		if neg {
			out.Exclude = append(out.Exclude, t)
		} else {
			out.Include = append(out.Include, t)
		}
	}
	return out
}

func splitTerms(q string) []string {
	q = strings.ReplaceAll(q, "　", " ")
	q = strings.ReplaceAll(q, "＂", `"`)
	q = strings.ReplaceAll(q, "－", "-")
	var out []string
	var cur strings.Builder
	quoted := false
	for _, r := range q {
		switch {
		case r == '"':
			quoted = !quoted
			cur.WriteRune(r)
		case r == ' ' && !quoted:
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// Empty reports whether the query has no terms.
func (q Query) Empty() bool { return len(q.Include) == 0 && len(q.Exclude) == 0 }

// Match reports whether the program text matches the query.
func (q Query) Match(p model.Program, extended bool) bool {
	if q.Empty() {
		return true
	}
	text := Fold(Text(p, extended))
	for _, t := range q.Include {
		if !strings.Contains(text, t) {
			return false
		}
	}
	for _, t := range q.Exclude {
		if strings.Contains(text, t) {
			return false
		}
	}
	return true
}

// Text is the searchable text of a program.
func Text(p model.Program, extended bool) string {
	var b strings.Builder
	b.WriteString(p.Title)
	b.WriteByte('\n')
	b.WriteString(p.Detail)
	if extended {
		for _, e := range p.Extended {
			b.WriteByte('\n')
			b.WriteString(e.Description)
			b.WriteByte('\n')
			b.WriteString(e.Item)
		}
	}
	return b.String()
}

// Genres returns the distinct large genre names of a program.
func Genres(p model.Program) []string {
	var out []string
	for _, c := range p.Categories {
		if c.Large != "" && !slices.Contains(out, c.Large) {
			out = append(out, c.Large)
		}
	}
	if len(out) == 0 && p.Genre != "" {
		out = append(out, p.Genre)
	}
	return out
}

// Condition is a full search condition: keywords, title tags (all must be
// present) and a large genre. The program search and keyword rules use it.
type Condition struct {
	Query    Query
	Tags     []string
	Genre    string
	Extended bool // keywords also match the extended description
}

// Specific reports whether the condition narrows the programs down at all:
// a keyword to include, a tag or a genre. (Only excluding words would
// match nearly every program.)
func (c Condition) Specific() bool {
	return len(c.Query.Include) > 0 || len(c.Tags) > 0 || c.Genre != ""
}

// Match reports whether a program satisfies every part of the condition.
func (c Condition) Match(p model.Program) bool {
	if !c.Query.Match(p, c.Extended) {
		return false
	}
	if len(c.Tags) > 0 {
		pt := Tags(p.Title)
		for _, t := range c.Tags {
			if !slices.Contains(pt, t) {
				return false
			}
		}
	}
	return c.Genre == "" || slices.Contains(Genres(p), c.Genre)
}

// RuleCondition is the condition of a keyword rule.
func RuleCondition(k model.KeywordRule) Condition {
	return Condition{Query: Parse(k.Keyword), Tags: k.Tags, Genre: k.Genre, Extended: k.Extended}
}

// Episode identifies one episode for skipping rebroadcasts. Text is
// folded (Fold) and tag symbols and rebroadcast marks are removed.
type Episode struct {
	Title  string // whole title without spaces
	Series string // title up to the first space (the program name)
	Rest   string // the rest of the title without spaces (subtitle, episode)
	Detail string // description without spaces
	// Duration of the airing (0 = unknown). Set by ProgramAiring /
	// ReservationAiring; a digest ("mini") of an episode is not the episode.
	Duration time.Duration
}

// minLooseDetail is the description length (runes) needed to match
// episodes whose titles are written differently (Episode.Same).
const minLooseDetail = 20

// EpisodeOf returns the episode key of a program title and description.
func EpisodeOf(title, detail string) Episode {
	t := Fold(PlainTitle(title))
	for _, m := range []string{"(再放送)", "<再放送>", "【再放送】", "(再)", "<再>", "〈再〉", "《再》"} {
		t = strings.ReplaceAll(t, m, "")
	}
	e := Episode{Title: noSpace(t), Detail: noSpace(Fold(detail))}
	if f := strings.Fields(t); len(f) > 0 {
		e.Series, e.Rest = f[0], strings.Join(f[1:], "")
	}
	return e
}

func noSpace(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}

// Same reports whether two airings are the same episode:
//
//   - the titles are equal and so are the descriptions, unless one of them
//     has none (series such as the news keep the same title every day but
//     change the description); or
//   - the titles are written slightly differently ("番組名　選フランス…" for a
//     rebroadcast of "番組名　フランス…"): the program name is the same, one
//     subtitle is the other with words added in front (or, without digits,
//     after), both have the same description of at least minLooseDetail
//     characters, and the airings are about as long (a short digest such as
//     "番組名 mini" is not the episode). Series that describe every episode
//     with the same text still differ by subtitle, so they are not mixed up.
func (e Episode) Same(o Episode) bool {
	if e.Title == "" {
		return false
	}
	if e.Title == o.Title {
		return e.Detail == "" || o.Detail == "" || e.Detail == o.Detail
	}
	return e.Series == o.Series && e.Detail == o.Detail && utf8.RuneCountInString(e.Detail) >= minLooseDetail &&
		similarLength(e.Duration, o.Duration) && subtitleVariant(e.Rest, o.Rest)
}

// similarLength reports whether the shorter airing is at least 80% of the
// longer one (true when either length is unknown).
func similarLength(a, b time.Duration) bool {
	if a <= 0 || b <= 0 {
		return true
	}
	return min(a, b)*5 >= max(a, b)*4
}

// subtitleVariant reports whether one subtitle is the other with words
// added in front ("選フランス" / "フランス"), or added after without digits
// (so "#11" is not a variant of "#1").
func subtitleVariant(a, b string) bool {
	if utf8.RuneCountInString(a) < utf8.RuneCountInString(b) {
		a, b = b, a
	}
	if utf8.RuneCountInString(b) < 6 { // 「スペシャル」のような短い語だけでは決めない
		return false
	}
	if strings.HasSuffix(a, b) {
		return true
	}
	if extra, ok := strings.CutPrefix(a, b); ok {
		return !strings.ContainsFunc(extra, unicode.IsDigit)
	}
	return false
}

// Airing is one broadcast of an episode, for the rebroadcast check.
type Airing struct {
	Episode Episode
	Key     model.ProgramKey
	Start   time.Time
	// Status is the reservation's status when the airing comes from a
	// reservation ("" for a program).
	Status model.ReservationStatus
}

// ProgramAiring is the airing of a program.
func ProgramAiring(p model.Program) Airing {
	e := EpisodeOf(p.Title, p.Detail)
	e.Duration = p.End.Sub(p.Start)
	return Airing{Episode: e, Key: p.ProgramKey, Start: p.Start}
}

// ReservationAiring is the airing a reservation records.
func ReservationAiring(r model.Reservation) Airing {
	e := EpisodeOf(r.Title, r.Detail)
	e.Duration = r.End.Sub(r.Start)
	return Airing{Episode: e, Key: r.ProgramKey, Start: r.Start, Status: r.Status}
}

// Airings indexes airings by program name (Episode.Series).
type Airings map[string][]Airing

// Add records an airing.
func (as *Airings) Add(a Airing) {
	if *as == nil {
		*as = Airings{}
	}
	(*as)[a.Episode.Series] = append((*as)[a.Episode.Series], a)
}

// Earlier returns the earliest other airing of the same episode that
// starts no later than a.
func (as Airings) Earlier(a Airing) (Airing, bool) {
	var best Airing
	found := false
	for _, o := range as[a.Episode.Series] {
		if o.Key != a.Key && !o.Start.After(a.Start) && o.Episode.Same(a.Episode) && (!found || o.Start.Before(best.Start)) {
			best, found = o, true
		}
	}
	return best, found
}

// Has reports whether an earlier airing of the same episode exists.
func (as Airings) Has(a Airing) bool {
	_, ok := as.Earlier(a)
	return ok
}
