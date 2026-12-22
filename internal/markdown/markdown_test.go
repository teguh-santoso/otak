package markdown

import (
	"strings"
	"testing"
)

func TestParseObsidianMarkdown(t *testing.T) {
	raw := `---
title: Arsitektur Otak
tags: [golang, pkm]
summary: Ringkasan singkat arsitektur v2.
---
# Arsitektur Otak

Lihat [[Desain Sync|sync]] dan ![[diagram.png]].
Ini juga punya #ai_memory inline.

## Tugas
- [ ] Selesaikan hub
- [x] Bangun SQLite store

## Detail Teknis
Paragraf teknis untuk pengujian chunking.
`
	p := Parse(raw, "fallback")
	if p.Title != "Arsitektur Otak" {
		t.Fatalf("title=%q", p.Title)
	}
	if len(p.Tags) < 3 {
		t.Fatalf("expected >=3 tags, got %v", p.Tags)
	}
	if len(p.Links) != 2 || !p.Links[1].Embed {
		t.Fatalf("unexpected links: %+v", p.Links)
	}
	if len(p.Tasks) != 2 || p.Tasks[0].Done || !p.Tasks[1].Done {
		t.Fatalf("unexpected tasks: %+v", p.Tasks)
	}
	if len(p.Outline) < 3 || len(p.Chunks) < 2 {
		t.Fatalf("unexpected outline/chunks: %d / %d", len(p.Outline), len(p.Chunks))
	}
	if p.Summary != "Ringkasan singkat arsitektur v2." {
		t.Fatalf("summary=%q", p.Summary)
	}
}

func TestMerge3Way(t *testing.T) {
	base := "baris 1\nbaris 2\nbaris 3\nbaris 4"
	local := "baris 1 ubah\nbaris 2\nbaris 3\nbaris 4"
	remote := "baris 1\nbaris 2\nbaris 3\nbaris 4 ubah"

	clean := Merge3Way(base, local, remote)
	if clean.Conflict {
		t.Fatalf("expected clean merge, got conflict: %s", clean.Content)
	}
	if !strings.Contains(clean.Content, "baris 1 ubah") || !strings.Contains(clean.Content, "baris 4 ubah") {
		t.Fatalf("missing edits in clean merge: %s", clean.Content)
	}

	conf := Merge3Way(base, "baris 1 lokal\nbaris 2\nbaris 3\nbaris 4", "baris 1 remote\nbaris 2\nbaris 3\nbaris 4")
	if !conf.Conflict || !strings.Contains(conf.Content, "<<<<<<< local") {
		t.Fatalf("expected conflict markers: %+v", conf)
	}
}
