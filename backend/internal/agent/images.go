package agent

import (
	"fmt"
	"slices"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"

	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/tools"
)

// storeImage keeps the bytes once, when the image enters the session. The log
// and the context snapshots only refer to them.
func (a *Agent) storeImage(image *model.Image) error {
	digest, err := a.options.Snapshots.Put(image.Data)
	if err != nil {
		return fmt.Errorf("store image: %w", err)
	}
	image.SHA256 = digest.String()
	return nil
}

// withStoredImages is the request as it is recorded: a stored image is named by
// its digest instead of being repeated with every model call.
func withStoredImages(request model.Request) model.Request {
	refer := func(image model.Image) model.Image {
		if image.SHA256 != "" {
			image.Data = nil
		}
		return image
	}
	request.Messages = slices.Clone(request.Messages)
	for index, message := range request.Messages {
		content := slices.Clone(message.Content)
		for at, part := range content {
			if part.Image != nil {
				image := refer(*part.Image)
				content[at].Image = &image
			}
			if part.ToolResult != nil && len(part.ToolResult.Images) > 0 {
				result := *part.ToolResult
				result.Images = slices.Clone(result.Images)
				for position, image := range result.Images {
					result.Images[position] = refer(image)
				}
				content[at].ToolResult = &result
			}
		}
		request.Messages[index].Content = content
	}
	return request
}

// answerParser reads Markdown the way the GUI shows it: HTML is plain text.
var answerParser = parser.NewParser(
	parser.WithBlockParsers(
		util.Prioritized(parser.NewSetextHeadingParser(), 100),
		util.Prioritized(parser.NewThematicBreakParser(), 200),
		util.Prioritized(parser.NewListParser(), 300),
		util.Prioritized(parser.NewListItemParser(), 400),
		util.Prioritized(parser.NewCodeBlockParser(), 500),
		util.Prioritized(parser.NewATXHeadingParser(), 600),
		util.Prioritized(parser.NewFencedCodeBlockParser(), 700),
		util.Prioritized(parser.NewBlockquoteParser(), 800),
		util.Prioritized(parser.NewParagraphParser(), 1000),
	),
	parser.WithInlineParsers(
		util.Prioritized(parser.NewCodeSpanParser(), 100),
		util.Prioritized(parser.NewLinkParser(), 200),
		util.Prioritized(parser.NewAutoLinkParser(), 300),
		util.Prioritized(parser.NewEmphasisParser(), 500),
	),
	parser.WithParagraphTransformers(parser.DefaultParagraphTransformers()...),
)

// shownImages reads the local images an answer shows, as they are now: the file
// may change later, and another PC never sees it. Each is named by the address
// the answer gives it.
func shownImages(answer, cwd string) []model.Image {
	source := []byte(answer)
	var images []model.Image
	seen := map[string]bool{}
	_ = ast.Walk(answerParser.Parse(text.NewReader(source)), func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		shown, ok := node.(*ast.Image)
		if !ok || !entering {
			return ast.WalkContinue, nil
		}
		address := string(util.ResolveEntityNames(util.ResolveNumericReferences(util.UnescapePunctuations(shown.Destination))))
		if seen[address] {
			return ast.WalkContinue, nil
		}
		seen[address] = true
		if image, ok := tools.ImageFile(cwd, address); ok {
			images = append(images, image)
		}
		return ast.WalkContinue, nil
	})
	return images
}
