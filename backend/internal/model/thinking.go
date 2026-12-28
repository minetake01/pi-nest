package model

import "slices"

const ThinkingOff = "off"

// ThinkingLevels are all there are, from the least thinking to the most. Every
// provider gets them in this order, however it names its own.
var ThinkingLevels = []string{ThinkingOff, "minimal", "low", "medium", "high", "xhigh", "max"}

func IsThinkingLevel(level string) bool { return slices.Contains(ThinkingLevels, level) }

// ThinkingLevelsOf lists the levels that make a difference to the model. What the
// catalog does not tell is not held back.
func (c Capabilities) ThinkingLevelsOf(reference Reference) []string {
	if !c.Thinking {
		return []string{ThinkingOff}
	}
	levels := c.ThinkingLevels
	if len(levels) == 0 {
		levels = ThinkingLevels
	}
	if CanStopThinking(reference) {
		return slices.Clone(levels)
	}
	return slices.DeleteFunc(slices.Clone(levels), func(level string) bool { return level == ThinkingOff })
}

// FitThinking is the level to ask the model for when a person chose the given
// one, perhaps for another model: the strongest it knows that is not above it,
// or else its weakest. It is empty for a model that does not think.
func (c Capabilities) FitThinking(reference Reference, level string) string {
	if !c.Thinking || level == "" {
		return ""
	}
	levels := c.ThinkingLevelsOf(reference)
	if len(levels) == 0 {
		return ""
	}
	fitting := levels[0]
	for _, known := range levels {
		if slices.Index(ThinkingLevels, known) <= slices.Index(ThinkingLevels, level) {
			fitting = known
		}
	}
	if fitting == ThinkingOff && level != ThinkingOff && len(levels) > 1 {
		// Who asked for some thinking gets the least there is.
		return levels[1]
	}
	return fitting
}

// CanStopThinking reports whether the level "off" is more than the least
// thinking the model does.
func CanStopThinking(reference Reference) bool {
	provider, ok := reference.provider()
	if !ok {
		return true
	}
	switch provider.wire {
	case wireAnthropic:
		return anthropicThinkingOf(reference.Model) != thinkingAlways
	case wireGoogle:
		return googleBudgetOf(reference.Model) == googleBudgetOrNone
	}
	return true
}

// reasoningOption is one way in which models.dev says a model can be told how
// much to think.
type reasoningOption struct {
	Type   string   `json:"type"`
	Values []string `json:"values,omitempty"`
	Min    *int     `json:"min,omitempty"`
}

// thinkingLevels is nil where the options do not name the levels.
func thinkingLevels(options []reasoningOption) []string {
	stops, named, budget := false, []string{}, false
	for _, option := range options {
		switch option.Type {
		case "toggle":
			stops = true
		case "effort":
			named = append(named, option.Values...)
		case "budget_tokens":
			budget = true
			stops = stops || option.Min != nil && *option.Min == 0
		}
	}
	stops = stops || slices.Contains(named, "none")
	levels := slices.DeleteFunc(slices.Clone(ThinkingLevels), func(level string) bool {
		if level == ThinkingOff {
			return !stops
		}
		return len(named) > 0 && !slices.Contains(named, level)
	})
	if len(named) == 0 && !budget {
		return nil
	}
	return levels
}
