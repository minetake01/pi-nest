package voice

import (
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/minetake01/pod-harness/backend/internal/model"
)

// maxTerms is what the model that takes the most can use.
const maxTerms = 1000

var (
	fence    = regexp.MustCompile("(?s)```.*?(?:```|$)")
	link     = regexp.MustCompile(`https?://\S+`)
	codeSpan = regexp.MustCompile("`([^`\n]{2,60})`")
	word     = regexp.MustCompile(`[A-Za-z][A-Za-z0-9]*(?:[._-][A-Za-z0-9]+)*`)
	katakana = regexp.MustCompile(`[ァ-ヴー]{5,}`)
	sayable  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*(?:[ ._-][A-Za-z0-9]+){0,3}$`)
	// opening are the words whose capital says only that a sentence begins.
	opening = regexp.MustCompile(`^(?:The|This|That|These|An?|In|On|If|It|Its|For|From|To|When|Where|Use|And|Or|But|No|Not|Only|You|Your|We)$`)
	// unsaid are what nobody dictates: environment variables, and digests or
	// time stamps, which are mostly digits.
	unsaid = regexp.MustCompile(`^[A-Z0-9]+(?:_[A-Z0-9]+)+$|^[0-9a-f]{7,}$|\d{4}|(?:\d[a-f]*){4}`)
)

// Source is a text to look for words in. A word of a text with twice the weight
// counts twice.
type Source struct {
	Text   string
	Weight float64
}

// Terms picks the words a speaker is likely to say that a model would misspell:
// names of code and products, not plain words. Names are what the place is
// known by; files are paths in it.
func Terms(sources []Source, names, files []string) []model.Term {
	scores := map[string]float64{}
	add := func(term string, score float64) {
		if len(term) >= 2 && len(term) <= 40 && !unsaid.MatchString(term) {
			scores[term] += score
		}
	}
	for _, name := range names {
		add(name, 1)
	}
	for _, source := range sources {
		for term, score := range distinctive(source.Text) {
			// A text that repeats a word says it is important, up to a point.
			add(term, source.Weight*min(score, 3))
		}
	}
	inFiles := map[string]float64{}
	for _, file := range files {
		for _, part := range strings.Split(path.Clean(strings.ReplaceAll(file, `\`, "/")), "/") {
			name, _, _ := strings.Cut(part, ".")
			if len(name) >= 4 && sayable.MatchString(name) && !strings.HasSuffix(name, "_test") {
				inFiles[name] += 0.01
			}
		}
	}
	for name, score := range inFiles {
		add(name, min(score, 0.1))
	}
	order := make([]string, 0, len(scores))
	for term := range scores {
		order = append(order, term)
	}
	sort.Slice(order, func(a, b int) bool {
		if scores[order[a]] != scores[order[b]] {
			return scores[order[a]] > scores[order[b]]
		}
		return order[a] < order[b]
	})
	terms := make([]model.Term, 0, min(len(order), maxTerms))
	for _, term := range order[:min(len(order), maxTerms)] {
		terms = append(terms, model.Term{Text: term})
	}
	return terms
}

func distinctive(text string) map[string]float64 {
	found := map[string]float64{}
	text = link.ReplaceAllString(fence.ReplaceAllString(text, "\n"), "\n")
	for _, span := range codeSpan.FindAllStringSubmatch(text, -1) {
		term := path.Base(strings.ReplaceAll(strings.TrimSpace(span[1]), `\`, "/"))
		if sayable.MatchString(term) {
			found[term]++
		}
	}
	text = codeSpan.ReplaceAllString(text, "`")
	words := word.FindAllStringIndex(text, -1)
	for index := 0; index < len(words); index++ {
		start, end := words[index][0], words[index][1]
		if opening.MatchString(text[start:end]) {
			continue
		}
		if !unicode.IsUpper(rune(text[start])) {
			if isName(text[start:end]) {
				found[text[start:end]]++
			}
			continue
		}
		// A name of several words is one term: "Memory Runner".
		parts := 1
		for ; parts < 3 && index+1 < len(words); parts++ {
			next := words[index+1]
			if text[end:next[0]] != " " || !unicode.IsUpper(rune(text[next[0]])) {
				break
			}
			end = next[1]
			index++
		}
		term := text[start:end]
		switch {
		case parts > 1 || isName(term):
			found[term]++
		case strings.ToUpper(term) == term:
			// A model knows most abbreviations.
			found[term] += 0.3
		case len(term) >= 3 && !startsSentence(text[:start]):
			found[term]++
		}
	}
	for _, term := range katakana.FindAllString(text, -1) {
		found[term] += 0.3
	}
	return found
}

// isName says that a word is written as no plain word is: with a capital after
// a small letter, with a digit, or in parts.
func isName(term string) bool {
	if strings.ContainsAny(term, "_.") {
		return true
	}
	lower, digit := false, false
	for _, r := range term {
		if unicode.IsUpper(r) && lower {
			return true
		}
		lower = lower || unicode.IsLower(r)
		digit = digit || unicode.IsDigit(r)
	}
	// CLIProxyAPI has its first small letter after several capitals.
	return digit || (lower && len(term) > 2 && unicode.IsUpper(rune(term[0])) && unicode.IsUpper(rune(term[1])))
}

// startsSentence says that a capital may come from the place of the word.
func startsSentence(before string) bool {
	before = strings.TrimRight(before, " \t*_>\"'(")
	return before == "" || strings.ContainsAny(before[len(before)-1:], ".!?:\n#-|`")
}
