// Package contextpack implements small-model optimizations: token-budgeted
// L0-L3 progressive disclosure context packing, write-side auto-normalization,
// ambiguity guardrails, and hybrid duplicate/conflict detection.
package contextpack

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"otak/internal/markdown"
	"otak/internal/search"
	"otak/internal/store"
)

// Profiles define default token budgets tailored to model context sizes.
const (
	BudgetTiny     = 700  // 4K context models
	BudgetSmall    = 1200 // 8K context models (default)
	BudgetStandard = 2400 // 16K-32K context models
)

// NormalizeAtom applies safe automatic cleanup before validation so small
// models don't waste turns retrying trivial formatting mistakes.
func NormalizeAtom(it *store.Item) {
	it.Title = strings.Join(strings.Fields(strings.ReplaceAll(it.Title, "\n", " ")), " ")
	it.Body = strings.TrimSpace(it.Body)
	it.Scope = strings.ToLower(strings.TrimSpace(it.Scope))
	if it.Scope == "" {
		it.Scope = "shared"
	}
	it.Entity = strings.ToLower(strings.TrimSpace(it.Entity))
	it.Lang = strings.ToLower(strings.TrimSpace(it.Lang))
	if it.Lang == "" {
		it.Lang = "id"
	}
	it.Kind = strings.ToLower(strings.TrimSpace(it.Kind))
	seen := map[string]bool{}
	var cleanTags []string
	for _, t := range it.Tags {
		t = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(t), "#"))
		if t != "" && !seen[t] {
			seen[t] = true
			cleanTags = append(cleanTags, t)
		}
	}
	it.Tags = cleanTags
}

// CheckAmbiguity warns if an atom starts with vague pronouns that hurt future recall.
func CheckAmbiguity(it *store.Item) string {
	lower := strings.ToLower(strings.TrimSpace(it.Title + " " + it.Body))
	for _, bad := range []string{"dia ", "mereka ", "proyek tadi", "yang tadi", "hal itu ", "itu tadi", "that project", "he said", "she said"} {
		if strings.HasPrefix(lower, bad) || strings.Contains(lower, " "+bad) {
			return fmt.Sprintf("peringatan: hindari kata ganti ambigu (%q) agar mudah dicari nanti; sebut nama entitas secara eksplisit.", strings.TrimSpace(bad))
		}
	}
	return ""
}

// DupMatch describes a near-duplicate or conflicting existing atom.
type DupMatch struct {
	Existing *store.Item
	Score    float64
	Exact    bool
	Conflict bool
}

// FindDuplicates checks an incoming atom against existing active atoms using
// trigram Jaccard + token overlap + entity match (far stronger than exact title).
func FindDuplicates(s *store.Store, candidate *store.Item) []DupMatch {
	existing := s.ListItems(store.ListFilter{OnlyAtoms: true, Limit: 2000})
	candText := candidate.Title + " " + candidate.Body
	var matches []DupMatch

	for _, ex := range existing {
		if ex.ID == candidate.ID {
			continue
		}
		exact := strings.EqualFold(strings.TrimSpace(ex.Title), strings.TrimSpace(candidate.Title))
		tSim := search.TrigramJaccard(candidate.Title, ex.Title)
		bSim := search.TrigramJaccard(candText, ex.Title+" "+ex.Body)
		score := tSim*0.6 + bSim*0.4
		sameEntity := candidate.Entity != "" && strings.EqualFold(candidate.Entity, ex.Entity)
		if sameEntity {
			score += 0.12
		}
		if exact || score >= 0.62 {
			conflict := !exact && sameEntity && ex.Kind == candidate.Kind && bSim < 0.75
			matches = append(matches, DupMatch{
				Existing: ex,
				Score:    score,
				Exact:    exact,
				Conflict: conflict,
			})
		} else if sameEntity && ex.Kind == candidate.Kind && (ex.Kind == store.KindPreferensi || ex.Kind == store.KindDecision) && tSim >= 0.35 {
			matches = append(matches, DupMatch{
				Existing: ex,
				Score:    score,
				Conflict: true,
			})
		}
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i].Score > matches[j].Score })
	if len(matches) > 3 {
		matches = matches[:3]
	}
	return matches
}

// PackOpts bounds the token budget for briefing/context responses.
type PackOpts struct {
	BudgetTokens int
	Workspace    string
	Scope        string
	Task         string
	DeviceID     string
	EmbName      string
	Conflicts    int
	QueryVec     []float32
	QueryVecKey  string
}

