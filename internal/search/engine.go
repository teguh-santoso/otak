package search

import (
	"math"
	"sort"

	"otak/internal/format"
)

// BM25 parameters.
const (
	k1     = 1.2
	bParam = 0.75
)

// Field weights: title and tags are the strongest signals, body carries the
// bulk of the text but is weighted down so long bodies do not dominate.
const (
	wTitle   = 3.0
	wBody    = 1.0
	wTags    = 2.0
	wCaption = 2.0
	wOCR     = 1.0
)

// rrfK is the Reciprocal Rank Fusion constant.
const rrfK = 60.0

type doc struct {
	rec *format.Record
	len float64
	tf  map[string]float64
}

// Engine is an in-memory hybrid index. It is not safe for concurrent use;
// callers (the brain) serialise access.
type Engine struct {
	docs     map[string]*doc
	postings map[string]map[string]float64 // term -> docID -> weighted tf
	totalLen float64
	n        int
	vectors  map[string]map[string][]float32 // docID -> embedding key -> unit vector
}

// New returns an empty engine.
func New() *Engine {
	return &Engine{
		docs:     map[string]*doc{},
		postings: map[string]map[string]float64{},
		vectors:  map[string]map[string][]float32{},
	}
}

// Len returns the number of indexed documents.
func (e *Engine) Len() int { return e.n }

// Index adds or replaces a document.
func (e *Engine) Index(rec *format.Record) {
	e.Remove(rec.ID)

	d := &doc{rec: rec, tf: map[string]float64{}}
	add := func(tokens []string, w float64) {
		for _, t := range tokens {
			d.tf[t] += w
			d.len += w
		}
	}
	add(Tokenize(rec.Title), wTitle)
	add(Tokenize(rec.Body), wBody)
	add(tokensOf(rec.Tags, nil), wTags)
	if rec.Caption != "" {
		add(Tokenize(rec.Caption), wCaption)
	}
	if rec.OCR != "" {
		add(Tokenize(rec.OCR), wOCR)
	}

	for term := range d.tf {
		m := e.postings[term]
		if m == nil {
			m = map[string]float64{}
			e.postings[term] = m
		}
		m[rec.ID] = d.tf[term]
	}
	e.docs[rec.ID] = d
	e.n++
	e.totalLen += d.len
}

// Remove drops a document from the index.
func (e *Engine) Remove(id string) {
	d, ok := e.docs[id]
	if !ok {
		return
	}
	for term := range d.tf {
		m := e.postings[term]
		if m == nil {
			continue
		}
		delete(m, id)
		if len(m) == 0 {
			delete(e.postings, term)
		}
	}
	delete(e.docs, id)
	e.n--
	e.totalLen -= d.len
	if e.n <= 0 {
		e.totalLen = 0
	}
	delete(e.vectors, id)
}

// SetVector stores a unit-length embedding under a document.
func (e *Engine) SetVector(id, key string, vec []float32) {
	if _, ok := e.docs[id]; !ok {
		return
	}
	if e.vectors[id] == nil {
		e.vectors[id] = map[string][]float32{}
	}
	e.vectors[id][key] = vec
}

// Query describes one search request.
type Query struct {
	Text      string
	Scope     string
	Type      string
	Tags      []string
	Limit     int
	Vector    []float32 // pre-computed query embedding; nil = lexical only
	VectorKey string
}

// Hit is one ranked result.
type Hit struct {
	Record  *format.Record
	Score   float64
	Lexical float64
	Vector  float64
}

