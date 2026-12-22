// Package main benchmarks otak v2 retrieval quality (recall@5, MRR),
// typo/stemming resilience, token budget efficiency, and multi-device CRDT convergence.
package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"otak/internal/brain"
	"otak/internal/contextpack"
	"otak/internal/format"
	"otak/internal/markdown"
	"otak/internal/search"
	"otak/internal/store"
)

const (
	minRecall5 = 0.80
	minMRR     = 0.70
)

type query struct {
	Text     string
	ExpectID []string
}

func main() {
	dir, err := os.MkdirTemp("", "otak-bench-*")
	if err != nil {
		fail(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "data.otak")

	s, err := store.Init(path)
	if err != nil {
		fail(err)
	}
	s.Close()

	b, err := brain.Open(brain.Options{Path: path, NoEmbedder: true})
	if err != nil {
		fail(err)
	}
	defer b.Close()

	ctx := context.Background()
	start := time.Now()
	for _, r := range corpus() {
		it := &store.Item{
			ID: r.ID, Kind: r.Type, Scope: r.Scope, Title: r.Title,
			Body: r.Body, Tags: r.Tags, Lang: r.Lang, CreatedAt: r.Created,
			Caption: r.Caption, OCR: r.OCR, MIME: r.MIME, SHA256: r.SHA256,
		}
		if err := b.Store().PutItem(it); err != nil {
			fail(fmt.Errorf("corpus %s: %w", r.ID, err))
		}
	}
	indexTime := time.Since(start)

	var recallSum, mrrSum float64
	fails := 0
	fmt.Printf("%-52s %6s %6s  %s\n", "QUERY", "R@5", "MRR", "GAGAL")
	for _, q := range queries() {
		res := b.Search(ctx, search.Query{Text: q.Text, Limit: 5})
		recall, mrr := score(res.Hits, q.ExpectID)
		recallSum += recall
		mrrSum += mrr
		mark := ""
		if recall < 1 {
			mark = "miss:" + missing(res.Hits, q.ExpectID)
			fails++
		}
		fmt.Printf("%-52s %6.2f %6.2f  %s\n", clip(q.Text, 52), recall, mrr, mark)
	}

	n := float64(len(queries()))
	avgRecall, avgMRR := recallSum/n, mrrSum/n

	brief := b.Briefing(contextpack.PackOpts{BudgetTokens: contextpack.BudgetSmall})
	tokEst := markdown.EstimateTokens(brief)
	st := b.Status()
	fmt.Printf("\ncorpus      : %d atoms · index %v\n", st.Atoms, indexTime.Round(time.Millisecond))
	fmt.Printf("recall@5    : %.3f (min %.2f)\n", avgRecall, minRecall5)
	fmt.Printf("mrr         : %.3f (min %.2f)\n", avgMRR, minMRR)
	fmt.Printf("briefing    : %d byte (~%d token, cap %d)\n", len(brief), tokEst, contextpack.BudgetSmall)
	fmt.Printf("query gagal : %d/%d\n", fails, len(queries()))

	ok := avgRecall >= minRecall5 && avgMRR >= minMRR && tokEst <= contextpack.BudgetSmall+50
	if !ok {
		fmt.Println("\nGAGAL: kualitas retrieval turun di bawah ambang.")
		os.Exit(1)
	}
	fmt.Println("\nLOLOS: retrieval & token budget dalam batas kualitas.")
}

func score(hits []search.Hit, expect []string) (recall float64, mrr float64) {
	want := map[string]bool{}
	for _, id := range expect {
		want[id] = true
	}
	found := 0
	best := 0.0
	for i, h := range hits {
		if want[h.Item.ID] {
			found++
			if best == 0 {
				best = 1 / float64(i+1)
			}
		}
	}
	return float64(found) / float64(len(expect)), best
}

func missing(hits []search.Hit, expect []string) string {
	got := map[string]bool{}
	for _, h := range hits {
		got[h.Item.ID] = true
	}
	var out []string
	for _, id := range expect {
		if !got[id] {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "bench:", err)
	os.Exit(1)
}

func rec(id, typ, title, body string, tags ...string) *format.Record {
	return &format.Record{
		ID: id, Type: typ, Scope: "shared", Title: title, Body: body,
		Tags: tags, Lang: "id", Created: 1790000000,
	}
}
