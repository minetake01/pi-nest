package model

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
)

type anthropicThinking int

const (
	// thinkingSwitchable models take an effort and can be told not to think.
	thinkingSwitchable anthropicThinking = iota
	// thinkingAlways models take an effort and refuse to be told not to think.
	thinkingAlways
	// thinkingBudget models take a number of tokens.
	thinkingBudget
)

var claudeVersion = regexp.MustCompile(`claude-([a-z]+)-(\d+)(?:[-.](\d{1,2}))?(?:\D|$)`)

// anthropicThinkingOf goes by the name, because a model behind a compatible
// endpoint is in no catalog. Only finished generations are listed: a Claude
// that is not known yet is taken to be like the newest ones.
func anthropicThinkingOf(model string) anthropicThinking {
	model = strings.ToLower(model)
	if !strings.Contains(model, "claude") {
		return thinkingSwitchable
	}
	if strings.Contains(model, "claude-3") {
		return thinkingBudget
	}
	match := claudeVersion.FindStringSubmatch(model)
	if match == nil {
		return thinkingAlways
	}
	major, _ := strconv.Atoi(match[2])
	minor, _ := strconv.Atoi(match[3])
	switch {
	case major < 4 || major == 4 && minor <= 6:
		return thinkingBudget
	case major == 4:
		return thinkingSwitchable
	}
	switch match[1] + " " + match[2] + "." + strconv.Itoa(minor) {
	case "opus 5.0", "sonnet 5.0", "haiku 5.5":
		return thinkingSwitchable
	}
	return thinkingAlways
}

// CanStopThinking reports whether the level "off" is more than the least
// thinking the model does.
func CanStopThinking(reference Reference) bool {
	if reference.Backend != BackendDirect ||
		reference.Provider != ProviderAnthropic && reference.Provider != ProviderAnthropicCompatible {
		return true
	}
	return anthropicThinkingOf(reference.Model) != thinkingAlways
}

func applyAnthropicThinking(params *anthropic.MessageNewParams, request Request) {
	if request.ThinkingLevel == "" {
		return
	}
	mode := anthropicThinkingOf(request.Model.Model)
	off := request.ThinkingLevel == "off"
	switch {
	case mode == thinkingBudget:
		if !off {
			applyAnthropicBudget(params, request)
		}
		return
	case off && mode == thinkingSwitchable:
		// Leaving the field out would let most of them think.
		params.Thinking = anthropic.ThinkingConfigParamUnion{OfDisabled: &anthropic.ThinkingConfigDisabledParam{}}
		return
	}
	adaptive := &anthropic.ThinkingConfigAdaptiveParam{}
	if !off {
		// By default the newer models keep even the summary to themselves.
		adaptive.Display = anthropic.ThinkingConfigAdaptiveDisplaySummarized
	}
	params.Thinking = anthropic.ThinkingConfigParamUnion{OfAdaptive: adaptive}
	params.OutputConfig.Effort = anthropicEffort(request.ThinkingLevel)
	if request.MaxOutputTokens <= 0 {
		// Thinking and answer share the limit.
		params.MaxTokens = 32000
	}
}

func applyAnthropicBudget(params *anthropic.MessageNewParams, request Request) {
	budget := anthropicThinkingBudget(request.ThinkingLevel)
	if request.MaxOutputTokens > 0 {
		// The limit was asked for, so thinking has to fit into half of it.
		budget = min(budget, params.MaxTokens/2)
	} else if params.MaxTokens <= budget {
		params.MaxTokens = budget + 1024
	}
	// Anthropic accepts no thinking budget below 1024 tokens.
	if budget >= 1024 {
		params.Thinking = anthropic.ThinkingConfigParamUnion{
			OfEnabled: &anthropic.ThinkingConfigEnabledParam{BudgetTokens: budget},
		}
	}
}

func anthropicEffort(level string) anthropic.OutputConfigEffort {
	switch level {
	case "off", "minimal":
		return anthropic.OutputConfigEffortLow
	default:
		return anthropic.OutputConfigEffort(level)
	}
}

func anthropicThinkingBudget(level string) int64 {
	switch level {
	case "minimal":
		return 1024
	case "low":
		return 2048
	case "medium":
		return 4096
	case "high":
		return 8192
	case "xhigh":
		return 16384
	case "max":
		return 32768
	default:
		return 4096
	}
}
