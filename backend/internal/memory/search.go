package memory

import (
	"math"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

var (
	words    = regexp.MustCompile(`[a-z0-9_.-]{2,}`)
	katakana = regexp.MustCompile(`[ァ-ヶー]{2,}`)
	kanji    = regexp.MustCompile(`[一-龥]+`)
)

func normalize(value string) string {
	return strings.ToLower(norm.NFKC.String(value))
}

// tokenize needs no dictionary: ASCII words, katakana runs, and kanji runs
// with their 2-grams, so short Japanese and English queries both match. Text
// with none of those falls back to whitespace terms.
func tokenize(normalized string) map[string]bool {
	tokens := map[string]bool{}
	for _, pattern := range []*regexp.Regexp{words, katakana} {
		for _, match := range pattern.FindAllString(normalized, -1) {
			tokens[match] = true
		}
	}
	for _, match := range kanji.FindAllString(normalized, -1) {
		run := []rune(match)
		if len(run) >= 2 {
			tokens[match] = true
		}
		for index := 0; index+2 <= len(run); index++ {
			tokens[string(run[index:index+2])] = true
		}
	}
	if len(tokens) == 0 {
		for _, term := range strings.Fields(normalized) {
			tokens[term] = true
		}
	}
	return tokens
}

// has says whether a text contains a term. Nothing separates Japanese words, so
// theirs may stand anywhere. An ASCII term has to begin where a word does, and a
// short one to end there too: "in" does not match "admin".
func has(text, term string) bool {
	if strings.IndexFunc(term, func(r rune) bool { return r >= utf8.RuneSelf }) >= 0 {
		return strings.Contains(text, term)
	}
	inWord := func(at int) bool {
		return at >= 0 && at < len(text) && (text[at] >= 'a' && text[at] <= 'z' || text[at] >= '0' && text[at] <= '9')
	}
	for from := 0; ; {
		at := strings.Index(text[from:], term)
		if at < 0 {
			return false
		}
		start := from + at
		if !inWord(start-1) && (len(term) >= 4 || !inWord(start+len(term))) {
			return true
		}
		from = start + 1
	}
}

// rank scores units in the manner of BM25: rarer matched tokens count more,
// and a unit that contains the whole query ranks above partial matches.
func rank(units []StoredUnit, query string) []StoredUnit {
	normalized := strings.TrimSpace(normalize(query))
	terms := tokenize(normalized)
	if len(terms) == 0 {
		return []StoredUnit{}
	}
	type document struct {
		unit   StoredUnit
		text   string
		length float64
		terms  []string
		score  float64
	}
	documents := make([]document, 0, len(units))
	frequency := map[string]int{}
	total := 0.0
	for _, unit := range units {
		parts := []string{unit.Unit.Content}
		if unit.EditedAt == "" {
			// The words the user corrected must not lead to the memory.
			for _, source := range unit.Unit.Sources {
				parts = append(parts, source.Quote)
			}
		}
		text := normalize(strings.Join(parts, "\n"))
		doc := document{unit: unit, text: text, length: math.Max(1, float64(len(tokenize(text))))}
		for term := range terms {
			if has(text, term) {
				doc.terms = append(doc.terms, term)
				frequency[term]++
			}
		}
		total += doc.length
		documents = append(documents, doc)
	}
	const k1, b = 1.2, 0.75
	count := float64(len(documents))
	matches := documents[:0]
	for _, doc := range documents {
		for _, term := range doc.terms {
			found := float64(frequency[term])
			idf := math.Log((count-found+0.5)/(found+0.5) + 1)
			doc.score += idf * (k1 + 1) / (1 + k1*(1-b+b*doc.length/(total/count)))
		}
		if doc.score <= 0 {
			continue
		}
		if strings.Contains(doc.text, normalized) {
			doc.score += 2
		}
		matches = append(matches, doc)
	}
	slices.SortFunc(matches, func(left, right document) int {
		// Terms are summed in map order, so equal scores can differ in the last bits.
		if math.Abs(left.score-right.score) > 1e-9 {
			if left.score > right.score {
				return -1
			}
			return 1
		}
		return newestFirst(left.unit, right.unit)
	})
	result := make([]StoredUnit, 0, len(matches))
	for _, match := range matches {
		result = append(result, match.unit)
	}
	return result
}