// PackBriefing renders L0 (core pinned + handoff + top atoms + entity index)
// within a strict token budget.
func PackBriefing(s *store.Store, opts PackOpts) string {
	budget := opts.BudgetTokens
	if budget <= 0 {
		budget = BudgetSmall
	}
	st := s.Stats()
	used := 0
	var sb strings.Builder
	write := func(line string) bool {
		cost := markdown.EstimateTokens(line) + 1
		if used+cost > budget {
			return false
		}
		sb.WriteString(line)
		sb.WriteByte('\n')
		used += cost
		return true
	}

	mode := "lexical"
	if opts.EmbName != "" {
		mode = opts.EmbName
	}
	head := fmt.Sprintf("OTAK v2 · %d ws · %d note · %d artifak · %d atom · %s · budget %dtok", st.Workspaces, st.Notes, st.Artifacts, st.Atoms, mode, budget)
	if opts.Workspace != "" {
		head += " · ws=" + store.NormalizeWorkspaceSlug(opts.Workspace)
	}
	if opts.Conflicts > 0 {
		head += fmt.Sprintf(" · %d konflik!", opts.Conflicts)
	}
	write(head)
	write("tools: brain_context(task,ws) · brain_search(q,ws) · brain_read(ref,section) · artifact_save · artifact_read · workspace_manage · brain_handoff")

	if opts.Workspace != "" {
		if ws, ok := s.GetWorkspace(opts.Workspace); ok && ws.Instructions != "" {
			write(fmt.Sprintf("\n[WORKSPACE %s] %s", ws.Slug, oneLine(ws.Instructions)))
		}
	}

	// L0: Latest Handoff (if any) so Hermes resumes smoothly across devices.
	if ho, ok := s.LatestHandoffInWorkspace(opts.Workspace, opts.Scope); ok {
		write(fmt.Sprintf("\n[HANDOFF %s @%s] goal: %s | done: %s | next: %s",
			time.Unix(ho.CreatedAt, 0).UTC().Format("01-02 15:04"), ho.DeviceID,
			oneLine(ho.Goal), oneLine(ho.Done), oneLine(ho.NextStep)))
	}

	// L0/L1: Pinned & high-importance atoms first.
	atoms := s.ListItems(store.ListFilter{
		OnlyAtoms: true,
		Workspace: opts.Workspace,
		Scope:     opts.Scope,
		Limit:     80,
		OrderBy:   "importance",
	})
	if len(atoms) > 0 {
		write("\n[MEMORI INTI]")
		for _, a := range atoms {
			pin := ""
			if a.Pinned {
				pin = "*"
			}
			ent := ""
			if a.Entity != "" {
				ent = " (" + a.Entity + ")"
			}
			line := fmt.Sprintf("- %s[%s] %s%s: %s — %s", pin, a.ID, a.Kind, ent, oneLine(a.Title), oneLine(a.Body))
			if !write(line) {
				break
			}
		}
	}

	// Compact recent artifacts list (pointers only — never dump full file contents!).
	arts := s.ListItems(store.ListFilter{OnlyArtifacts: true, Workspace: opts.Workspace, Limit: 8, OrderBy: "updated"})
	if len(arts) > 0 && used < budget-60 {
		write("\n[ARTIFAK TERBARU]")
		for _, a := range arts {
			line := fmt.Sprintf("- [%s] %s (%s)", a.ID, a.Path, a.MIME)
			if a.Caption != "" {
				line += " :: " + clip(oneLine(a.Caption), 80)
			}
			if !write(line) {
				break
			}
		}
	}

	// L2: Compact recent note directory (skeleton pointers only, never full dumps!).
	notes := s.ListItems(store.ListFilter{OnlyNotes: true, Workspace: opts.Workspace, Limit: 12, OrderBy: "updated"})
	if len(notes) > 0 && used < budget-60 {
		write("\n[CATATAN TERBARU]")
		for _, n := range notes {
			sum := oneLine(n.Summary)
			if len([]rune(sum)) > 90 {
				sum = string([]rune(sum)[:89]) + "…"
			}
			line := fmt.Sprintf("- [%s] %s (%s)", n.ID, n.Path, oneLine(n.Title))
			if sum != "" {
				line += " :: " + sum
			}
			if !write(line) {
				break
			}
		}
	}
	return strings.TrimRight(sb.String(), "\n")
}

