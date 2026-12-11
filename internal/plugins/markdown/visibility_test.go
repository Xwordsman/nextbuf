package markdown

import (
	"html/template"
	"strings"
	"testing"
)

func TestVisibilityProjectionAndRender(t *testing.T) {
	source := "公开\n\n[hide]\n回复内容\n\n[like]\n内层内容\n[/like]\n\n[/hide]\n\n[login]\n登录内容\n[/login]"
	parts := VisibilityParts(source)
	public := ProjectVisibility(parts, nil)
	if strings.TrimSpace(public) != "公开" {
		t.Fatalf("public projection = %q", public)
	}
	html := string(RenderVisibility(parts, func(value string) template.HTML { return Render(value, true) }, func(kind Visibility) VisibilityCard {
		card := VisibilityLabel(kind)
		card.Unlocked = kind == LikeVisible || kind == LoginVisible
		return card
	}, false))
	if !strings.Contains(html, "登录内容") || strings.Contains(html, "回复内容") || strings.Contains(html, "内层内容") {
		t.Fatalf("render for login and like = %q", html)
	}
}

func TestVisibilityDelimiters(t *testing.T) {
	for _, literal := range []string{"`[reply]`", "```text\n[reply]\n```", "    [reply]", `\[reply]`, "[reply](https://example.com)", "[reply]: https://example.com"} {
		if parts := VisibilityParts(literal); parts != nil {
			t.Errorf("%q parsed as a visibility block", literal)
		}
	}
	for _, source := range []string{
		"公开 [reply]未公开 `[/reply]` 仍然未公开",
		"公开 [REPLY]\n```text\n[/reply]\n```\n仍然未公开",
		"公开 [reply]未公开 \\[/reply] 仍然未公开",
	} {
		if public := PublicProjection(source, true); public == nil || strings.TrimSpace(*public) != "公开" {
			t.Errorf("unexpected public projection for %q: %v", source, public)
		}
	}
}
