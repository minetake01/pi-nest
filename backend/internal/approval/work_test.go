package approval

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/minetake01/pod-harness/backend/internal/model"
)

// shownFor is what the judge is given for a command.
func shownFor(t *testing.T, work *Work, command string) string {
	t.Helper()
	input := ""
	judge := &ModelJudge{Choose: func(_ context.Context, question model.DecisionQuestion) (model.DecisionAnswer, error) {
		input = question.Input
		return model.DecisionAnswer{Choice: noLoss}, nil
	}}
	if _, _, err := judge.Judge(context.Background(), Request{ToolName: "pwsh", Command: command, Work: work}); err != nil {
		t.Fatal(err)
	}
	return input
}

func TestTheJudgeSeesTheStepsThatNameWhatTheCommandNames(t *testing.T) {
	work := &Work{Asked: "tidy up", Steps: []Step{
		{Tool: "pwsh", Input: "Copy-Item -Recurse customers D:/backup", Result: "copied-it"},
		{Tool: "pwsh", Input: "Get-ChildItem", Result: "src\ncustomers\nREADME.md"},
	}}
	for i := range 100 {
		work.Steps = append(work.Steps, Step{Tool: "read", Input: fmt.Sprintf("unrelated-%d.go", i)})
	}
	input := shownFor(t, work, "Remove-Item -Recurse customers")
	for _, want := range []string{"tidy up", "D:/backup", "copied-it", "README.md", "unrelated-99.go", "Command: Remove-Item -Recurse customers"} {
		if !strings.Contains(input, want) {
			t.Errorf("%q is missing in:\n%s", want, input)
		}
	}
	if strings.Contains(input, "unrelated-50.go") {
		t.Errorf("a step that has nothing to do with the command is shown:\n%s", input)
	}
}

func TestTheJudgeSeesHowAStepEnded(t *testing.T) {
	input := shownFor(t, &Work{
		Steps: []Step{
			{Tool: "pwsh", Input: "copy one"},
			{Tool: "pwsh", Input: "copy two", Failed: true},
			{Tool: "pwsh", Input: "copy three", Running: true},
		},
		Pending: []Step{{Tool: "pwsh", Input: "remove the copy"}},
	}, "rm data")
	for _, want := range []string{"succeeded: copy one", "FAILED: copy two", "NOT FINISHED when last seen: copy three", "NOT run yet:\n- pwsh: remove the copy"} {
		if !strings.Contains(input, want) {
			t.Errorf("%q is missing in:\n%s", want, input)
		}
	}
}

func TestALongTextIsShownWhereItNamesTheThing(t *testing.T) {
	text := strings.Repeat("あいう ", 2000) + "backup of customers" + strings.Repeat(" えおか", 2000)
	short := excerpt(text, []string{"customers"}, 700)
	if !strings.Contains(short, "backup of customers") || len(short) > 800 || !utf8.ValidString(short) {
		t.Errorf("%d bytes: %s", len(short), short)
	}
	if short := excerpt("begin"+text+"end", nil, 700); !strings.HasPrefix(short, "begin") || !strings.HasSuffix(short, "end") || len(short) > 800 || !utf8.ValidString(short) {
		t.Errorf("%d bytes: %s", len(short), short)
	}
}
