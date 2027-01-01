package approval

import (
	"context"
	"errors"
	"testing"

	"github.com/minetake01/pod-harness/backend/internal/model"
)

func TestModelJudgeFollowsTheDecisionModel(t *testing.T) {
	for _, test := range []struct {
		choice string
		err    error
		safe   bool
	}{
		{choice: "no_loss", safe: true},
		{choice: "local_loss"},
		{choice: "beyond_files"},
		{err: errors.New("unavailable")},
	} {
		judge := &ModelJudge{Choose: func(context.Context, model.DecisionQuestion) (model.DecisionAnswer, error) {
			return model.DecisionAnswer{Choice: test.choice}, test.err
		}}
		safe, _, err := judge.Judge(context.Background(), Request{ToolName: "bash", Command: "ls"})
		if safe != test.safe || !errors.Is(err, test.err) {
			t.Errorf("%+v: safe=%v err=%v", test, safe, err)
		}
	}
}
