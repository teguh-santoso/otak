// Package markdown parses Obsidian-compatible Markdown notes: YAML frontmatter,
// [[wikilinks]], ![[embeds]], #tags, checklists, heading-based chunks/outlines,
// auto-summaries, and 3-way line merging for multi-device sync.
package markdown

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Link represents an outgoing [[wikilink]] or ![[embed]].
type Link struct {
	Target  string // note path/title without alias or heading
	Heading string // optional #heading anchor
	Alias   string // optional display alias
	Embed   bool   // true for ![[...]]
	Context string // short snippet of surrounding line
}

// Task represents a Markdown checklist item (- [ ] / - [x]).
type Task struct {
	Line int
	Done bool
	Text string
}

// Heading is one entry in a note's outline / table of contents.
type Heading struct {
	Level  int    `json:"level"`
	Text   string `json:"text"`
	Anchor string `json:"anchor"`
	Line   int    `json:"line"`
}

// Chunk is one retrievable section of a Markdown note for L2/L3 progressive disclosure.
type Chunk struct {
	Anchor      string
	HeadingPath string
	Text        string
	TokenEst    int
	Ord         int
}

// Parsed holds all structured metadata extracted from a Markdown document.
type Parsed struct {
	Properties map[string]any
	Body       string // Markdown content without frontmatter
	Title      string // inferred from frontmatter/H1/fallback
	Tags       []string
	Links      []Link
	Tasks      []Task
	Outline    []Heading
	Chunks     []Chunk
	Summary    string
}

var (
	reWikiLink = regexp.MustCompile(`(!)?\[\[([^\[\]\n]+)\]\]`)
	reHeading  = regexp.MustCompile(`^(#{1,6})\s+(.+?)\s*$`)
	reTask     = regexp.MustCompile(`^\s*[-*]\s+\[([ xX])\]\s+(.*)$`)
	reTag      = regexp.MustCompile(`(^|[\s(\[{,;])#([A-Za-z][A-Za-z0-9_/\-]*)`)
	reFence    = regexp.MustCompile("^\\s*(```|~~~)")
	reNonSlug  = regexp.MustCompile(`[^a-z0-9]+`)
)

// Parse analyzes a Markdown note (with optional YAML frontmatter) and extracts
// properties, title, tags, wikilinks, tasks, outline, chunks, and summary.
func Parse(raw string, fallbackTitle string) Parsed {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	props, body := SplitFrontmatter(raw)
	p := Parsed{
		Properties: props,
		Body:       body,
	}

	tagSet := map[string]bool{}
	addTag := func(t string) {
		t = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(t), "#"))
		if t != "" && len(t) <= 64 && !tagSet[t] {
			tagSet[t] = true
			p.Tags = append(p.Tags, t)
		}
	}

	// Tags from frontmatter.
	if v, ok := props["tags"]; ok {
		for _, t := range toStringSlice(v) {
			addTag(t)
		}
	}
	if v, ok := props["tag"]; ok {
		for _, t := range toStringSlice(v) {
			addTag(t)
		}
	}

	// Title from frontmatter if present.
	if v, ok := props["title"].(string); ok && strings.TrimSpace(v) != "" {
		p.Title = strings.TrimSpace(v)
	}

	lines := strings.Split(body, "\n")
	inFence := false
	linkSeen := map[string]bool{}

	for i, line := range lines {
		if reFence.MatchString(line) {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if m := reHeading.FindStringSubmatch(line); m != nil {
			lvl := len(m[1])
			txt := strings.TrimSpace(m[2])
			anchor := Slugify(txt)
			p.Outline = append(p.Outline, Heading{
				Level:  lvl,
				Text:   txt,
				Anchor: anchor,
				Line:   i + 1,
			})
			if p.Title == "" && lvl == 1 {
				p.Title = txt
			}
		}
		if m := reTask.FindStringSubmatch(line); m != nil {
			p.Tasks = append(p.Tasks, Task{
				Line: i + 1,
				Done: m[1] == "x" || m[1] == "X",
				Text: strings.TrimSpace(m[2]),
			})
		}
		for _, m := range reWikiLink.FindAllStringSubmatch(line, -1) {
			embed := m[1] == "!"
			inner := strings.TrimSpace(m[2])
			alias := ""
			if idx := strings.Index(inner, "|"); idx >= 0 {
				alias = strings.TrimSpace(inner[idx+1:])
				inner = strings.TrimSpace(inner[:idx])
			}
			heading := ""
			if idx := strings.Index(inner, "#"); idx >= 0 {
				heading = strings.TrimSpace(inner[idx+1:])
				inner = strings.TrimSpace(inner[:idx])
			}
			if inner == "" && heading == "" {
				continue
			}
			key := fmt.Sprintf("%v|%s|%s", embed, strings.ToLower(inner), strings.ToLower(heading))
			if linkSeen[key] {
				continue
			}
			linkSeen[key] = true
			p.Links = append(p.Links, Link{
				Target:  inner,
				Heading: heading,
				Alias:   alias,
				Embed:   embed,
				Context: clipRunes(strings.TrimSpace(line), 140),
			})
		}
		// Inline #tags (strip inline code spans first to reduce noise).
		cleaned := stripInlineCode(line)
		for _, m := range reTag.FindAllStringSubmatch(cleaned, -1) {
			t := m[2]
			if isAllDigits(t) {
				continue
			}
			addTag(t)
		}
	}

	if p.Title == "" {
		p.Title = strings.TrimSpace(fallbackTitle)
	}
	if p.Title == "" {
		p.Title = "Untitled"
	}

	p.Chunks = ChunkByHeading(body, 900)
	p.Summary = AutoSummary(body, p.PropsSummary())
	return p
}

