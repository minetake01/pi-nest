package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"strings"
	"testing"

	"github.com/minetake01/pod-harness/backend/internal/model"
	"github.com/minetake01/pod-harness/backend/internal/tools"
)

var testModel = model.Reference{Backend: model.BackendDirect, Provider: model.ProviderOpenAI, Model: "gpt-test"}

func say(text string) model.Message {
	return model.Message{Role: model.RoleUser, Content: []model.Content{model.TextContent(text)}}
}

func used(response model.Response, tokens int) model.Response {
	response.Usage.TotalTokens = tokens
	return response
}

func toolCall(id string) model.Response {
	return model.Response{Model: testModel, StopReason: model.StopToolUse, Message: model.Message{
		Role: model.RoleAssistant, Content: []model.Content{model.ToolCallContent(model.ToolCall{ID: id, Name: "picture", Arguments: json.RawMessage(`{}`)})},
	}}
}

// onePixel is the smallest picture that every provider takes.
var onePixel = func() []byte {
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		panic(err)
	}
	return data.Bytes()
}()

type pictureTool struct{}

func (pictureTool) Name() string { return "picture" }
func (pictureTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: "picture", Parameters: json.RawMessage(`{}`)}
}
func (pictureTool) Execute(context.Context, json.RawMessage, *tools.Environment) (tools.Result, error) {
	return tools.Result{Text: "a chart", Images: []model.Image{{MIMEType: "image/png", Data: onePixel}}}, nil
}

func limitedAgent(t *testing.T, client *scriptedClient, sink Sink, limits *model.Capabilities) *Agent {
	agent, _, _ := newTestAgentWith(t, client, sink, tools.NewRegistry(pictureTool{}), nil)
	agent.options.Limits = func(model.Reference) *model.Capabilities { return limits }
	return agent
}

func allText(messages []model.Message) string {
	data, _ := json.Marshal(messages)
	return string(data)
}

func TestAFullContextIsCompactedInTheMiddleOfATurn(t *testing.T) {
	client := &scriptedClient{responses: []model.Response{
		used(toolCall("call-1"), 850), textResponse(testModel, "SUMMARY"), textResponse(testModel, "finished"),
	}}
	sink := &recordingSink{}
	agent := limitedAgent(t, client, sink, &model.Capabilities{Tools: true, Images: true, ContextWindow: 1000})
	session := NewSession("s", "n", t.TempDir(), nil, testModel)
	if _, err := agent.RunTurn(context.Background(), session, say("original request")); err != nil {
		t.Fatal(err)
	}
	if len(client.requests) != 3 {
		t.Fatalf("model calls = %d", len(client.requests))
	}
	next := allText(client.requests[2].Messages)
	if !strings.Contains(next, "SUMMARY") || strings.Contains(next, "original request") {
		t.Fatalf("request after compaction = %s", next)
	}
	if !strings.Contains(allText(session.Messages), "original request") {
		t.Fatal("compaction removed history")
	}
	for _, event := range sink.events {
		if event.Kind == EventCompaction && event.Text == "SUMMARY" {
			return
		}
	}
	t.Fatal("the compaction was not recorded")
}

