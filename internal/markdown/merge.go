package markdown

import "strings"

// MergeResult reports the outcome of a 3-way line merge.
type MergeResult struct {
	Content  string
	Conflict bool
}

// Merge3Way merges local and remote versions of a Markdown note relative to a
// common base revision. Non-overlapping edits merge cleanly; true overlaps
// produce Git-style conflict markers and set Conflict = true so no text is lost.
func Merge3Way(base, local, remote string) MergeResult {
	base = strings.ReplaceAll(base, "\r\n", "\n")
	local = strings.ReplaceAll(local, "\r\n", "\n")
	remote = strings.ReplaceAll(remote, "\r\n", "\n")

	if local == remote {
		return MergeResult{Content: local}
	}
	if local == base {
		return MergeResult{Content: remote}
	}
	if remote == base {
		return MergeResult{Content: local}
	}
	// If base is empty, try prefix/append merge; otherwise conflict.
	if strings.TrimSpace(base) == "" {
		if strings.HasPrefix(local, remote) {
			return MergeResult{Content: local}
		}
		if strings.HasPrefix(remote, local) {
			return MergeResult{Content: remote}
		}
		return MergeResult{
			Content:  "<<<<<<< local\n" + local + "\n=======\n" + remote + "\n>>>>>>> remote",
			Conflict: true,
		}
	}

	bLines := strings.Split(base, "\n")
	lLines := strings.Split(local, "\n")
	rLines := strings.Split(remote, "\n")

	lHunks := diffHunks(bLines, lLines)
	rHunks := diffHunks(bLines, rLines)

	var out []string
	conflict := false
	bi, li, ri := 0, 0, 0

	for bi < len(bLines) || li < len(lHunks) || ri < len(rHunks) {
		var lh, rh *hunk
		if li < len(lHunks) {
			lh = &lHunks[li]
		}
		if ri < len(rHunks) {
			rh = &rHunks[ri]
		}
		if lh == nil && rh == nil {
			out = append(out, bLines[bi:]...)
			break
		}
		nextStart := len(bLines)
		if lh != nil && lh.bStart < nextStart {
			nextStart = lh.bStart
		}
		if rh != nil && rh.bStart < nextStart {
			nextStart = rh.bStart
		}
		if nextStart > bi {
			out = append(out, bLines[bi:nextStart]...)
			bi = nextStart
		}

		// Determine if local and remote hunks overlap on base.
		switch {
		case lh != nil && (rh == nil || lh.bEnd < rh.bStart || (lh.bEnd == rh.bStart && lh.bStart < rh.bStart)):
			out = append(out, lh.rep...)
			bi = lh.bEnd
			li++
		case rh != nil && (lh == nil || rh.bEnd < lh.bStart || (rh.bEnd == lh.bStart && rh.bStart < lh.bStart)):
			out = append(out, rh.rep...)
			bi = rh.bEnd
			ri++
		default:
			// Overlapping hunks.
			if equalSlices(lh.rep, rh.rep) && lh.bStart == rh.bStart && lh.bEnd == rh.bEnd {
				out = append(out, lh.rep...)
				bi = lh.bEnd
				li++
				ri++
				continue
			}
			// Expand to the full overlapping region.
			end := max(lh.bEnd, rh.bEnd)
			var lChunk, rChunk []string
			cur := min(lh.bStart, rh.bStart)
			if cur < bi {
				cur = bi
			}
			lChunk = applyHunkRange(bLines, cur, end, lHunks, &li)
			rChunk = applyHunkRange(bLines, cur, end, rHunks, &ri)
			if equalSlices(lChunk, rChunk) {
				out = append(out, lChunk...)
			} else {
				conflict = true
				out = append(out, "<<<<<<< local")
				out = append(out, lChunk...)
				out = append(out, "=======")
				out = append(out, rChunk...)
				out = append(out, ">>>>>>> remote")
			}
			bi = end
		}
	}

	return MergeResult{Content: strings.Join(out, "\n"), Conflict: conflict}
}

type hunk struct {
	bStart int
	bEnd   int
	rep    []string
}

// diffHunks produces minimal replacement hunks from base to target using LCS.
func diffHunks(base, target []string) []hunk {
	n, m := len(base), len(target)
	// Fast path for identical slices.
	if equalSlices(base, target) {
		return nil
	}
	// Trim common prefix and suffix to keep DP matrix tiny on typical edits.
	prefix := 0
	for prefix < n && prefix < m && base[prefix] == target[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < n-prefix && suffix < m-prefix && base[n-1-suffix] == target[m-1-suffix] {
		suffix++
	}
	bm := base[prefix : n-suffix]
	tm := target[prefix : m-suffix]

	// Guard against quadratic blowup on huge completely rewritten files.
	if len(bm)*len(tm) > 250000 {
		return []hunk{{bStart: prefix, bEnd: n - suffix, rep: append([]string(nil), tm...)}}
	}

	// Standard LCS DP.
	bn, tn := len(bm), len(tm)
	dp := make([][]int, bn+1)
	for i := range dp {
		dp[i] = make([]int, tn+1)
	}
	for i := bn - 1; i >= 0; i-- {
		for j := tn - 1; j >= 0; j-- {
			if bm[i] == tm[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}

	var hunks []hunk
	i, j := 0, 0
	for i < bn || j < tn {
		if i < bn && j < tn && bm[i] == tm[j] {
			i++
			j++
			continue
		}
		bs, ts := i, j
		for i < bn || j < tn {
			if i < bn && j < tn && bm[i] == tm[j] {
				break
			}
			if i < bn && (j == tn || dp[i+1][j] >= dp[i][j+1]) {
				i++
			} else {
				j++
			}
		}
		rep := make([]string, j-ts)
		copy(rep, tm[ts:j])
		hunks = append(hunks, hunk{bStart: prefix + bs, bEnd: prefix + i, rep: rep})
	}
	return hunks
}

func applyHunkRange(base []string, start, end int, hunks []hunk, idx *int) []string {
	var out []string
	bi := start
	for *idx < len(hunks) && hunks[*idx].bStart < end || (*idx < len(hunks) && hunks[*idx].bStart == end && hunks[*idx].bEnd == end) {
		h := hunks[*idx]
		if h.bStart > bi {
			out = append(out, base[bi:h.bStart]...)
		}
		out = append(out, h.rep...)
		if h.bEnd > bi {
			bi = h.bEnd
		}
		*idx++
		if h.bEnd > end {
			break
		}
	}
	if bi < end && bi < len(base) {
		out = append(out, base[bi:min(end, len(base))]...)
	}
	return out
}

func equalSlices(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
