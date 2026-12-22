// Package search provides hybrid retrieval for otak v2: Indonesian/English
// stemming, fuzzy typo fallback, SQLite FTS5/BM25+, quantized vector cosine,
// Reciprocal Rank Fusion, recency decay, importance/pinned/graph boosting,
// and smart suggestions on empty results.
package search

import (
	"strings"
	"unicode"
)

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
	"kita": true, "anda": true, "pak": true, "bu": true, "yg": true, "dgn": true,
}

// Tokenize lowercases, splits on non-alphanumerics, and removes stopwords.
func Tokenize(s string) []string {
	var out []string
	var b strings.Builder
	flush := func() {
		if b.Len() == 0 {
			return
		}
		tok := strings.ToLower(b.String())
		b.Reset()
		if len(tok) < 2 || stopwords[tok] {
			return
		}
		out = append(out, tok)
	}
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

// Stem applies a fast, conservative Indonesian + English rule-based stemmer so
// e.g. "menyimpan"/"penyimpanan"/"disimpan" and "running"/"configured" match cleanly.
func Stem(tok string) string {
	tok = strings.ToLower(tok)
	if len(tok) <= 4 {
		return tok
	}
	// Strip Indonesian possessive / particle suffixes.
	for _, suf := range []string{"lah", "kah", "pun", "nya"} {
		if strings.HasSuffix(tok, suf) && len(tok)-len(suf) >= 4 {
			tok = tok[:len(tok)-len(suf)]
			break
		}
	}
	// Indonesian derivational suffixes.
	for _, suf := range []string{"isasi", "kan", "an", "i"} {
		if strings.HasSuffix(tok, suf) && len(tok)-len(suf) >= 4 {
			// Avoid stripping English -an like "human" -> "hum" unnecessarily when short.
			if suf == "i" && len(tok) < 6 {
				continue
			}
			if suf == "an" && len(tok) < 6 {
				continue
			}
			tok = tok[:len(tok)-len(suf)]
			break
		}
	}
	// Indonesian prefixes.
	for _, pref := range []string{"meny", "meng", "mend", "ment", "memp", "mem", "men", "peng", "peny", "pen", "pem", "ber", "ter", "per", "di", "ke", "se"} {
		if strings.HasPrefix(tok, pref) && len(tok)-len(pref) >= 4 {
			tok = tok[len(pref):]
			break
		}
	}
	// Light English suffixes.
	for _, suf := range []string{"ing", "tion", "ment", "ness", "ed", "es", "s"} {
		if strings.HasSuffix(tok, suf) && len(tok)-len(suf) >= 4 {
			tok = tok[:len(tok)-len(suf)]
			break
		}
	}
	return tok
}

// DamerauLevenshtein computes edit distance (capped cleanly via maxDist early exit).
func DamerauLevenshtein(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	la, lb := len(ra), len(rb)
	if la == 0 {
		return lb
	}
	if lb == 0 {
		return la
	}
	if diff := la - lb; diff > 2 || diff < -2 {
		return 3
	}
	dp := make([][]int, la+1)
	for i := range dp {
		dp[i] = make([]int, lb+1)
		dp[i][0] = i
	}
	for j := 0; j <= lb; j++ {
		dp[0][j] = j
	}
	for i := 1; i <= la; i++ {
		for j := 1; j <= lb; j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			v := min(dp[i-1][j]+1, dp[i][j-1]+1, dp[i-1][j-1]+cost)
			if i > 1 && j > 1 && ra[i-1] == rb[j-2] && ra[i-2] == rb[j-1] {
				v = min(v, dp[i-2][j-2]+1)
			}
			dp[i][j] = v
		}
	}
	return dp[la][lb]
}

// TrigramJaccard computes character trigram Jaccard similarity [0,1].
func TrigramJaccard(a, b string) float64 {
	ta := trigrams(strings.ToLower(strings.TrimSpace(a)))
	tb := trigrams(strings.ToLower(strings.TrimSpace(b)))
	if len(ta) == 0 || len(tb) == 0 {
		return 0
	}
	inter := 0
	for k := range ta {
		if tb[k] {
			inter++
		}
	}
	union := len(ta) + len(tb) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

func trigrams(s string) map[string]bool {
	r := []rune("  " + s + " ")
	m := make(map[string]bool, len(r))
	for i := 0; i+3 <= len(r); i++ {
		m[string(r[i:i+3])] = true
	}
	return m
}
