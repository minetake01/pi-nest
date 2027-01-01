package agent

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"

	"github.com/minetake01/pod-harness/backend/internal/model"
	"github.com/minetake01/pod-harness/backend/internal/picture"
	"github.com/minetake01/pod-harness/backend/internal/snapshot"
	"github.com/minetake01/pod-harness/backend/internal/tools"
)

// withFittedImages is a message of the person whose images every provider takes.
// One that cannot be made so is refused, before it is in the history.
func withFittedImages(message model.Message) (model.Message, error) {
	message.Content = slices.Clone(message.Content)
	for at, part := range message.Content {
		if part.Image == nil {
			continue
		}
		fitted, _, err := picture.Fit(*part.Image)
		switch {
		case errors.Is(err, picture.ErrKind):
			return message, fmt.Errorf("画像 %s を渡せません: 使えるのは PNG、JPEG、GIF、WebP です", part.Image.Name)
		case errors.Is(err, picture.ErrDamaged):
			return message, fmt.Errorf("画像 %s を渡せません: ファイルが壊れています", part.Image.Name)
		case errors.Is(err, picture.ErrTooBig):
			return message, fmt.Errorf("画像 %s を渡せません: 縮小しても大きすぎます", part.Image.Name)
		case err != nil:
			return message, fmt.Errorf("画像 %s を渡せません: %w", part.Image.Name, err)
		}
		message.Content[at].Image = &fitted
	}
	return message, nil
}

// storeImage keeps the bytes once, when the image enters the session. The event
// log and the context log only refer to them.
func (a *Agent) storeImage(image *model.Image) error {
	digest, err := a.options.Snapshots.Put(image.Data)
	if err != nil {
		return fmt.Errorf("store image: %w", err)
	}
	image.SHA256 = digest.String()
	return nil
}

// withStoredImages is the message as it is recorded: a stored image is named by
// its digest.
func withStoredImages(message model.Message) model.Message {
	return referringTo(message, func(image model.Image) bool { return image.SHA256 != "" })
}

// referringTo leaves out the bytes of the images that are stored.
func referringTo(message model.Message, stored func(model.Image) bool) model.Message {
	refer := func(image model.Image) model.Image {
		if stored(image) {
			image.Data = nil
		}
		return image
	}
	message.Content = slices.Clone(message.Content)
	for at, part := range message.Content {
		if part.Image != nil {
			image := refer(*part.Image)
			message.Content[at].Image = &image
		}
		if part.ToolResult != nil && len(part.ToolResult.Images) > 0 {
			result := *part.ToolResult
			result.Images = slices.Clone(result.Images)
			for position, image := range result.Images {
				result.Images[position] = refer(image)
			}
			message.Content[at].ToolResult = &result
		}
	}
	return message
}

func (s *SessionStore) hasImage(image model.Image) bool {
	return image.SHA256 != "" && s.snapshots.Has(snapshot.Digest(image.SHA256))
}

// restoreImages puts back the bytes the journal only refers to. An image that is
// lost is said to be, so that the conversation can still go on.
func (s *SessionStore) restoreImages(message model.Message) {
	const lost = "[image not shown: its stored file is missing or damaged]"
	restore := func(image *model.Image) bool {
		if image.SHA256 == "" || len(image.Data) > 0 {
			return true
		}
		data, err := s.snapshots.Get(snapshot.Digest(image.SHA256))
		image.Data = data
		return err == nil
	}
	for at, part := range message.Content {
		if part.Image != nil && !restore(part.Image) {
			message.Content[at] = model.TextContent(lost)
		}
		if result := part.ToolResult; result != nil {
			kept := result.Images[:0]
			for _, image := range result.Images {
				if restore(&image) {
					kept = append(kept, image)
				} else {
					result.Text = strings.TrimSpace(result.Text + "\n" + lost)
				}
			}
			result.Images = kept
		}
	}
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
