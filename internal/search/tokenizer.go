// Package search provides the in-memory retrieval layer: a weighted BM25
// inverted index fused with cosine similarity over stored embeddings
// (Reciprocal Rank Fusion). The index is rebuilt from the container on open.
package search

import (
	"strings"
	"unicode"
)

// stopwords (English + Indonesian) are dropped from queries and documents.
var stopwords = map[string]bool{
	// English
	"a": true, "an": true, "the": true, "and": true, "or": true, "of": true,
	"to": true, "in": true, "on": true, "is": true, "are": true, "was": true,
	"were": true, "be": true, "been": true, "for": true, "with": true,
	"as": true, "at": true, "by": true, "it": true, "its": true, "this": true,
	"that": true, "these": true, "those": true, "from": true, "into": true,
	"but": true, "if": true, "then": true, "than": true, "so": true,
	"do": true, "does": true, "did": true, "not": true, "no": true,
	"you": true, "your": true, "we": true, "our": true, "i": true, "me": true,
	"my": true, "he": true, "she": true, "they": true, "them": true,
	"what": true, "which": true, "who": true, "how": true, "when": true,
	"where": true, "why": true, "can": true, "will": true, "would": true,
	"should": true, "could": true, "have": true, "has": true, "had": true,
	"about": true, "also": true, "just": true, "there": true, "here": true,
	// Indonesian
	"yang": true, "dan": true, "di": true, "ke": true, "dari": true,
	"untuk": true, "dengan": true, "pada": true, "ini": true, "itu": true,
	"adalah": true, "akan": true, "bisa": true, "dapat": true, "juga": true,
	"atau": true, "tidak": true, "bukan": true, "sudah": true, "belum": true,
	"ada": true, "dalam": true, "saat": true, "ketika": true, "oleh": true,
	"karena": true, "agar": true, "supaya": true, "para": true, "sebuah": true,
	"yaitu": true, "yakni": true, "serta": true, "baik": true,
	"siapa": true, "apa": true, "mana": true, "bagaimana": true,
	"saya": true, "kamu": true, "dia": true, "mereka": true, "kami": true,
	"kita": true, "anda": true, "pak": true, "bu": true,
}

// Tokenize lowercases, splits on non-alphanumerics and drops stopwords and
// single-character tokens.
func Tokenize(s string) []string {
	return tokenizeInto(s, nil)
}

func tokenizeInto(s string, dst []string) []string {
	var b strings.Builder
	start := -1
	flush := func(end int) {
		if start < 0 {
			return
		}
		tok := strings.ToLower(b.String())
		b.Reset()
		start = -1
		if len(tok) < 2 {
			return
		}
		if stopwords[tok] {
			return
		}
		dst = append(dst, tok)
	}
	for i, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if start < 0 {
				start = i
			}
			b.WriteRune(r)
			continue
		}
		flush(i)
	}
	flush(len(s))
	return dst
}

// tokensOf extracts tokens from a string slice field.
func tokensOf(vals []string, dst []string) []string {
	for _, v := range vals {
		dst = tokenizeInto(v, dst)
	}
	return dst
}
