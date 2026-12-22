package search

import (
	"math"
	"sort"
	"strings"
	"time"

	"otak/internal/store"
)

const rrfK = 60.0

// Query describes a hybrid search request across both atoms and note chunks.
type Query struct {
	Text          string
	Workspace     string
	Scope         string
	Kind          string // single kind filter
	OnlyAtoms     bool
	OnlyNotes     bool
	OnlyArtifacts bool
	Tags          []string
	Entity        string
	Limit         int
	Vector        []float32
	VectorKey     string
	DeviceID      string // local device ID for gentle device-scope boost
	Now           int64
}

// Hit is one ranked search result (either an atom or a note with best section).
type Hit struct {
	Item        *store.Item
	Score       float64
	Lexical     float64
	Vector      float64
	BestSection string // heading path for notes
	Snippet     string // best matching excerpt
}

// Result contains ranked hits plus optional spelling/tag suggestions when hits are sparse.
type Result struct {
	Hits        []Hit
	Suggestions []string
	Notes       []string
}

// Search executes hybrid retrieval backed by the Store's SQLite FTS5 index,
// fuzzy typo fallback, multi-vector cosine similarity, RRF fusion, and
// small-model friendly scoring boosts (recency decay, importance, pinned, graph).
func Search(s *store.Store, q Query) Result {
	limit := q.Limit
	if limit <= 0 {
		limit = 5
	}
	if limit > 100 {
		limit = 100
	}
	now := q.Now
	if now == 0 {
		now = time.Now().Unix()
	}

	normWS := ""
	if q.Workspace != "" {
		normWS = store.NormalizeWorkspaceSlug(q.Workspace)
	}
	accept := func(it *store.Item) bool {
		if it == nil || it.Status == "deleted" || it.DeletedAt > 0 {
			return false
		}
		if normWS != "" && it.Workspace != normWS {
			return false
		}
		if q.OnlyAtoms && !store.IsAtomKind(it.Kind) {
			return false
		}
		if q.OnlyNotes && !store.IsNoteKind(it.Kind) {
			return false
		}
		if q.OnlyArtifacts && !store.IsArtifactKind(it.Kind) {
			return false
		}
		if q.Kind != "" && it.Kind != q.Kind {
			return false
		}
		if q.Scope != "" && it.Scope != q.Scope {
			return false
		}
		if q.Entity != "" && !strings.EqualFold(it.Entity, q.Entity) {
			return false
		}
		if len(q.Tags) > 0 && !anyTag(it.Tags, q.Tags) {
			return false
		}
		return true
	}

	// Empty query: filtered listing ordered by importance/recency.
	if strings.TrimSpace(q.Text) == "" && len(q.Vector) == 0 {
		items := s.ListItems(store.ListFilter{
			OnlyAtoms:     q.OnlyAtoms,
			OnlyNotes:     q.OnlyNotes,
			OnlyArtifacts: q.OnlyArtifacts,
			Workspace:     normWS,
			Scope:         q.Scope,
			Entity:        q.Entity,
			Limit:         limit * 3,
			OrderBy:       "importance",
		})
		var hits []Hit
		for _, it := range items {
			if !accept(it) {
				continue
			}
			hits = append(hits, Hit{Item: it, Snippet: snippetFor(it)})
			if len(hits) >= limit {
				break
			}
		}
		return Result{Hits: hits}
	}

	tokens := unique(Tokenize(q.Text))
	// 1. Lexical ranking: strict FTS5 prefix -> relaxed FTS5 OR -> stem/fuzzy fallback.
	lexScores := map[string]float64{}
	bestChunk := map[string]store.FTSHit{}

	if len(tokens) > 0 {
		// Exact / prefix AND query first for high precision.
		strictQ := buildFTSQuery(tokens, "AND", true)
		addFTS(s.SearchItemsFTS(strictQ, 50), s.SearchChunksFTS(strictQ, 50), 1.5, lexScores, bestChunk)

		// Relaxed OR query with stemmed prefixes.
		var expanded []string
		for _, t := range tokens {
			expanded = append(expanded, t)
			if st := Stem(t); st != t && len(st) >= 3 {
				expanded = append(expanded, st)
			}
		}
		expanded = unique(expanded)
		orQ := buildFTSQuery(expanded, "OR", true)
		addFTS(s.SearchItemsFTS(orQ, 60), s.SearchChunksFTS(orQ, 60), 1.0, lexScores, bestChunk)
	}

	// Cache candidate items & run lightweight stem/fuzzy check if recall is low.
	allItems := s.ListItems(store.ListFilter{Limit: 5000})
	itemByID := make(map[string]*store.Item, len(allItems))
	for _, it := range allItems {
		itemByID[it.ID] = it
	}

	if len(lexScores) < limit && len(tokens) > 0 {
		runFuzzyFallback(allItems, tokens, accept, lexScores)
	}

	// Convert lexical scores to ranked list.
	lexRanked := filterAndRank(lexScores, itemByID, accept)

	// 2. Vector ranking (when query embedding supplied).
	vecScores := map[string]float64{}
	if len(q.Vector) > 0 {
		vecs := s.AllVectors(q.VectorKey)
		for _, sv := range vecs {
			it := itemByID[sv.OwnerID]
			if !accept(it) {
				continue
			}
			sim := dot(q.Vector, sv.Vec)
			if sim > vecScores[sv.OwnerID] {
				vecScores[sv.OwnerID] = sim
			}
		}
	}
	vecRanked := filterAndRank(vecScores, itemByID, accept)

	// 3. Fuse rankings with RRF + domain boosts.
	fused := map[string]float64{}
	for i, r := range lexRanked {
		fused[r.id] += 1.0 / (rrfK + float64(i) + 1)
	}
	for i, r := range vecRanked {
		fused[r.id] += 1.0 / (rrfK + float64(i) + 1)
	}

	var suggestions []string
	var notes []string
	if len(fused) == 0 && len(tokens) > 0 {
		suggestions = suggestTagsAndTitles(s, allItems, tokens)
		if len(suggestions) > 0 {
			notes = append(notes, "0 hasil. Mungkin maksud: "+strings.Join(suggestions, ", "))
		}
		return Result{Suggestions: suggestions, Notes: notes}
	}

	type scored struct {
		id    string
		score float64
	}
	outList := make([]scored, 0, len(fused))
	for id, base := range fused {
		it := itemByID[id]
		if it == nil {
			continue
		}
		mult := scoreMultiplier(it, tokens, q.DeviceID, now)
		outList = append(outList, scored{id: id, score: base * mult})
	}
	sort.Slice(outList, func(i, j int) bool {
		if outList[i].score != outList[j].score {
			return outList[i].score > outList[j].score
		}
		return outList[i].id < outList[j].id
	})
	if len(outList) > limit {
		outList = outList[:limit]
	}

	hits := make([]Hit, 0, len(outList))
	for _, sc := range outList {
		it := itemByID[sc.id]
		ch := bestChunk[sc.id]
		snip := ch.Snippet
		if snip == "" {
			snip = snippetFor(it)
		}
		hits = append(hits, Hit{
			Item:        it,
			Score:       sc.score,
			Lexical:     lexScores[sc.id],
			Vector:      vecScores[sc.id],
			BestSection: ch.HeadingPath,
			Snippet:     snip,
		})
	}
	return Result{Hits: hits, Notes: notes}
}

