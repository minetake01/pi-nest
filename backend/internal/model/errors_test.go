package model

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/v2"
)

func TestClassifyFailure(t *testing.T) {
	overflow := &OverflowError{Err: errors.New("prompt is too long")}
	tests := []struct {
		name  string
		err   error
		class FailureClass
	}{
		{"caller cancel", context.Canceled, FailureAborted},
		{"caller deadline", context.DeadlineExceeded, FailureAborted},
		{"anthropic 429", &anthropic.Error{StatusCode: 429}, FailureRetryable},
		{"anthropic 500", &anthropic.Error{StatusCode: 500}, FailureRetryable},
		{"anthropic 401", &anthropic.Error{StatusCode: 401}, FailureAuth},
		{"anthropic 400", &anthropic.Error{StatusCode: 400}, FailureRequest},
		{"anthropic 413", &anthropic.Error{StatusCode: 413}, FailureOverflow},
		{"anthropic 429 with quota words", &anthropic.Error{StatusCode: 429, Message: "usage limit reached for your plan"}, FailureQuota},
		{"openai quota code", errors.New("insufficient_quota"), FailureQuota},
		{"billing words", errors.New("You have run out of budget"), FailureQuota},
		{"anthropic too long", errors.New("your prompt is too long for this model"), FailureOverflow},
		{"gateway 413 words", fmt.Errorf("413: request entity too large"), FailureOverflow},
		{"connection refused", errors.New("dial tcp: connection refused"), FailureRetryable},
		{"timeout words", errors.New("request timed out"), FailureRetryable},
		{"stream dropped", errors.New("stream ended before message_stop"), FailureRetryable},
		{"wrapped overflow stays overflow", fmt.Errorf("call failed: %w", overflow), FailureOverflow},
		{"unknown words", errors.New("something unusual happened"), FailureOther},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if class := ClassifyFailure(test.err); class != test.class {
				t.Fatalf("ClassifyFailure(%v) = %s, want %s", test.err, class, test.class)
			}
		})
	}
}
