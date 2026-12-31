package model

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	mathrand "math/rand/v2"
	"time"
)

// Span is a stretch of time in which something ran.
type Span struct {
	StartedAt time.Time
	Duration  time.Duration
}

// Call is one answered model call. The failed tries before it and the waits
// between them are not in its span.
type Call struct {
	Span
	Model Reference
	// Usage is nil when the model did not say.
	Usage *Usage
	// CostUSD is nil when the usage or the price is unknown, or nothing is charged
	// per token.
	CostUSD *float64
	// FirstToken is how long the first output took; nil when none came.
	FirstToken *time.Duration
	// Account is the subscription login that answered.
	Account string
}

// Charge works out what the call cost; the price is nil when it is unknown.
func (c *Call) Charge(price *Price) {
	if price != nil && c.Usage != nil {
		cost := price.Cost(*c.Usage)
		c.CostUSD = &cost
	}
}

// streamIdleTimeout ends a call whose stream stopped sending events. A quiet
// stream never comes back on its own.
const streamIdleTimeout = 5 * time.Minute

// Ask makes one call. heard gets what arrives, and may be nil.
func Ask(ctx context.Context, client Client, request Request, heard func(StreamEvent) error) (*Response, *Call, error) {
	// A stream nobody reads any more has to end.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	call := &Call{Span: Span{StartedAt: time.Now()}}
	stream, err := client.Stream(ctx, request)
	if err != nil {
		return nil, nil, err
	}
	var response *Response
	ids := callIDs{}
	idle := time.NewTimer(streamIdleTimeout)
	defer idle.Stop()
	for {
		select {
		case event, ok := <-stream:
			if !ok {
				if response == nil {
					return nil, nil, errors.New("model stream ended without a response")
				}
				ids.complete(response)
				call.Duration = time.Since(call.StartedAt)
				call.Model, call.Usage, call.Account = response.Model, &response.Usage, response.Account
				return response, call, nil
			}
			idle.Reset(streamIdleTimeout)
			switch event.Type {
			case EventThinkingDelta, EventTextDelta, EventToolCallStart, EventToolCallDelta:
				if call.FirstToken == nil {
					took := time.Since(call.StartedAt)
					call.FirstToken = &took
				}
			case EventError:
				if event.Err == nil {
					event.Err = errors.New("model stream failed")
				}
				return nil, nil, event.Err
			case EventDone:
				if event.Response != nil {
					response = event.Response
				}
			}
			if event.Type == EventToolCallStart {
				event.ToolCallID = ids.began(event.ToolCallID)
			}
			if heard != nil {
				if err := heard(event); err != nil {
					return nil, nil, err
				}
			}
		case <-idle.C:
			return nil, nil, fmt.Errorf("model stream timed out after %s without an event", streamIdleTimeout)
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
	}
}

// callIDs names the tool calls that came without an id, as some providers send
// them. Results, approvals and the record go by the id, so it has to be unique in
// the whole session. They are kept in the order the calls began.
type callIDs []string

func (c *callIDs) began(id string) string {
	if id == "" {
		raw := make([]byte, 8)
		_, _ = rand.Read(raw)
		id = "call-" + hex.EncodeToString(raw)
	}
	*c = append(*c, id)
	return id
}

func (c *callIDs) complete(response *Response) {
	index := 0
	for _, part := range response.Message.Content {
		if part.ToolCall == nil {
			continue
		}
		if index == len(*c) {
			c.began(part.ToolCall.ID)
		}
		if part.ToolCall.ID == "" {
			part.ToolCall.ID = (*c)[index]
		}
		index++
	}
}

// RetryPolicy paces the retries of one model call.
type RetryPolicy struct {
	// MaxRetries bounds the retries, the first try not counted. Three
	// retries ride out a busy provider without hiding an outage.
	MaxRetries int
	BaseDelay  time.Duration
	MaxDelay   time.Duration
}

// DefaultRetry is the pacing a call gets without saying otherwise.
var DefaultRetry = RetryPolicy{MaxRetries: 3, BaseDelay: time.Second, MaxDelay: 30 * time.Second}

// delay spaces the attempts out exponentially and jitters them, so simultaneous
// callers do not line up to hit the provider together.
func (p RetryPolicy) delay(attempt int) time.Duration {
	delay := p.BaseDelay << (attempt - 1)
	if delay <= 0 || delay > p.MaxDelay {
		delay = p.MaxDelay
	}
	return min(time.Duration(float64(delay)*(0.8+0.4*mathrand.Float64())), p.MaxDelay)
}

// Retry does the work again after a temporary failure. waiting is told before
// each wait which retry follows, from 1, and may be nil.
func Retry(ctx context.Context, policy RetryPolicy, work func() error, waiting func(attempt int, delay time.Duration, cause error) error) error {
	for attempt := 0; ; attempt++ {
		err := work()
		if err == nil || ctx.Err() != nil || attempt == policy.MaxRetries || ClassifyFailure(err) != FailureRetryable {
			return err
		}
		delay := policy.delay(attempt + 1)
		if waiting != nil {
			if err := waiting(attempt+1, delay, err); err != nil {
				return err
			}
		}
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