// Search runs BM25 and cosine (when a query vector is supplied) and fuses both
// rankings with Reciprocal Rank Fusion.
func (e *Engine) Search(q Query) []Hit {
	limit := q.Limit
	if limit <= 0 {
		limit = 5
	}
	if limit > 100 {
		limit = 100
	}
	accept := func(rec *format.Record) bool {
		if q.Scope != "" && rec.Scope != q.Scope {
			return false
		}
		if q.Type != "" && rec.Type != q.Type {
			return false
		}
		if len(q.Tags) > 0 && !anyTag(rec.Tags, q.Tags) {
			return false
		}
		return true
	}

	// No text and no vector: behave like a filtered listing (newest first).
	if q.Text == "" && len(q.Vector) == 0 {
		return e.list(accept, limit)
	}

	lex := e.bm25(q.Text, accept)
	var vec []ranked
	if len(q.Vector) > 0 {
		vec = e.cosine(q.Vector, q.VectorKey, accept)
	}

	fused := map[string]float64{}
	for i, r := range lex {
		fused[r.id] += 1 / (rrfK + float64(i) + 1)
	}
	for i, r := range vec {
		fused[r.id] += 1 / (rrfK + float64(i) + 1)
	}

	lexScore := map[string]float64{}
	for _, r := range lex {
		lexScore[r.id] = r.score
	}
	vecScore := map[string]float64{}
	for _, r := range vec {
		vecScore[r.id] = r.score
	}

	type scored struct {
		id    string
		score float64
	}
	all := make([]scored, 0, len(fused))
	for id, s := range fused {
		all = append(all, scored{id, s})
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].score != all[j].score {
			return all[i].score > all[j].score
		}
		return all[i].id < all[j].id
	})
	if len(all) > limit {
		all = all[:limit]
	}

	out := make([]Hit, 0, len(all))
	for _, s := range all {
		d := e.docs[s.id]
		if d == nil {
			continue
		}
		out = append(out, Hit{
			Record:  d.rec,
			Score:   s.score,
			Lexical: lexScore[s.id],
			Vector:  vecScore[s.id],
		})
	}
	return out
}

type ranked struct {
	id    string
	score float64
}

func (e *Engine) list(accept func(*format.Record) bool, limit int) []Hit {
	var recs []*format.Record
	for _, d := range e.docs {
		if accept(d.rec) {
			recs = append(recs, d.rec)
		}
	}
	sort.Slice(recs, func(i, j int) bool {
		if recs[i].Created != recs[j].Created {
			return recs[i].Created > recs[j].Created
		}
		return recs[i].ID < recs[j].ID
	})
	if len(recs) > limit {
		recs = recs[:limit]
	}
	out := make([]Hit, 0, len(recs))
	for _, r := range recs {
		out = append(out, Hit{Record: r})
	}
	return out
}

func (e *Engine) bm25(text string, accept func(*format.Record) bool) []ranked {
	terms := unique(Tokenize(text))
	if len(terms) == 0 || e.n == 0 {
		return nil
	}
	avgdl := e.totalLen / float64(e.n)
	if avgdl == 0 {
		avgdl = 1
	}
	scores := map[string]float64{}
	for _, t := range terms {
		post := e.postings[t]
		if len(post) == 0 {
			continue
		}
		df := float64(len(post))
		idf := math.Log(1 + (float64(e.n)-df+0.5)/(df+0.5))
		for id, tf := range post {
			d := e.docs[id]
			if d == nil || !accept(d.rec) {
				continue
			}
			norm := tf * (k1 + 1)
			denom := tf + k1*(1-bParam+bParam*d.len/avgdl)
			if denom == 0 {
				continue
			}
			scores[id] += idf * norm / denom
		}
	}
	return toRanked(scores)
}

func (e *Engine) cosine(query []float32, key string, accept func(*format.Record) bool) []ranked {
	scores := map[string]float64{}
	for id, byKey := range e.vectors {
		d := e.docs[id]
		if d == nil || !accept(d.rec) {
			continue
		}
		var v []float32
		if key != "" {
			v = byKey[key]
		} else {
			for _, cand := range byKey {
				v = cand
				break
			}
		}
		if len(v) == 0 || len(v) != len(query) {
			continue
		}
		var dot float64
		for i := range v {
			dot += float64(v[i]) * float64(query[i])
		}
		scores[id] = dot
	}
	return toRanked(scores)
}

func toRanked(scores map[string]float64) []ranked {
	out := make([]ranked, 0, len(scores))
	for id, s := range scores {
		out = append(out, ranked{id, s})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].score != out[j].score {
			return out[i].score > out[j].score
		}
		return out[i].id < out[j].id
	})
	return out
}

func unique(in []string) []string {
	seen := map[string]bool{}
	out := in[:0]
	for _, t := range in {
		if seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out
}

func anyTag(have, want []string) bool {
	for _, w := range want {
		for _, h := range have {
			if h == w {
				return true
			}
		}
	}
	return false
}
