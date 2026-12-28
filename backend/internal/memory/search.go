package memory

import (
	"math"
	"regexp"
	"slices"
	"strings"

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
		tokens map[string]bool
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
		tokens := tokenize(text)
		for token := range tokens {
			frequency[token]++
		}
		total += math.Max(1, float64(len(tokens)))
		documents = append(documents, document{unit: unit, text: text, tokens: tokens})
	}
	const k1, b = 1.2, 0.75
	count := float64(len(documents))
	matches := documents[:0]
	for _, doc := range documents {
		length := math.Max(1, float64(len(doc.tokens)))
		for term := range terms {
			if !doc.tokens[term] && !strings.Contains(doc.text, term) {
				continue
			}
			found := float64(frequency[term])
			idf := math.Log((count-found+0.5)/(found+0.5) + 1)
			doc.score += idf * (k1 + 1) / (1 + k1*(1-b+b*length/(total/count)))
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
