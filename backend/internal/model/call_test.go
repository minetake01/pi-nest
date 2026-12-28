package model

import (
	"context"
	"errors"
	"testing"
	"time"
)

func complete(ctx context.Context, client Client, request Request) (Response, error) {
	response, _, err := Ask(ctx, client, request, nil)
	if err != nil {
		return Response{}, err
	}
	return *response, nil
}

type scripted []StreamEvent

func (s scripted) Stream(context.Context, Request) (<-chan StreamEvent, error) {
	events := make(chan StreamEvent, len(s))
	for _, event := range s {
		events <- event
	}
	close(events)
	return events, nil
}

func TestACallWithoutAnIDGetsOneThatNoOtherHas(t *testing.T) {
	seen := map[string]bool{}
	for range 2 {
		answer := &Response{Message: Message{Content: []Content{
			ToolCallContent(ToolCall{Name: "a"}), TextContent("x"), ToolCallContent(ToolCall{ID: "given", Name: "b"}), ToolCallContent(ToolCall{Name: "c"}),
		}}}
		// The last call is told of only at the end.
		stream := scripted{{Type: EventToolCallStart, ToolName: "a"}, {Type: EventToolCallStart, ToolCallID: "given"}, {Type: EventDone, Response: answer}}
		began := ""
		response, call, err := Ask(context.Background(), stream, Request{}, func(event StreamEvent) error {
			if event.ToolName == "a" {
				began = event.ToolCallID
			}
			return nil
		})
		if err != nil || call.FirstToken == nil || call.Usage == nil {
			t.Fatalf("call = %+v, %v", call, err)
		}
		ids := []string{}
		for _, part := range response.Message.Content {
			if part.ToolCall != nil {
				ids = append(ids, part.ToolCall.ID)
			}
		}
		if ids[0] != began || ids[1] != "given" || ids[2] == "" || seen[ids[0]] || seen[ids[2]] || ids[0] == ids[2] {
			t.Fatalf("ids = %q, began as %q", ids, began)
		}
		seen[ids[0]], seen[ids[2]] = true, true
	}
}

func TestOnlyATemporaryFailureIsTriedAgain(t *testing.T) {
	policy := RetryPolicy{MaxRetries: 2, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond}
	for failure, want := range map[string]int{"overloaded": 3, "insufficient_quota": 1} {
		tries, waits := 0, 0
		err := Retry(context.Background(), policy, func() error { tries++; return errors.New(failure) },
			func(int, time.Duration, error) error { waits++; return nil })
		if err == nil || tries != want || waits != want-1 {
			t.Errorf("%s: %d tries, %d waits, %v", failure, tries, waits, err)
		}
	}
}
