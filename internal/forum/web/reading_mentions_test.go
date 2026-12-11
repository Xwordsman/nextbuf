package web

import (
	"strings"
	"testing"
)

func TestRenderReadingMentions(t *testing.T) {
	paths := map[string]string{"lampwindow": "/members-lampwindow.html", "first_last": "/members-first_last.html"}
	t.Run("plain text", func(t *testing.T) {
		mentions := postMentions{paths: paths}
		got := string(renderReadingBody(`@Lampwindow <示例>& @missing mail@lampwindow.example \@lampwindow`, false, false, nil, mentions))
		want := `<a class="user-mention" href="/members-lampwindow.html">@Lampwindow</a> &lt;示例&gt;&amp; @missing mail@lampwindow.example \@lampwindow`
		if got != want {
			t.Fatalf("got %s, want %s", got, want)
		}
	})
	t.Run("Markdown syntax and manual media", func(t *testing.T) {
		mentions := postMentions{paths: paths, showCard: true}
		source := "**@Lampwindow** 好呀 @first_last。  \n第二行 @lampwindow\n第三行 @missing\n\n" +
			"`@lampwindow` [@lampwindow](/existing) ![@lampwindow](/image.gif) mail@lampwindow.example \\@lampwindow\n\n" +
			"> @lampwindow\n\n```\n@lampwindow\n```"
		got := string(renderReadingBody(source, true, true, nil, mentions))
		if count := strings.Count(got, `class="user-mention"`); count != 3 {
			t.Fatalf("got %d mentions, want 3 in %s", count, got)
		}
		for _, want := range []string{
			`<strong><a href="/members-lampwindow.html" class="user-mention" data-user-card="lampwindow">@Lampwindow</a></strong>`,
			`<a href="/members-first_last.html" class="user-mention" data-user-card="first_last">@first_last</a>。<br>`,
			"@lampwindow</a></p>\n<p>第三行 @missing</p>",
			"<code>@lampwindow</code>", `<a href="/existing">@lampwindow</a>`,
			`class="play-image" data-play-image data-image-alt="@lampwindow" href="/image.gif"`,
			"mail@lampwindow.example @lampwindow", "<blockquote>\n<p>@lampwindow</p>", "<pre><code>@lampwindow\n</code></pre>",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("missing %q in %s", want, got)
			}
		}
		if names := mentionedUsernames(source, true); !names["first_last"] || names["first_"] {
			t.Errorf("notification recipients must use the whole username, got %v", names)
		}
	})
}
