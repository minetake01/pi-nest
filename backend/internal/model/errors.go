package model

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/openai/openai-go/v4"
)

// FailureClass says why a model call failed. The class decides what a caller
// can do: wait and try again, recover by compacting, or give up. The class is
// decided by the typed SDK errors first and the words the provider answered
// with second, because gateways answer in their own words.
type FailureClass string

const (
	// FailureRetryable is temporary: another attempt can succeed.
	FailureRetryable FailureClass = "retryable"
	// FailureOverflow means the request did not fit the model's context.
	// Retrying unchanged repeats the failure; the caller recovers by
	// compacting the conversation.
	FailureOverflow FailureClass = "context_overflow"
	// FailureQuota is an exhausted plan, budget or billing limit. It resets
	// after hours, not seconds, so waiting a little is pointless.
	FailureQuota FailureClass = "quota"
	// FailureAuth is a refused credential.
	FailureAuth FailureClass = "auth"
	// FailureRequest is a refused request. Retrying unchanged repeats it.
	FailureRequest FailureClass = "request"
	// FailureAborted says the caller, not the model, ended the call.
	FailureAborted FailureClass = "aborted"
	// FailureOther is anything the classes above do not cover.
	FailureOther FailureClass = "other"
)

// OverflowError marks a call the model refused as too large for its context.
// The caller recovers by compacting and trying again, so the failed call is
// kept apart from an ordinary failure.
type OverflowError struct{ Err error }

func (e *OverflowError) Error() string {
	if e.Err == nil {
		return "the request did not fit the model's context"
	}
	return e.Err.Error()
}

func (e *OverflowError) Unwrap() error { return e.Err }

// IsOverflow reports whether the model refused the request for its context.
func IsOverflow(err error) bool {
	var overflow *OverflowError
	return errors.As(err, &overflow)
}

func wordPattern(phrase ...string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)(?:` + strings.Join(phrase, `|`) + `)`)
}

var (
	overflowWords = wordPattern(
		`prompt is too long`,
		`context[_ ](?:length|window)[_ ]?(?:exceeded|full)`,
		`context_length_exceeded`,
		`model_context_window_exceeded`,
		`(?:maximum|max(?:imum)?) context length`,
		`(?:input|prompt|conversation)[^\n]{0,40}exceed[^\n]{0,40}(?:context|token)`,
		`exceeds? the (?:model's? )?context (?:length|window)`,
		`request (?:body|entity) too large`,
		`payload too large`,
		`too many (?:input )?tokens`,
		`input length and [^\n]{0,20}max_tokens[^\n]{0,20}exceed context limit`,
		`reduce the (?:length|number) of (?:the )?(?:messages|input|conversation)`,
	)
	quotaWords = wordPattern(
		`insufficient_quota`,
		`quota exceeded`,
		`out of budget`,
		`usage limit`,
		`plan limit`,
		`out of credits?`,
		`insufficient credits?`,
		`available balance`,
		`billing`,
	)
	authWords = wordPattern(
		`unauthorized`,
		`invalid api key`,
		`incorrect api key`,
		`authentication`,
	)
	retryableWords = wordPattern(
		`overloaded`,
		`server_busy`,
		`at capacity`,
		`high demand`,
		`rate.?limit`,
		`too many requests`,
		`throttl`,
		`\b(?:429|500|502|503|504|520|524|525|529)\b`,
		`server.?error`,
		`internal.?error`,
		`bad gateway`,
		`service.?unavailable`,
		`temporarily.?unavailable`,
		`provider.?returned.?(?:an.?)?error`,
		`upstream`,
		`timeout`,
		`timed.?out`,
		`connection.?(?:refused|reset|closed|error|lost)`,
		`connection reset by peer`,
		`\b(?:ECONNRESET|ECONNABORTED|ECONNREFUSED|ETIMEDOUT|EPIPE|ENOTFOUND|EAI_AGAIN)\b`,
		`socket hang up`,
		`fetch failed`,
		`ended without`,
		`stream ended before`,
		`premature close`,
		`terminated`,
		`empty response`,
		`try your request again`,
		`please retry`,
		`retry your request`,
		`api_error`,
	)
)

// statusOf reads the HTTP status the typed SDK errors carry. Providers without
// a typed error are classified by their words alone.
func statusOf(err error) int {
	var anthropicErr *anthropic.Error
	if errors.As(err, &anthropicErr) {
		return anthropicErr.StatusCode
	}
	var openaiErr *openai.Error
	if errors.As(err, &openaiErr) {
		return openaiErr.StatusCode
	}
	var coded interface{ Code() int }
	if errors.As(err, &coded) {
		if code := coded.Code(); code >= 100 && code <= 599 {
			return code
		}
	}
	return 0
}

// ClassifyFailure names the failure a model call died of.
func ClassifyFailure(err error) FailureClass {
	if err == nil {
		return FailureOther
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return FailureAborted
	}
	message := failureMessage(err)
	status := statusOf(err)
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return FailureAuth
	case http.StatusRequestEntityTooLarge:
		return FailureOverflow
	}
	if overflowWords.MatchString(message) {
		return FailureOverflow
	}
	if quotaWords.MatchString(message) {
		return FailureQuota
	}
	if authWords.MatchString(message) {
		return FailureAuth
	}
	if status != 0 {
		if status == http.StatusTooManyRequests || status >= 500 {
			return FailureRetryable
		}
		return FailureRequest
	}
	if retryableWords.MatchString(message) {
		return FailureRetryable
	}
	return FailureOther
}

// Refused says that the provider will not take the request as it is, however
// often it is sent.
func Refused(err error) bool {
	class := ClassifyFailure(err)
	return class == FailureRequest || class == FailureOverflow
}

// failureMessage collects the words of a failure. The typed SDK errors carry
// the provider's answer in fields their Error method may leave out.
func failureMessage(err error) string {
	message := err.Error()
	appendField := func(text string) {
		if text != "" && !strings.Contains(message, text) {
			message += "\n" + text
		}
	}
	var anthropicErr *anthropic.Error
	if errors.As(err, &anthropicErr) {
		appendField(anthropicErr.Message)
	}
	var openaiErr *openai.Error
	if errors.As(err, &openaiErr) {
		appendField(openaiErr.Message)
	}
	return message
}