func addFTS(items, chunks []store.FTSHit, weight float64, scores map[string]float64, bestChunk map[string]store.FTSHit) {
	for _, h := range items {
		// SQLite bm25() returns negative numbers where more negative = better.
		s := (-h.Rank + 0.01) * weight
		if s < 0.01 {
			s = 0.01 * weight
		}
		if s > scores[h.ItemID] {
			scores[h.ItemID] = s
		}
	}
	for _, h := range chunks {
		s := (-h.Rank + 0.01) * weight * 0.9
		if s < 0.01 {
			s = 0.01 * weight * 0.9
		}
		if s > scores[h.ItemID] {
			scores[h.ItemID] = s
		}
		if _, exists := bestChunk[h.ItemID]; !exists {
			bestChunk[h.ItemID] = h
		}
	}
}

func runFuzzyFallback(items []*store.Item, queryTokens []string, accept func(*store.Item) bool, scores map[string]float64) {
	for _, it := range items {
		if !accept(it) || scores[it.ID] > 0 {
			continue
		}
		docTokens := Tokenize(it.Title + " " + strings.Join(it.Tags, " ") + " " + it.Entity + " " + it.Summary + " " + it.Body)
		docSet := make(map[string]bool, len(docTokens))
		for _, dt := range docTokens {
			docSet[dt] = true
			docSet[Stem(dt)] = true
		}
		matched := 0.0
		for _, qt := range queryTokens {
			qStem := Stem(qt)
			if docSet[qt] || docSet[qStem] {
				matched += 1.0
				continue
			}
			// Allow 1-edit typo on terms >= 4 chars.
			if len(qt) >= 4 {
				for dt := range docSet {
					if len(dt) >= 4 && DamerauLevenshtein(qt, dt) <= 1 {
						matched += 0.7
						break
					}
				}
			}
		}
		if matched > 0 {
			scores[it.ID] = matched * 0.5
		}
	}
}