// PropsSummary returns frontmatter summary/description if present.
func (p Parsed) PropsSummary() string {
	for _, k := range []string{"summary", "tldr", "description"} {
		if v, ok := p.Properties[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// SplitFrontmatter extracts simple YAML frontmatter between leading --- markers.
func SplitFrontmatter(raw string) (map[string]any, string) {
	props := map[string]any{}
	if !strings.HasPrefix(raw, "---\n") && !strings.HasPrefix(raw, "---\r\n") {
		return props, raw
	}
	rest := raw[4:]
	idx := strings.Index(rest, "\n---")
	if idx < 0 {
		return props, raw
	}
	fm := rest[:idx]
	after := rest[idx+4:]
	if strings.HasPrefix(after, "\r\n") {
		after = after[2:]
	} else if strings.HasPrefix(after, "\n") {
		after = after[1:]
	}
	var currentListKey string
	for _, line := range strings.Split(fm, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(trimmed, "- ") && currentListKey != "" {
			val := strings.TrimSpace(strings.TrimPrefix(trimmed, "- "))
			val = unquote(val)
			list, _ := props[currentListKey].([]string)
			props[currentListKey] = append(list, val)
			continue
		}
		colon := strings.Index(line, ":")
		if colon <= 0 {
			currentListKey = ""
			continue
		}
		key := strings.TrimSpace(line[:colon])
		val := strings.TrimSpace(line[colon+1:])
		if val == "" {
			currentListKey = key
			props[key] = []string{}
			continue
		}
		currentListKey = ""
		props[key] = parseYAMLValue(val)
	}
	return props, after
}

// FormatFrontmatter renders a clean Obsidian-compatible YAML frontmatter block.
func FormatFrontmatter(props map[string]any) string {
	if len(props) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("---\n")
	for k, v := range props {
		if k == "" || v == nil {
			continue
		}
		switch tv := v.(type) {
		case []string:
			if len(tv) == 0 {
				continue
			}
			sb.WriteString(k)
			sb.WriteString(": [")
			for i, s := range tv {
				if i > 0 {
					sb.WriteString(", ")
				}
				sb.WriteString(s)
			}
			sb.WriteString("]\n")
		case bool:
			fmt.Fprintf(&sb, "%s: %t\n", k, tv)
		case int, int64, float64:
			fmt.Fprintf(&sb, "%s: %v\n", k, tv)
		case string:
			if strings.ContainsAny(tv, ":#\n\"'") {
				fmt.Fprintf(&sb, "%s: %q\n", k, tv)
			} else {
				fmt.Fprintf(&sb, "%s: %s\n", k, tv)
			}
		default:
			fmt.Fprintf(&sb, "%s: %v\n", k, tv)
		}
	}
	sb.WriteString("---\n")
	return sb.String()
}

// ChunkByHeading splits Markdown into heading-scoped sections, subdividing very
// long sections so each chunk fits nicely inside a small model's context budget.
func ChunkByHeading(body string, maxChars int) []Chunk {
	if maxChars <= 0 {
		maxChars = 900
	}
	lines := strings.Split(body, "\n")
	type sec struct {
		anchor string
		path   string
		lines  []string
	}
	var stack [6]string
	var sections []sec
	cur := sec{anchor: "intro", path: "Intro"}
	inFence := false

	flush := func() {
		txt := strings.TrimSpace(strings.Join(cur.lines, "\n"))
		if txt != "" {
			sections = append(sections, sec{anchor: cur.anchor, path: cur.path, lines: []string{txt}})
		}
	}

	for _, line := range lines {
		if reFence.MatchString(line) {
			inFence = !inFence
		}
		if !inFence {
			if m := reHeading.FindStringSubmatch(line); m != nil {
				flush()
				lvl := len(m[1])
				title := strings.TrimSpace(m[2])
				stack[lvl-1] = title
				for j := lvl; j < 6; j++ {
					stack[j] = ""
				}
				var parts []string
				for j := 0; j < lvl; j++ {
					if stack[j] != "" {
						parts = append(parts, stack[j])
					}
				}
				cur = sec{
					anchor: Slugify(title),
					path:   strings.Join(parts, " > "),
					lines:  []string{line},
				}
				continue
			}
		}
		cur.lines = append(cur.lines, line)
	}
	flush()

	if len(sections) == 0 {
		return nil
	}
	var chunks []Chunk
	ord := 0
	for _, s := range sections {
		txt := s.lines[0]
		if utf8.RuneCountInString(txt) <= maxChars {
			chunks = append(chunks, Chunk{
				Anchor:      s.anchor,
				HeadingPath: s.path,
				Text:        txt,
				TokenEst:    EstimateTokens(txt),
				Ord:         ord,
			})
			ord++
			continue
		}
		// Split long section by paragraph boundaries.
		paras := strings.Split(txt, "\n\n")
		var buf strings.Builder
		part := 1
		emit := func() {
			t := strings.TrimSpace(buf.String())
			if t == "" {
				return
			}
			anchor := s.anchor
			if part > 1 {
				anchor = fmt.Sprintf("%s-p%d", s.anchor, part)
			}
			chunks = append(chunks, Chunk{
				Anchor:      anchor,
				HeadingPath: s.path,
				Text:        t,
				TokenEst:    EstimateTokens(t),
				Ord:         ord,
			})
			ord++
			part++
			buf.Reset()
		}
		for _, para := range paras {
			if buf.Len() > 0 && buf.Len()+len(para)+2 > maxChars {
				emit()
			}
			if buf.Len() > 0 {
				buf.WriteString("\n\n")
			}
			if len(para) > maxChars {
				for len(para) > maxChars {
					chunks = append(chunks, Chunk{
						Anchor:      fmt.Sprintf("%s-p%d", s.anchor, part),
						HeadingPath: s.path,
						Text:        para[:maxChars],
						TokenEst:    EstimateTokens(para[:maxChars]),
						Ord:         ord,
					})
					ord++
					part++
					para = para[maxChars:]
				}
			}
			buf.WriteString(para)
		}
		emit()
	}
	return chunks
}

// AutoSummary produces a concise 1-2 sentence TL;DR from a note body when no
// explicit summary property exists.
func AutoSummary(body, explicit string) string {
	if explicit != "" {
		return clipRunes(explicit, 240)
	}
	inFence := false
	var candidate []string
	for _, line := range strings.Split(body, "\n") {
		if reFence.MatchString(line) {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		t := strings.TrimSpace(line)
		if t == "" {
			if len(candidate) > 0 {
				break
			}
			continue
		}
		if strings.HasPrefix(t, "#") || strings.HasPrefix(t, "![[") || t == "---" {
			continue
		}
		candidate = append(candidate, t)
		if len(strings.Join(candidate, " ")) >= 180 {
			break
		}
	}
	return clipRunes(strings.Join(candidate, " "), 220)
}

// Slugify turns a heading or note title into a URL/anchor-safe slug.
func Slugify(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = reNonSlug.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if s == "" {
		return "section"
	}
	return s
}

// EstimateTokens provides a fast, conservative token estimate suitable for
// English/Indonesian/code mixes (~3.6 chars per token).
func EstimateTokens(s string) int {
	if s == "" {
		return 0
	}
	n := utf8.RuneCountInString(s)
	est := (n*10 + 35) / 36
	if est < 1 {
		return 1
	}
	return est
}

// ToggleTaskLine toggles the checkbox at the given 1-based line number.
func ToggleTaskLine(body string, lineNum int) (string, bool) {
	lines := strings.Split(body, "\n")
	if lineNum < 1 || lineNum > len(lines) {
		return body, false
	}
	l := lines[lineNum-1]
	switch {
	case strings.Contains(l, "[ ]"):
		lines[lineNum-1] = strings.Replace(l, "[ ]", "[x]", 1)
		return strings.Join(lines, "\n"), true
	case strings.Contains(l, "[x]"):
		lines[lineNum-1] = strings.Replace(l, "[x]", "[ ]", 1)
		return strings.Join(lines, "\n"), true
	case strings.Contains(l, "[X]"):
		lines[lineNum-1] = strings.Replace(l, "[X]", "[ ]", 1)
		return strings.Join(lines, "\n"), true
	default:
		return body, false
	}
}

func parseYAMLValue(val string) any {
	if strings.HasPrefix(val, "[") && strings.HasSuffix(val, "]") {
		inner := strings.TrimSpace(val[1 : len(val)-1])
		if inner == "" {
			return []string{}
		}
		var out []string
		for _, part := range strings.Split(inner, ",") {
			if s := unquote(strings.TrimSpace(part)); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	if val == "true" {
		return true
	}
	if val == "false" {
		return false
	}
	if i, err := strconv.ParseInt(val, 10, 64); err == nil {
		return i
	}
	return unquote(val)
}

func unquote(s string) string {
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return s[1 : len(s)-1]
	}
	return s
}

func toStringSlice(v any) []string {
	switch tv := v.(type) {
	case []string:
		return tv
	case string:
		var out []string
		for _, part := range strings.Split(tv, ",") {
			if s := strings.TrimSpace(part); s != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func stripInlineCode(s string) string {
	var sb strings.Builder
	in := false
	for _, r := range s {
		if r == '`' {
			in = !in
			continue
		}
		if !in {
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

func isAllDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return len(s) > 0
}

func clipRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max-1]) + "…"
}
