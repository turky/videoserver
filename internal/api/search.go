package api

import (
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"videoserver/internal/config"
	"videoserver/internal/db"
	"videoserver/internal/model"
	"videoserver/internal/search"
)

const maxSearchResults = 500

type searchResult struct {
	programSummary
	PlainTitle  string               `json:"plain_title"`
	Detail      string               `json:"detail"`
	Tags        []string             `json:"tags"`
	Genres      []string             `json:"genres"`
	Type        config.BroadcastType `json:"type"`
	ChannelName string               `json:"channel_name"`
	// RebroadcastOf is set (with dup=1) when the same episode airs earlier
	// or was already reserved or recorded: a keyword rule that skips
	// duplicates does not reserve this program.
	RebroadcastOf *rebroadcastRef `json:"rebroadcast_of"`
}

// rebroadcastRef is the earlier airing of the same episode.
type rebroadcastRef struct {
	Start       time.Time `json:"start"`
	ChannelName string    `json:"channel_name"`
	// Status of its reservation ("" = not reserved, an earlier airing in the results)
	Status model.ReservationStatus `json:"status"`
}

type facet struct {
	Value string `json:"value"`
	Label string `json:"label,omitempty"`
	Count int    `json:"count"`
}

// searchPrograms: GET /api/search?q=&tags=字,再&genre=&type=GR&ext=1&dup=1
//
// With dup=1 each result tells whether it is a rebroadcast, the same way
// keyword rules that skip duplicates decide (see recorder.ApplyRules).
//
// Searches programs that have not ended yet. Results are ordered by start
// time. The tag / genre facets are counted over the programs matching the
// other conditions, so the UI can show how many each choice would leave.
func (s *Server) searchPrograms(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	bt := config.BroadcastType(q.Get("type"))
	if bt != "" && !bt.Valid() {
		writeError(w, http.StatusBadRequest, "invalid type")
		return
	}
	query := search.Parse(q.Get("q"))
	ext := q.Get("ext") == "1"
	var tags []string
	for _, t := range strings.Split(q.Get("tags"), ",") {
		if t = strings.TrimSpace(t); t != "" {
			tags = append(tags, t)
		}
	}
	genre := q.Get("genre")

	ctx := r.Context()
	chs, err := s.DB.ListChannels(ctx, bt, true)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	byKey := map[model.ServiceKey]model.Channel{}
	keys := make([]model.ServiceKey, len(chs))
	for i, c := range chs {
		keys[i] = c.Key()
		byKey[c.Key()] = c
	}
	from := s.now()
	to := from.Add(maxGuideRange)
	var ps []model.Program
	if len(keys) > 0 {
		if ps, err = s.DB.ListPrograms(ctx, db.ProgramFilter{From: from, To: to, Services: keys}); err != nil {
			s.internalError(w, r, err)
			return
		}
	}

	tagCount := map[string]int{}
	genreCount := map[string]int{}
	var hits []model.Program
	for _, p := range ps {
		if !query.Match(p, ext) {
			continue
		}
		pt, pg := search.Tags(p.Title), search.Genres(p)
		okTags := true
		for _, t := range tags {
			if !slices.Contains(pt, t) {
				okTags = false
				break
			}
		}
		okGenre := genre == "" || slices.Contains(pg, genre)
		// 絞り込みの候補の件数: それぞれ自分以外の条件で数える
		if okGenre {
			for _, t := range pt {
				tagCount[t]++
			}
		}
		if okTags {
			for _, g := range pg {
				genreCount[g]++
			}
		}
		if okTags && okGenre {
			hits = append(hits, p)
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].Start.Before(hits[j].Start) })
	var rebroadcasts map[model.ProgramKey]*rebroadcastRef
	if q.Get("dup") == "1" {
		if rebroadcasts, err = s.rebroadcasts(r, hits); err != nil {
			s.internalError(w, r, err)
			return
		}
	}
	total := len(hits)
	if len(hits) > maxSearchResults {
		hits = hits[:maxSearchResults]
	}

	refs, err := s.activeReservations(r, from, to)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := make([]searchResult, len(hits))
	for i, p := range hits {
		ch := byKey[model.ServiceKey{NetworkID: p.NetworkID, ServiceID: p.ServiceID}]
		out[i] = searchResult{
			programSummary: programSummary{
				ProgramKey: p.ProgramKey, Start: p.Start, End: p.End, Title: p.Title, Genre: p.Genre,
				Reservation: refs[p.ProgramKey],
			},
			PlainTitle: search.PlainTitle(p.Title), Detail: p.Detail,
			Tags: nonNil(search.Tags(p.Title)), Genres: nonNil(search.Genres(p)),
			Type: ch.Type, ChannelName: ch.Name, RebroadcastOf: rebroadcasts[p.ProgramKey],
		}
	}

	// タグは決まった順、選択中のものは 0 件でも出す
	var tagFacets []facet
	for _, k := range search.Known {
		if tagCount[k.Tag] > 0 || slices.Contains(tags, k.Tag) {
			tagFacets = append(tagFacets, facet{Value: k.Tag, Label: k.Label, Count: tagCount[k.Tag]})
		}
	}
	var genreFacets []facet
	for g, n := range genreCount {
		genreFacets = append(genreFacets, facet{Value: g, Count: n})
	}
	if genre != "" && genreCount[genre] == 0 {
		genreFacets = append(genreFacets, facet{Value: genre})
	}
	sort.Slice(genreFacets, func(i, j int) bool {
		if genreFacets[i].Count != genreFacets[j].Count {
			return genreFacets[i].Count > genreFacets[j].Count
		}
		return genreFacets[i].Value < genreFacets[j].Value
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"programs": out, "total": total, "limit": maxSearchResults,
		"tags": nonNil(tagFacets), "genres": nonNil(genreFacets),
	})
}

// rebroadcasts finds, among programs sorted by start, those whose episode
// has an earlier airing: a reservation that gets recorded (scheduled,
// recording, done) or an earlier program in the list.
func (s *Server) rebroadcasts(r *http.Request, ps []model.Program) (map[model.ProgramKey]*rebroadcastRef, error) {
	all, err := s.DB.ListReservations(r.Context(), db.ReservationFilter{})
	if err != nil {
		return nil, err
	}
	names, err := s.channelNames(r)
	if err != nil {
		return nil, err
	}
	var prior, accepted search.Airings
	gets := map[model.ProgramKey]bool{}
	reserved := map[model.ProgramKey]bool{}
	for _, res := range all {
		reserved[res.ProgramKey] = true
		if res.Status.Gets() {
			gets[res.ProgramKey] = true
			prior.Add(search.ReservationAiring(res))
		}
	}
	out := map[model.ProgramKey]*rebroadcastRef{}
	for _, p := range ps {
		a := search.ProgramAiring(p)
		e, ok := prior.Earlier(a)
		if e2, ok2 := accepted.Earlier(a); ok2 && (!ok || e2.Start.Before(e.Start)) {
			e, ok = e2, true
		}
		if ok {
			out[p.ProgramKey] = &rebroadcastRef{Start: e.Start, Status: e.Status,
				ChannelName: names[model.ServiceKey{NetworkID: e.Key.NetworkID, ServiceID: e.Key.ServiceID}]}
			continue
		}
		// 取り消した・失敗した番組は「録った」に数えない
		if !reserved[p.ProgramKey] || gets[p.ProgramKey] {
			accepted.Add(a)
		}
	}
	return out, nil
}