func scoreMultiplier(it *store.Item, tokens []string, localDevice string, now int64) float64 {
	mult := 1.0
	if it.Pinned {
		mult *= 1.30
	}
	if it.Importance >= 3 {
		mult *= 1.20
	} else if it.Importance == 2 {
		mult *= 1.08
	}
	// Exact title/tag/entity hit bonus.
	lowerTitle := strings.ToLower(it.Title)
	for _, t := range tokens {
		if strings.Contains(lowerTitle, t) {
			mult *= 1.12
			break
		}
	}
	if it.Entity != "" {
		le := strings.ToLower(it.Entity)
		for _, t := range tokens {
			if strings.Contains(le, t) {
				mult *= 1.15
				break
			}
		}
	}
	// Keep other devices' private scope quiet unless explicitly queried.
	if strings.HasPrefix(it.Scope, "device:") && localDevice != "" && it.Scope != "device:"+localDevice {
		mult *= 0.80
	}
	// Gentle type-aware recency decay.
	ageDays := float64(now-it.UpdatedAt) / 86400.0
	if ageDays > 0 {
		switch it.Kind {
		case store.KindDecision, store.KindPreferensi, store.KindSkill:
			mult *= 1.0 - math.Min(0.08, ageDays/3650.0) // very slow decay
		case store.KindEpisode, store.KindDaily, store.KindJournal:
			mult *= 1.0 / (1.0 + ageDays/180.0) // stronger recency preference
		default:
			mult *= 1.0 / (1.0 + ageDays/730.0)
		}
	}
	// Small boost for frequently useful records.
	if it.HitCount > 0 {
		mult *= 1.0 + math.Min(0.15, math.Log1p(float64(it.HitCount))*0.04)
	}
	return mult
}

func suggestTagsAndTitles(s *store.Store, items []*store.Item, tokens []string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(cand string) {
		cand = strings.TrimSpace(cand)
		if cand == "" || seen[strings.ToLower(cand)] || len(out) >= 5 {
			return
		}
		seen[strings.ToLower(cand)] = true
		out = append(out, cand)
	}
	for _, tc := range s.ListTags() {
		for _, qt := range tokens {
			if len(qt) >= 3 && (strings.Contains(tc.Tag, qt) || DamerauLevenshtein(qt, tc.Tag) <= 2) {
				add("#" + tc.Tag)
			}
		}
	}
	for _, it := range items {
		for _, wt := range Tokenize(it.Title) {
			for _, qt := range tokens {
				if len(qt) >= 4 && DamerauLevenshtein(qt, wt) <= 2 {
					add(it.Title)
					break
				}
			}
		}
	}
	return out
}

func buildFTSQuery(tokens []string, op string, prefix bool) string {
	var parts []string
	for _, t := range tokens {
		clean := strings.Map(func(r rune) rune {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
				return r
			}
			return -1
		}, strings.ToLower(t))
		if len(clean) < 2 {
			continue
		}
		if prefix && len(clean) >= 3 {
			parts = append(parts, `"`+clean+`"*`)
		} else {
			parts = append(parts, `"`+clean+`"`)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, " "+op+" ")
}

type ranked struct {
	id    string
	score float64
}

func filterAndRank(scores map[string]float64, byID map[string]*store.Item, accept func(*store.Item) bool) []ranked {
	out := make([]ranked, 0, len(scores))
	for id, s := range scores {
		if accept(byID[id]) {
			out = append(out, ranked{id: id, score: s})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].score != out[j].score {
			return out[i].score > out[j].score
		}
		return out[i].id < out[j].id
	})
	return out
}

func snippetFor(it *store.Item) string {
	if store.IsNoteKind(it.Kind) && it.Summary != "" {
		return it.Summary
	}
	s := strings.ReplaceAll(it.Body, "\n", " ")
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) > 180 {
		return string(r[:179]) + "…"
	}
	return s
}

func dot(a, b []float32) float64 {
	if len(a) != len(b) || len(a) == 0 {
		return 0
	}
	var sum float64
	for i := range a {
		sum += float64(a[i]) * float64(b[i])
	}
	return sum
}

func unique(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, t := range in {
		if !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	return out
}

func anyTag(have, want []string) bool {
	for _, w := range want {
		lw := strings.ToLower(w)
		for _, h := range have {
			if strings.ToLower(h) == lw {
				return true
			}
		}
	}
	return false
}
