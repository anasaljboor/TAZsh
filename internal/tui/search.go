package tui

import (
	"cmp"
	"slices"
	"strings"
)

// candidate is what search matches a host against.
type candidate struct {
	id      string
	path    string // "acme / prod / db-1"
	address string
	tags    []string
	env     string // resolved; "" when unset or the host does not resolve
}

// search returns the IDs of the hosts that match every term of query, best match first.
// A term "#x" matches tags only, "env:x" the resolved env; any other term matches
// path, address or tags fuzzily. Ties keep path order.
func search(cands []candidate, query string) []string {
	terms := strings.Fields(strings.ToLower(query))
	type hit struct {
		id, path string
		score    int
	}
	var hits []hit
	for _, c := range cands {
		total, ok := 0, true
		for _, t := range terms {
			s := termScore(c, t)
			if s < 0 {
				ok = false
				break
			}
			total += s
		}
		if ok {
			hits = append(hits, hit{c.id, c.path, total})
		}
	}
	slices.SortStableFunc(hits, func(a, b hit) int {
		return cmp.Or(b.score-a.score, strings.Compare(a.path, b.path))
	})
	ids := make([]string, len(hits))
	for i, h := range hits {
		ids[i] = h.id
	}
	return ids
}

// termScore is how well one term matches c; -1 for no match.
func termScore(c candidate, t string) int {
	if env, ok := strings.CutPrefix(t, "env:"); ok {
		if env != "" && strings.EqualFold(c.env, env) {
			return 1
		}
		return -1
	}
	fields := []string{c.path, c.address}
	tagOnly := strings.HasPrefix(t, "#")
	if tagOnly {
		t, fields = t[1:], nil
	}
	fields = append(fields, c.tags...)
	best := -1
	for _, f := range fields {
		best = max(best, fuzzy(strings.ToLower(f), t))
	}
	return best
}

// fuzzy scores pattern as a subsequence of s: one point per character, more for
// characters that follow the previous match or start a word. -1 when it is not a subsequence.
// It tries every start of the first character, so "db" in "prod / db-1" finds the "db" together.
func fuzzy(s, pattern string) int {
	if pattern == "" {
		return 0
	}
	best := -1
	for start := strings.IndexByte(s, pattern[0]); start >= 0; {
		best = max(best, fuzzyFrom(s, pattern, start))
		next := strings.IndexByte(s[start+1:], pattern[0])
		if next < 0 {
			break
		}
		start += next + 1
	}
	return best
}

func fuzzyFrom(s, pattern string, start int) int {
	score, prev, i := 0, -2, start
	for j := 0; j < len(pattern); j++ {
		k := strings.IndexByte(s[i:], pattern[j])
		if k < 0 {
			return -1
		}
		pos := i + k
		score++
		if pos == prev+1 {
			score += 2
		}
		if pos == 0 || strings.ContainsRune(" /-_.", rune(s[pos-1])) {
			score += 3
		}
		prev, i = pos, pos+1
	}
	return score
}
