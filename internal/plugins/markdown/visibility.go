package markdown

import (
	"html/template"
	"regexp"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

type Visibility string

const (
	ReplyVisible Visibility = "reply"
	LikeVisible  Visibility = "like"
	LoginVisible Visibility = "login"
)

const VisibilityOpenPattern = `(?i)\[(reply|hide|like|login)\]`

var visibilityOpen = regexp.MustCompile(VisibilityOpenPattern)
var visibilityTag = regexp.MustCompile(`(?i)\[(/?)(reply|hide|like|login)\]`)

type VisiblePart struct {
	Text       string
	Visibility Visibility
	Children   []VisiblePart
}

// VisibilityParts returns nil for ordinary Markdown. Matching blocks can be nested.
// An unfinished block protects the rest of the source until the author closes it.
func VisibilityParts(source string) []VisiblePart {
	if !visibilityOpen.MatchString(source) {
		return nil
	}
	ignored := markdownCodeRanges(source)
	var root VisiblePart
	stack := []*VisiblePart{&root}
	previous, codeIndex := 0, 0
	for _, match := range visibilityTag.FindAllStringSubmatchIndex(source, -1) {
		start, end := match[0], match[1]
		for codeIndex < len(ignored) && ignored[codeIndex].Stop <= start {
			codeIndex++
		}
		if codeIndex < len(ignored) && ignored[codeIndex].Start <= start || escapedDelimiter(source, start) {
			continue
		}
		kind := Visibility(strings.ToLower(source[match[4]:match[5]]))
		if kind == "hide" {
			kind = ReplyVisible
		}
		part := stack[len(stack)-1]
		closing := match[2] != match[3]
		if closing && part.Visibility != kind || !closing && end < len(source) && strings.ContainsRune("(:", rune(source[end])) {
			continue
		}
		if previous < start {
			part.Children = append(part.Children, VisiblePart{Text: source[previous:start]})
		}
		if closing {
			stack = stack[:len(stack)-1]
		} else {
			part.Children = append(part.Children, VisiblePart{Visibility: kind})
			stack = append(stack, &part.Children[len(part.Children)-1])
		}
		previous = end
	}
	if previous == 0 {
		return nil
	}
	if previous < len(source) {
		last := stack[len(stack)-1]
		last.Children = append(last.Children, VisiblePart{Text: source[previous:]})
	}
	return root.Children
}

func escapedDelimiter(source string, start int) bool {
	before := start
	for before > 0 && source[before-1] == '\\' {
		before--
	}
	return (start-before)%2 != 0
}

func markdownCodeRanges(source string) []text.Segment {
	var ranges []text.Segment
	doc := renderer.Parser().Parse(text.NewReader([]byte(source)))
	_ = ast.Walk(doc, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch node.Kind() {
		case ast.KindFencedCodeBlock, ast.KindCodeBlock:
			lines := node.Lines()
			if n := lines.Len(); n > 0 {
				ranges = append(ranges, text.NewSegment(lines.At(0).Start, lines.At(n-1).Stop))
			}
			return ast.WalkSkipChildren, nil
		case ast.KindCodeSpan:
			if first, ok := node.FirstChild().(*ast.Text); ok {
				last := node.LastChild().(*ast.Text)
				ranges = append(ranges, text.NewSegment(first.Segment.Start, last.Segment.Stop))
			}
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
	return ranges
}

// ProjectVisibility returns the Markdown available to a reader with the given rights.
// A nil predicate produces the public projection used for excerpts and search.
func ProjectVisibility(parts []VisiblePart, allowed func(Visibility) bool) string {
	var output strings.Builder
	var write func([]VisiblePart)
	write = func(parts []VisiblePart) {
		for _, part := range parts {
			if part.Visibility == "" {
				output.WriteString(part.Text)
			} else {
				output.WriteString("\n\n")
				if allowed != nil && allowed(part.Visibility) {
					write(part.Children)
					output.WriteString("\n\n")
				}
			}
		}
	}
	write(parts)
	return output.String()
}

func PublicProjection(source string, enabled bool) *string {
	if !enabled || !visibilityOpen.MatchString(source) {
		return nil
	}
	if parts := VisibilityParts(source); parts != nil {
		source = ProjectVisibility(parts, nil)
	}
	return &source
}

type VisibilityCard struct {
	Title, Icon, Action, Link, Vote string
	Unlocked                        bool
}

var visibilityCards = map[Visibility]VisibilityCard{
	ReplyVisible: {Title: "回复后可见", Icon: "message-reply"},
	LikeVisible:  {Title: "点赞后可见", Icon: "thumb-up"},
	LoginVisible: {Title: "登录后可见", Icon: "lock"},
}

func VisibilityLabel(kind Visibility) VisibilityCard { return visibilityCards[kind] }

var visibilityMarkup = template.Must(template.ParseFS(Templates, "templates/visibility.html"))

// RenderVisibility renders a card body only when its enclosing condition is met.
func RenderVisibility(parts []VisiblePart, render func(string) template.HTML, card func(Visibility) VisibilityCard, editor bool) template.HTML {
	var output strings.Builder
	for _, part := range parts {
		if part.Visibility == "" {
			output.WriteString(string(render(part.Text)))
			continue
		}
		item := struct {
			VisibilityCard
			Kind Visibility
			Body template.HTML
			Edit bool
		}{VisibilityCard: card(part.Visibility), Kind: part.Visibility, Edit: editor}
		if item.Unlocked {
			item.Body = RenderVisibility(part.Children, render, card, editor)
		}
		_ = visibilityMarkup.ExecuteTemplate(&output, "visibility-card", item)
	}
	return template.HTML(output.String())
}

func RenderEditable(source string, editor bool) template.HTML {
	if parts := VisibilityParts(source); parts != nil {
		return RenderVisibility(parts, func(value string) template.HTML { return Render(value, true) }, func(kind Visibility) VisibilityCard {
			card := VisibilityLabel(kind)
			card.Unlocked = true
			return card
		}, editor)
	}
	return Render(source, true)
}
