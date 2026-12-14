package markdown

import (
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// ImageContent follows the same Markdown boundaries as the reader. Code samples
// are text, and neither image descriptions nor visibility labels count as prose.
func ImageContent(source string) (images []string, text string) {
	if !strings.Contains(source, "![") {
		return nil, source
	}
	var content strings.Builder
	inspect := func(value string) {
		tokens := html.NewTokenizer(strings.NewReader(string(Render(value, true))))
		for kind := tokens.Next(); kind != html.ErrorToken; kind = tokens.Next() {
			switch kind {
			case html.TextToken:
				content.Write(tokens.Text())
			case html.StartTagToken, html.SelfClosingTagToken:
				tag := tokens.Token()
				if tag.DataAtom == atom.Img {
					for _, attr := range tag.Attr {
						if attr.Key == "src" && attr.Val != "" {
							images = append(images, attr.Val)
						}
					}
				}
			}
		}
	}
	if parts := VisibilityParts(source); parts != nil {
		var walk func([]VisiblePart)
		walk = func(parts []VisiblePart) {
			for _, part := range parts {
				if part.Visibility == "" {
					inspect(part.Text)
				} else {
					walk(part.Children)
				}
			}
		}
		walk(parts)
	} else {
		inspect(source)
	}
	return images, content.String()
}
