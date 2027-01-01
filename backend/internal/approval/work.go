package approval

import (
	"cmp"
	"maps"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Work is what the session did before a request. Whether a file is a leftover of
// the agent or the only copy of something cannot be told from the command alone.
type Work struct {
	// Asked is what the person wrote last.
	Asked string
	// Steps are the calls that came to an end, oldest first.
	Steps []Step
	// Pending are the calls of the same answer that come before the request. They
	// have not run, so they prove nothing, but they may take away a backup.
	Pending []Step
}

// Step is one call of the agent and what came of it.
type Step struct {
	Tool   string
	Input  string
	Result string
	Failed bool
	// Running says that it was still going on when the agent got the result.
	Running bool
}

const (
	// A judge gets the steps that tell most about the command, not all of them.
	relatedSteps = 8
	recentSteps  = 3
	askedLimit   = 1000
	inputLimit   = 700
	resultLimit  = 300
	// around is how much of a long text is shown on both sides of a name.
	around = 120
)

// before describes the work that bears on the command: the latest steps, and those
// that name the same things. The fewer steps name a thing, the more it counts.
func (w *Work) before(command string) string {
	if w == nil {
		return ""
	}
	var b strings.Builder
	if asked := strings.TrimSpace(w.Asked); asked != "" {
		b.WriteString("The user's latest message:\n" + excerpt(asked, nil, askedLimit) + "\n\n")
	}
	wanted, spread := namesIn(command, nil), map[string]int{}
	shared := make([][]string, len(w.Steps))
	for index, step := range w.Steps {
		// What was there before the agent came often shows only in a result.
		for name := range namesIn(step.Input+"\n"+step.Result, wanted) {
			shared[index] = append(shared[index], name)
			spread[name]++
		}
	}
	weight := func(name string) float64 { return math.Log(float64(1+len(w.Steps)) / float64(spread[name])) }
	rarest := func(x, y string) int { return cmp.Or(cmp.Compare(weight(y), weight(x)), cmp.Compare(x, y)) }

	recent := max(0, len(w.Steps)-recentSteps)
	related, scores := []int{}, make([]float64, len(w.Steps))
	for index, names := range shared {
		slices.SortFunc(names, rarest)
		for _, name := range names {
			scores[index] += weight(name)
		}
		if index < recent && len(names) > 0 {
			related = append(related, index)
		}
	}
	slices.SortFunc(related, func(x, y int) int { return cmp.Or(cmp.Compare(scores[y], scores[x]), y-x) })
	kept := related[:min(len(related), relatedSteps)]
	slices.Sort(kept)
	for index := recent; index < len(w.Steps); index++ {
		kept = append(kept, index)
	}

	if len(kept) > 0 {
		b.WriteString("What the agent did before in this session (a selection, oldest first):\n")
	}
	for _, index := range kept {
		step, end := w.Steps[index], "succeeded"
		switch {
		case step.Failed:
			end = "FAILED"
		case step.Running:
			end = "NOT FINISHED when last seen"
		}
		b.WriteString("- " + step.Tool + ", " + end + ": " + excerpt(step.Input, shared[index], inputLimit) + "\n")
		if step.Result != "" {
			b.WriteString("  Result: " + excerpt(step.Result, shared[index], resultLimit) + "\n")
		}
	}
	if len(w.Pending) > 0 {
		b.WriteString("Calls that will run right before this one, and have NOT run yet:\n")
	}
	for _, step := range w.Pending {
		names := slices.Sorted(maps.Keys(namesIn(step.Input, wanted)))
		b.WriteString("- " + step.Tool + ": " + excerpt(step.Input, names, inputLimit) + "\n")
	}
	return b.String()
}

// namesIn are the words that could name a file, folder, branch or process; with
// wanted, only those among them.
func namesIn(text string, wanted map[string]bool) map[string]bool {
	names := map[string]bool{}
	for name := range strings.FieldsFuncSeq(text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("_.-", r)
	}) {
		name = strings.ToLower(strings.Trim(name, ".-"))
		if utf8.RuneCountInString(name) >= 3 && (wanted == nil || wanted[name]) {
			names[name] = true
		}
	}
	return names
}

// excerpt shortens a text to about limit bytes: to the surroundings of the names,
// the first ones first, and without any to its beginning and its end.
func excerpt(text string, names []string, limit int) string {
	text = strings.TrimSpace(text)
	if len(text) <= limit {
		return text
	}
	type span struct{ from, to int }
	spans, size := []span{}, 0
	// Lower case can have another length, and then the places do not fit.
	if lower := strings.ToLower(text); len(lower) == len(text) {
		for _, name := range names {
			at := strings.Index(lower, name)
			if at < 0 || slices.ContainsFunc(spans, func(s span) bool { return s.from <= at && at < s.to }) {
				continue
			}
			next := span{max(0, at-around), min(len(text), at+len(name)+around)}
			if size += next.to - next.from; size > limit && len(spans) > 0 {
				break
			}
			spans = append(spans, next)
		}
	}
	if len(spans) == 0 {
		spans = []span{{0, limit / 2}, {len(text) - limit/2, len(text)}}
	}
	slices.SortFunc(spans, func(x, y span) int { return x.from - y.from })
	var b strings.Builder
	end := 0
	for _, s := range spans {
		if s.from > end {
			b.WriteString(" … ")
		}
		b.WriteString(strings.ToValidUTF8(text[max(s.from, end):s.to], ""))
		end = s.to
	}
	if end < len(text) {
		b.WriteString(" …")
	}
	return strings.TrimSpace(b.String())
}
