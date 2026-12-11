package markdown

import (
	"net/url"
	"reflect"
	"testing"
)

func TestReadSettingsAcceptsPHPAndGoEmojiGroups(t *testing.T) {
	want := []EmojiGroup{
		{"faces", "表情", "grid", []string{"😶‍🌫️", "☺️", "☺️"}},
		{"kaomoji", "颜文字", "kaomoji", []string{"(′‘ㅁ’) ╯︵┻━┻", "Σ(っ °Д °;)っ"}},
	}
	for name, input := range map[string]string{
		"PHP strings": `[{"key":"faces","name":"表情","type":"grid","items":"😶‍🌫️ ☺️\n☺️"},{"key":"kaomoji","name":"颜文字","type":"kaomoji","items":"(′‘ㅁ’) ╯︵┻━┻\r\n\r\nΣ(っ °Д °;)っ"}]`,
		"Go arrays":   `[{"key":"faces","name":"表情","type":"grid","items":["😶‍🌫️","☺️","☺️"]},{"key":"kaomoji","name":"颜文字","type":"kaomoji","items":["(′‘ㅁ’) ╯︵┻━┻","Σ(っ °Д °;)っ"]}]`,
	} {
		t.Run(name, func(t *testing.T) {
			form := ReadSettings(url.Values{"emoji_groups": {input}})
			if form.Error != "" || !reflect.DeepEqual(form.Values.Groups(), want) {
				t.Fatalf("Groups() = %#v, error = %q, want %#v", form.Values.Groups(), form.Error, want)
			}
		})
	}
	for input, wantCount := range map[string]int{"": 4, "[]": 0} {
		form := ReadSettings(url.Values{"emoji_groups": {input}})
		if form.Error != "" || len(form.Values.Groups()) != wantCount {
			t.Errorf("Groups() for %q = %#v, error = %q, want %d groups", input, form.Values.Groups(), form.Error, wantCount)
		}
	}
}

func TestRenderPostParagraphLines(t *testing.T) {
	source := "## 推广说明\n\n项目免费：是\n**个人项目**  \n已打标签：是\n[项目链接](https://example.com)\n**已发布**\n\n- 第一项\n- 第二项\n\n```\nfirst\nsecond\n```\n\n最后一行\n最后一段"
	want := "<h2>推广说明</h2>\n" +
		"<p>项目免费：是</p>\n" +
		"<p><strong>个人项目</strong><br>\n已打标签：是</p>\n" +
		"<p><a href=\"https://example.com\">项目链接</a></p>\n" +
		"<p><strong>已发布</strong></p>\n" +
		"<ul>\n<li>第一项</li>\n<li>第二项</li>\n</ul>\n" +
		"<pre><code>first\nsecond\n</code></pre>\n" +
		"<p>最后一行</p>\n<p>最后一段</p>\n"
	if got := string(Render(source, true)); got != want {
		t.Errorf("Render(markdown) = %q, want %q", got, want)
	}
	if got := string(Render(source, false)); got != source {
		t.Errorf("Render(plain text) = %q, want %q", got, source)
	}
}

func TestRenderPreservesMarkdownBlocks(t *testing.T) {
	source := "**bold\nacross lines**\nnext paragraph\n\n> first\n> second\n\n- first\n  continuation\n\n| A | B |\n| - | - |\n| 1 | 2 |"
	want := "<p><strong>bold<br>\nacross lines</strong></p>\n<p>next paragraph</p>\n" +
		"<blockquote>\n<p>first<br>\nsecond</p>\n</blockquote>\n" +
		"<ul>\n<li>first<br>\ncontinuation</li>\n</ul>\n" +
		"<table>\n<thead>\n<tr>\n<th>A</th>\n<th>B</th>\n</tr>\n</thead>\n" +
		"<tbody>\n<tr>\n<td>1</td>\n<td>2</td>\n</tr>\n</tbody>\n</table>\n"
	if got := string(Render(source, true)); got != want {
		t.Errorf("Render(markdown) = %q, want %q", got, want)
	}
}