// PackContext implements L0-L3 progressive disclosure tailored to a specific task
// or user question, keeping small models laser-focused inside budget_tokens.
func PackContext(s *store.Store, opts PackOpts) string {
	budget := opts.BudgetTokens
	if budget <= 0 {
		budget = BudgetSmall
	}
	if strings.TrimSpace(opts.Task) == "" {
		return PackBriefing(s, opts)
	}
	used := 0
	var sb strings.Builder
	write := func(line string) bool {
		cost := markdown.EstimateTokens(line) + 1
		if used+cost > budget {
			return false
		}
		sb.WriteString(line)
		sb.WriteByte('\n')
		used += cost
		return true
	}

	head := fmt.Sprintf("OTAK context · task=%q · budget=%dtok", clip(opts.Task, 60), budget)
	if opts.Workspace != "" {
		head += " · ws=" + store.NormalizeWorkspaceSlug(opts.Workspace)
	}
	write(head)

	if opts.Workspace != "" {
		if ws, ok := s.GetWorkspace(opts.Workspace); ok && ws.Instructions != "" {
			write(fmt.Sprintf("\n[WORKSPACE %s] %s", ws.Slug, oneLine(ws.Instructions)))
		}
	}

	// L0: Active pinned rules (reserve ~25% of budget).
	pinned := s.ListItems(store.ListFilter{OnlyAtoms: true, PinnedOnly: true, Workspace: opts.Workspace, Scope: opts.Scope, Limit: 8})
	if len(pinned) > 0 {
		write("\n[ATURAN INTI]")
		pinCap := budget / 4
		for _, p := range pinned {
			line := fmt.Sprintf("- [%s] %s: %s — %s", p.ID, p.Kind, oneLine(p.Title), oneLine(p.Body))
			if used+markdown.EstimateTokens(line) > pinCap {
				break
			}
			write(line)
		}
	}

	// L0: Latest handoff if budget allows.
	if ho, ok := s.LatestHandoffInWorkspace(opts.Workspace, opts.Scope); ok {
		write(fmt.Sprintf("\n[HANDOFF] goal: %s | next: %s", oneLine(ho.Goal), oneLine(ho.NextStep)))
	}

	// L1: Relevant atomic memories.
	atomRes := search.Search(s, search.Query{
		Text:      opts.Task,
		Workspace: opts.Workspace,
		Scope:     opts.Scope,
		OnlyAtoms: true,
		Limit:     8,
		Vector:    opts.QueryVec,
		VectorKey: opts.QueryVecKey,
		DeviceID:  opts.DeviceID,
	})
	var usedIDs []string
	if len(atomRes.Hits) > 0 {
		write("\n[MEMORI RELEVAN]")
		for _, h := range atomRes.Hits {
			it := h.Item
			line := fmt.Sprintf("- [%s] %s | %s :: %s", it.ID, it.Kind, oneLine(it.Title), oneLine(it.Body))
			if !write(line) {
				break
			}
			usedIDs = append(usedIDs, it.ID)
		}
	}

	// L2: Relevant artifacts (pointer + caption only; use artifact_read for content).
	artRes := search.Search(s, search.Query{
		Text:          opts.Task,
		Workspace:     opts.Workspace,
		OnlyArtifacts: true,
		Limit:         5,
		Vector:        opts.QueryVec,
		VectorKey:     opts.QueryVecKey,
		DeviceID:      opts.DeviceID,
	})
	if len(artRes.Hits) > 0 && used < budget-60 {
		write("\n[ARTIFAK RELEVAN — gunakan artifact_read(ref) untuk isi]")
		for _, h := range artRes.Hits {
			it := h.Item
			line := fmt.Sprintf("- [%s] %s (%s)", it.ID, it.Path, it.MIME)
			if it.Caption != "" {
				line += " :: " + clip(oneLine(it.Caption), 100)
			} else if h.Snippet != "" {
				line += " :: " + clip(oneLine(h.Snippet), 100)
			}
			if !write(line) {
				break
			}
			usedIDs = append(usedIDs, it.ID)
		}
	}

	// L2: Relevant note skeletons (outline + best section + 1-hop backlink pointer).
	noteRes := search.Search(s, search.Query{
		Text:      opts.Task,
		Workspace: opts.Workspace,
		OnlyNotes: true,
		Limit:     5,
		Vector:    opts.QueryVec,
		VectorKey: opts.QueryVecKey,
		DeviceID:  opts.DeviceID,
	})
	if len(noteRes.Hits) > 0 && used < budget-60 {
		write("\n[CATATAN RELEVAN — gunakan brain_read(ref, section) untuk isi lengkap]")
		for _, h := range noteRes.Hits {
			it := h.Item
			parsed := markdown.Parse(it.Body, it.Title)
			var secs []string
			for _, hd := range parsed.Outline {
				secs = append(secs, hd.Text)
				if len(secs) >= 5 {
					break
				}
			}
			line := fmt.Sprintf("- [%s] %s (%s)", it.ID, it.Path, oneLine(it.Title))
			if h.BestSection != "" {
				line += " @section:" + h.BestSection
			}
			if h.Snippet != "" {
				line += " :: " + clip(oneLine(h.Snippet), 140)
			}
			if len(secs) > 0 {
				line += " | outline: " + strings.Join(secs, ", ")
			}
			if !write(line) {
				break
			}
			usedIDs = append(usedIDs, it.ID)
		}
	}
	s.RecordUsage(usedIDs)

	if len(atomRes.Hits) == 0 && len(noteRes.Hits) == 0 {
		write("\n(tidak ada memori/catatan relevan ditemukan)")
		if len(noteRes.Notes) > 0 {
			write(strings.Join(noteRes.Notes, " "))
		}
	}
	write(fmt.Sprintf("\n(~%d/%d token)", used, budget))
	return strings.TrimRight(sb.String(), "\n")
}

func oneLine(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
}

func clip(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max-1]) + "…"
}