func TestTheMessageThatTriggersCompactionIsKeptWordForWord(t *testing.T) {
	client := &scriptedClient{responses: []model.Response{
		used(textResponse(testModel, "first"), 900), textResponse(testModel, "SUMMARY"), textResponse(testModel, "second"),
	}}
	agent := limitedAgent(t, client, nil, &model.Capabilities{ContextWindow: 1000})
	session := NewSession("s", "n", t.TempDir(), nil, testModel)
	for _, text := range []string{"one", "exact new wish"} {
		if _, err := agent.RunTurn(context.Background(), session, say(text)); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Contains(allText(client.requests[1].Messages), "exact new wish") {
		t.Fatal("the new message went into the summary")
	}
	last := client.requests[2].Messages
	if len(last) != 2 || last[1].Content[0].Text != "exact new wish" {
		t.Fatalf("request after compaction = %s", allText(last))
	}
	if text := last[0].Content[0].Text; !strings.Contains(text, "<summary>\nSUMMARY\n</summary>") || !strings.Contains(text, "word for word") {
		t.Fatalf("the summary does not say what follows it: %s", text)
	}
}

func TestAnUnknownContextLengthIsNeverCompactedAutomatically(t *testing.T) {
	client := &scriptedClient{responses: []model.Response{used(toolCall("call-1"), 10_000_000), textResponse(testModel, "done")}}
	agent := limitedAgent(t, client, nil, &model.Capabilities{Tools: true})
	if _, err := agent.RunTurn(context.Background(), NewSession("s", "n", t.TempDir(), nil, testModel), say("go")); err != nil {
		t.Fatal(err)
	}
	if len(client.requests) != 2 {
		t.Fatalf("model calls = %d", len(client.requests))
	}
}

func answer(text string) model.Message {
	return model.Message{Role: model.RoleAssistant, Content: []model.Content{model.TextContent(text)}}
}

func toolResult(text string, images ...model.Image) model.Message {
	return model.Message{Role: model.RoleTool, Content: []model.Content{
		model.ToolResultContent(model.ToolResult{ToolCallID: "call-x", Text: text, Images: images}),
	}}
}

func TestTokensAreEstimatedByScript(t *testing.T) {
	// The last one has a byte of 0x80, the first that is not ASCII.
	for text, want := range map[string]int{"": 1, "abcd": 2, "日本語": 4, "abcd日本": 4, "。": 2} {
		if got := textTokens(text); got != want {
			t.Errorf("%q takes %d tokens, want %d", text, got, want)
		}
	}
}

func TestEveryPartOfAMessageCounts(t *testing.T) {
	picture := model.Image{MIMEType: "image/png", Data: []byte{1}}
	messages := []model.Message{
		say("abcd"), // 3: an empty text or thinking counts as 1
		{Role: model.RoleAssistant, Content: []model.Content{{Type: model.ContentThinking, Thinking: "abcd"}}}, // 3
		{Role: model.RoleUser, Content: []model.Content{model.ImageContent(picture)}},                          // 2 + 1600
		toolCallMessage("read", `{"path":"a"}`),                                                                // 2 + 4
		toolResult("abcd", picture, picture),                                                                   // 2 + 2 + 3200
	}
	if got := messageTokens(messages); got != 3+3+1602+6+3204 {
		t.Fatalf("tokens = %d", got)
	}
}

func TestOnlyWhatWasNotMeasuredIsEstimated(t *testing.T) {
	tool := model.ToolDefinition{Description: "abcd", Parameters: json.RawMessage(`{}`)}
	session := &Session{Messages: []model.Message{say("abcd"), say("abcd")}}
	request := model.Request{System: "abcd", Messages: session.Messages, Tools: []model.ToolDefinition{tool, tool}}
	const estimate = 2 + 2*3 + 2*3
	for _, c := range []struct{ tokens, messages, want int }{
		{0, 0, estimate},
		{100, 1, 103},
		{100, 2, 100},
		{100, 3, estimate}, // measured on messages that are gone
	} {
		session.MeasuredTokens, session.MeasuredMessages = c.tokens, c.messages
		if got := session.contextTokens(request); got != c.want {
			t.Errorf("%d tokens measured for %d messages: %d, want %d", c.tokens, c.messages, got, c.want)
		}
	}
}

func TestTheContextStartsAfterTheLastSummary(t *testing.T) {
	session := &Session{Messages: []model.Message{say("a"), say("b"), say("c")}}
	for start, want := range map[int]int{0: 3, 1: 2, 2: 1, 3: 3, 4: 3} {
		session.ContextStart = start
		if got := len(contextMessages(session)); got != want {
			t.Errorf("a start at %d gives %d messages, want %d", start, got, want)
		}
	}
}

func TestRoomIsLeftBeforeTheContextIsFull(t *testing.T) {
	if got := compactionThreshold(nil); got != 0 {
		t.Errorf("no limits: %d", got)
	}
	for window, want := range map[int]int{0: 0, 16_000: 12_800, 33_000: 26_400, 64_000: 51_200, 128_000: 102_400, 200_000: 167_232, 1_000_000: 900_000} {
		if got := compactionThreshold(&model.Capabilities{ContextWindow: window}); got != want {
			t.Errorf("a window of %d is compacted at %d, want %d", window, got, want)
		}
	}
}

func TestTheOutputLimitFitsBesideTheInput(t *testing.T) {
	if got := fittedOutput(nil, 100); got != 0 {
		t.Errorf("no limits: %d", got)
	}
	for _, c := range []struct{ window, limit, input, want int }{
		{0, 8000, 50_000, 8000},              // unknown window
		{100_000, 0, 50_000, 0},              // no limit is asked for
		{100_000, 8000, 50_000, 8000},        // it fits
		{100_000, 8000, 92_000, 6000},        // a quarter of the room is kept free
		{400_000, 300_000, 0, 300_000},       // it fits
		{400_000, 300_000, 200_000, 167_232}, // 32768 are kept free
		{100_000, 8000, 99_000, 1024},
		{100_000, 8000, 150_000, 1024},
		{100_000, 500, 150_000, 500},
	} {
		limits := &model.Capabilities{ContextWindow: c.window, MaxOutputTokens: c.limit}
		if got := fittedOutput(limits, c.input); got != c.want {
			t.Errorf("%d of input in a window of %d: %d of %d, want %d", c.input, c.window, got, c.limit, c.want)
		}
	}
}

func TestASummaryIsOfferedWhatItsOwnInputLeaves(t *testing.T) {
	long := strings.Repeat("x", 4*8000)
	instruction := textTokens(summaryInstruction)
	for name, c := range map[string]struct{ tokens, want int }{
		// 3 tokens of the measured context are kept and not summarized.
		"measured": {8000, 2000 + 3 - instruction - (2000+3-instruction)/4},
		// Only the clipped messages count, not what was measured.
		"clipped": {9600, 5000},
	} {
		client := &scriptedClient{responses: []model.Response{textResponse(testModel, "SUMMARY")}}
		limits := &model.Capabilities{ContextWindow: 10_000, MaxOutputTokens: 5000}
		agent := limitedAgent(t, client, nil, limits)
		session := NewSession("s", "n", t.TempDir(), nil, testModel)
		session.Messages = []model.Message{say("go"), toolCallMessage("read", `{}`), toolResult(long), answer("done"), say("abcd")}
		session.MeasuredTokens, session.MeasuredMessages = c.tokens, len(session.Messages)
		request := model.Request{Messages: session.Messages, MaxOutputTokens: 1}
		if err := agent.compact(context.Background(), session, request, limits, session.Messages[4:]); err != nil {
			t.Fatal(err)
		}
		if got := client.requests[0].MaxOutputTokens; got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}
}

func TestTheContextIsCompactedFromTheThresholdOn(t *testing.T) {
	for tokens, want := range map[int]bool{799: false, 800: true} {
		client := &scriptedClient{responses: []model.Response{textResponse(testModel, "SUMMARY")}}
		limits := &model.Capabilities{ContextWindow: 1000}
		agent := limitedAgent(t, client, nil, limits)
		session := NewSession("s", "n", t.TempDir(), nil, testModel)
		session.Messages = []model.Message{say("go"), answer("done"), say("on")}
		session.MeasuredTokens, session.MeasuredMessages = tokens, len(session.Messages)
		compacted, err := agent.compactIfFull(context.Background(), session, model.Request{Messages: session.Messages}, limits)
		if err != nil || compacted != want {
			t.Errorf("%d of 1000 tokens: compacted = %v, err = %v", tokens, compacted, err)
		}
	}
}

func TestOnlyResultsWithImagesSayThatOneIsMissing(t *testing.T) {
	shown := withoutImages([]model.Message{toolResult("plain"), toolResult("chart", model.Image{MIMEType: "image/png"})})
	if got := shown[0].Content[0].ToolResult.Text; got != "plain" {
		t.Errorf("a result without images = %q", got)
	}
	if got := shown[1].Content[0].ToolResult; len(got.Images) != 0 || !strings.HasPrefix(got.Text, "chart\n[image not shown") {
		t.Errorf("a result with an image = %+v", got)
	}
}

func TestLongResultsAreClippedByCharacters(t *testing.T) {
	fits := strings.Repeat("あ", clippedResult)
	short := clipped([]model.Message{toolResult(fits), toolResult(fits + "い")})
	if got := short[0].Content[0].ToolResult.Text; got != fits {
		t.Errorf("a result that fits was changed: %d bytes", len(got))
	}
	if got := short[1].Content[0].ToolResult.Text; !strings.HasPrefix(got, fits+"\n[") || strings.Contains(got, "い") {
		t.Errorf("a result that is too long was not clipped: %d bytes", len(got))
	}
}

func TestACompactionAskedForSummarizesEverything(t *testing.T) {
	long := strings.Repeat("x", clippedResult+1)
	for _, c := range []struct {
		window, tokens int
		clipped        bool
	}{{1000, 950, false}, {1000, 951, true}, {0, 951, false}} {
		client := &scriptedClient{responses: []model.Response{textResponse(testModel, "SUMMARY")}}
		agent := limitedAgent(t, client, nil, &model.Capabilities{Tools: true, Images: true, ContextWindow: c.window})
		session := NewSession("s", "n", t.TempDir(), nil, testModel)
		if err := agent.Compact(context.Background(), session); err == nil {
			t.Fatal("an empty context was compacted")
		}
		session.Messages = []model.Message{
			say("the task"),
			{Role: model.RoleAssistant, Content: []model.Content{{Type: model.ContentThinking, Thinking: "a thought"}, model.TextContent("a word")}},
			toolCallMessage("read", `{"path":"a.txt"}`), toolResult(long),
			toolCallMessage("read", `{}`), toolResult("no path"),
			toolCallMessage("edit", `{"path":"b.txt"}`), toolResult("edited"),
		}
		session.MeasuredTokens, session.MeasuredMessages = c.tokens, len(session.Messages)
		if err := agent.Compact(context.Background(), session); err != nil {
			t.Fatal(err)
		}
		asked := allText(client.requests[0].Messages)
		if !strings.Contains(asked, "a word") || strings.Contains(asked, "a thought") == c.clipped {
			t.Errorf("the summary is made of %s", asked)
		}
		if strings.Contains(asked, long) == c.clipped {
			t.Errorf("%d tokens in a window of %d: clipped = %v", c.tokens, c.window, !c.clipped)
		}
		left := contextMessages(session)
		if len(left) != 1 || len(session.Messages) != 9 {
			t.Fatalf("%d of %d messages are left in the context", len(left), len(session.Messages))
		}
		text := left[0].Content[0].Text
		if !strings.Contains(text, "SUMMARY\n\n<read-files>\na.txt\n</read-files>\n\n<modified-files>\nb.txt\n</modified-files>") || !strings.Contains(text, "continue it from here") {
			t.Errorf("the context goes on from %s", text)
		}
	}
}

func TestKeptWindowHoldsRecentWork(t *testing.T) {
	// weighing is a message of that many tokens.
	weighing := func(tokens int) model.Message { return answer(strings.Repeat("x", 4*(tokens-2))) }
	repeated := func(count, tokens int) (messages []model.Message) {
		for range count {
			messages = append(messages, weighing(tokens))
		}
		return append(messages, say("abcd")) // 3 tokens
	}
	for name, c := range map[string]struct {
		messages []model.Message
		want     int
	}{
		"three of 6000 fit into 20000":  {repeated(10, 6000), 7},
		"exactly 20000 fit":             {[]model.Message{weighing(50_000), weighing(keepRecentTokens - 3), say("abcd")}, 1},
		"half of the context may stay":  {repeated(3, 3), 2},
		"more than half may not":        {repeated(4, 3), 3},
		"a result stays with its call":  {[]model.Message{say("old"), toolCallMessage("write", `{"content":"`+strings.Repeat("x", 100_000)+`"}`), toolResult("ok"), say("abcd")}, 1},
		"nothing said, nothing is kept": {repeated(3, 3)[:3], 3},
	} {
		if got := new(Agent).keptWindow(c.messages); got != c.want {
			t.Errorf("%s: the cut is at %d, want %d", name, got, c.want)
		}
	}
}

func toolCallMessage(name, args string) model.Message {
	return model.Message{Role: model.RoleAssistant, Content: []model.Content{
		model.ToolCallContent(model.ToolCall{ID: "call-x", Name: name, Arguments: json.RawMessage(args)}),
	}}
}

func TestKeptWindowKeepsPairsTogether(t *testing.T) {
	messages := []model.Message{
		say("old"),
		toolCallMessage("read", `{"path":"a.txt"}`),
		{Role: model.RoleTool, Content: []model.Content{model.ToolResultContent(model.ToolResult{ToolCallID: "call-x"})}},
	}
	keep := new(Agent).keptWindow(messages)
	callKept, resultKept := keep <= 1, keep <= 2
	if callKept != resultKept {
		t.Fatalf("the cut at %d separates the call from its result", keep)
	}
}

func TestOnlyThePersonsWordsStayWhateverTheyWeigh(t *testing.T) {
	added := func(origin model.Origin, tokens int) model.Message {
		message := say(strings.Repeat("x", 4*tokens))
		message.Origin = origin
		return message
	}
	work := answer(strings.Repeat("x", 4*30_000))
	for name, c := range map[string]struct {
		messages []model.Message
		want     int
	}{
		"a long note after the work goes into the summary": {[]model.Message{say("old"), work, added(model.OriginJob, 25_000)}, 3},
		"a short one stays":                            {[]model.Message{say("old"), work, added(model.OriginJob, 100)}, 2},
		"what came along with the words stays":         {[]model.Message{say("old"), work, say("new"), added(model.OriginSkill, 25_000)}, 2},
		"what came before them does not count as said": {[]model.Message{say("old"), work, added(model.OriginJob, 25_000), say("new")}, 3},
	} {
		if got := new(Agent).keptWindow(c.messages); got != c.want {
			t.Errorf("%s: the cut is at %d, want %d", name, got, c.want)
		}
	}
}

func TestKeptWindowKeepsThePersonsWords(t *testing.T) {
	messages := []model.Message{say("old work"), {Role: model.RoleAssistant, Content: []model.Content{model.TextContent("an answer")}}, say("exact new wish")}
	if keep := new(Agent).keptWindow(messages); keep != 2 {
		t.Fatalf("the cut at %d leaves the person's words to the summary", keep)
	}
}

func TestASummaryKeepsItsStructureAndTheFileLists(t *testing.T) {
	client := &scriptedClient{responses: []model.Response{
		used(toolCall("call-1"), 850),
		textResponse(testModel, "## Goal\nbuild it"),
		textResponse(testModel, "finished"),
	}}
	sink := &recordingSink{}
	agent := limitedAgent(t, client, sink, &model.Capabilities{Tools: true, Images: true, ContextWindow: 1000})
	session := NewSession("s", "n", t.TempDir(), nil, testModel)
	session.Messages = append(session.Messages, say("earlier"), toolCallMessage("read", `{"path":"a.txt"}`))
	if _, err := agent.RunTurn(context.Background(), session, say("original request")); err != nil {
		t.Fatal(err)
	}
	summaryRequest := client.requests[1]
	instruction := summaryRequest.Messages[len(summaryRequest.Messages)-1].Content[0].Text
	if !strings.Contains(instruction, "## Goal") || !strings.Contains(instruction, "do not call tools") {
		t.Fatalf("the summary was asked for in no structured shape: %s", instruction)
	}
	for _, event := range sink.events {
		if event.Kind == EventCompaction {
			if !strings.Contains(event.Text, "<read-files>\na.txt\n</read-files>") {
				t.Fatalf("the summary carries no file list: %s", event.Text)
			}
			return
		}
	}
	t.Fatal("the compaction was not recorded")
}

func TestASummaryThatTriesToCallAToolFails(t *testing.T) {
	calling := model.Response{Model: testModel, StopReason: model.StopToolUse, Message: model.Message{
		Role: model.RoleAssistant, Content: []model.Content{model.ToolCallContent(model.ToolCall{ID: "s1", Name: "picture", Arguments: json.RawMessage(`{}`)})},
	}}
	client := &scriptedClient{responses: []model.Response{
		used(toolCall("call-1"), 850),
		used(calling, 100),
	}}
	agent := limitedAgent(t, client, nil, &model.Capabilities{Tools: true, Images: true, ContextWindow: 1000})
	session := NewSession("s", "n", t.TempDir(), nil, testModel)
	if _, err := agent.RunTurn(context.Background(), session, say("go")); err == nil {
		t.Fatal("a summary that calls a tool became a checkpoint")
	}
}

func TestACutSummaryIsNotACheckpoint(t *testing.T) {
	cut := textResponse(testModel, "half a summary")
	cut.StopReason = model.StopMaxTokens
	client := &scriptedClient{responses: []model.Response{
		used(toolCall("call-1"), 850),
		used(cut, 100),
	}}
	agent := limitedAgent(t, client, nil, &model.Capabilities{Tools: true, Images: true, ContextWindow: 1000})
	session := NewSession("s", "n", t.TempDir(), nil, testModel)
	if _, err := agent.RunTurn(context.Background(), session, say("go")); err == nil {
		t.Fatal("a summary cut at the token cap became a checkpoint")
	}
}

func TestATurnHasNoStepLimit(t *testing.T) {
	client := &scriptedClient{}
	for range 200 {
		client.responses = append(client.responses, toolCall("call"))
	}
	client.responses = append(client.responses, textResponse(testModel, "done"))
	agent := limitedAgent(t, client, nil, nil)
	if stop, err := agent.RunTurn(context.Background(), NewSession("s", "n", t.TempDir(), nil, testModel), say("go")); err != nil || stop != model.StopEndTurn {
		t.Fatalf("stop = %q, err = %v", stop, err)
	}
}

func TestARequestStaysWithinWhatTheModelCanDo(t *testing.T) {
	client := &scriptedClient{responses: []model.Response{toolCall("call-1"), textResponse(testModel, "seen"), textResponse(testModel, "blind")}}
	limits := &model.Capabilities{Tools: true, Images: true, Thinking: true, MaxOutputTokens: 77}
	agent := limitedAgent(t, client, nil, limits)
	session := NewSession("s", "n", t.TempDir(), nil, testModel)
	session.ThinkingLevel = "high"
	if _, err := agent.RunTurn(context.Background(), session, say("go")); err != nil {
		t.Fatal(err)
	}
	seen := client.requests[1]
	if seen.MaxOutputTokens != 77 || seen.ThinkingLevel != "high" || len(seen.Tools) != 1 || len(seen.Messages[2].Content[0].ToolResult.Images) != 1 {
		t.Fatalf("request = %+v", seen)
	}

	*limits = model.Capabilities{}
	if _, err := agent.RunTurn(context.Background(), session, say("again")); err != nil {
		t.Fatal(err)
	}
	blind := client.requests[2]
	result := blind.Messages[2].Content[0].ToolResult
	if blind.ThinkingLevel != "" || len(blind.Tools) != 0 || len(result.Images) != 0 || !strings.Contains(result.Text, "cannot see images") {
		t.Fatalf("request = %+v, result = %+v", blind, result)
	}
	picture := model.Message{Content: []model.Content{model.ImageContent(model.Image{MIMEType: "image/png", Data: onePixel})}}
	if _, err := agent.RunTurn(context.Background(), session, picture); err == nil {
		t.Fatal("an image was sent to a model that cannot see it")
	}
}
