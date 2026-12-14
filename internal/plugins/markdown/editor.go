package markdown

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"html/template"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

const ID = "markdown-editor"

type Settings struct {
	Enabled          bool         `json:"enabled"`
	Preview          bool         `json:"preview"`
	Fullscreen       bool         `json:"fullscreen"`
	Attachments      bool         `json:"attachments"`
	RequireReplyText bool         `json:"require_reply_text"`
	ThemeColor       string       `json:"theme_color"`
	EmojiGroups      []EmojiGroup `json:"emoji_groups"`
}

type EmojiGroup struct {
	Key   string   `json:"key"`
	Name  string   `json:"name"`
	Type  string   `json:"type"`
	Items []string `json:"items"`
}

var defaultEmojiGroups = []EmojiGroup{
	{"faces", "表情", "grid", strings.Fields(`
😀 😁 😂 🤣 😃 😄 😅 😆 😉 😊 😋 😎 😍 😘 😗 😙 😚 ☺️ 🥲 🥹 😇 🙂 🙃 😋 😜 🤪 😝 🤑 🤗 🫣 🤭 🥱 🤫 🫠 🤔 🫡 🤐 🤨 😐 😑
😶 🫥 😶‍🌫️ 😏 😒 🙄 😬 😮‍💨 🤥 🫨 😌 😔 😪 🤤 😴 😷 🤒 🤕 🤢 🤮 🤧 🥵 🥶 🥴 😵 😵‍💫 🤯 🤠 🥳 🥸 🕶️ 👽 🤖 💩 👻 👹 👺 🤡 💀 ☠️`)},
	{"gestures", "手势", "grid", strings.Fields(`
👍 👎 👌 🤌 🤏 ✌️ 🤞 🫰 🤟 🤘 🤙 👈 👉 👆 🖕 👇 ☝️ 🫵 🫲 🫱 ✋ 🤚 🖐️ 🖖 👋 👏 🫶 👐 🤲 🤝 🙏 ✍️ 💅 🤳 💪 🦾 🦿 🦵 🦶
👂 🦻 👃 🫀 🫁 🧠 💖 💔 ❤️ 🧡 💛 💚 💙 💜 🖤 🤍 🤎 💯`)},
	{"symbols", "符号", "grid", strings.Fields(`
✨ ⭐ 🌟 💫 🔥 💥 💢 💦 💨 🎈 🎉 🎁 🏆 🥇 🎯 🎂 🍰 🍺 🍻 ☕ 🍵 🍎 🍉 🌷 🌸 🌻 🍀 🌈 ☀️ ⛅ 🌧️ ❄️ ⚡ 🌙 🐶 🐱 🐼 🐰 🦊 🐷
🐔 ✅ ❌ ❗ ❓ ⚠️ 🔔 💡 📌 🔍 📖 💰 🎵 🚀 ⏰ 🔗 📎 🛠️ 💻`)},
	{"kaomoji", "颜文字", "kaomoji", strings.Split(`OwO
|´・ω・）ノ
ヾ(≧∇≦*)ゝ
(☆ω☆)
(′‘ㅁ’) ╯︵┻━┻
━__━
(/ω＼)
∠( ᐛ 」∠)＿
(๑•̀ㅂ•́)و
→_→
୧(๑•̀⌄•́๑)૭
٩(ˊᗜˋ*)و
(/°O°)/
(´இ皿இ｀)
|•ω•|
(ฅ´ω'ฅ)
(╯°A°)╯︵○○○
φ(￣∇￣o)
ヾ(´・・｀。)ノ"
(ง ᵒ̌皿ᵒ̌)ง⁼³₌₃
(ó﹏ò｡)
Σ(っ °Д °;)っ
(,,´・ω・)ノ"(´つω・｀。)
ヽ(ﾟ∀ﾟ)ﾉ
o(*////▽////*)q
>﹏<
(๑´・ω・) "(õ_υõ)
(*•̀ㅂ•́*)و`, "\n")},
}

func (g *EmojiGroup) UnmarshalJSON(data []byte) error {
	// PHP uses a string for items. Keep the Go setting format as an array when saving.
	type fields EmojiGroup
	var decoded EmojiGroup
	input := struct {
		*fields
		Items json.RawMessage `json:"items"`
	}{fields: (*fields)(&decoded)}
	if err := json.Unmarshal(data, &input); err != nil {
		return err
	}
	if len(input.Items) > 0 {
		if input.Items[0] == '"' {
			var value string
			if err := json.Unmarshal(input.Items, &value); err != nil {
				return err
			}
			if decoded.Type == "kaomoji" {
				for _, line := range strings.Split(value, "\n") {
					if item := strings.TrimSpace(line); item != "" {
						decoded.Items = append(decoded.Items, item)
					}
				}
			} else {
				decoded.Items = strings.Fields(value)
			}
		} else if err := json.Unmarshal(input.Items, &decoded.Items); err != nil {
			return err
		}
	}
	*g = decoded
	return nil
}

var emojiKey = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)
var editorColor = regexp.MustCompile(`^#[0-9a-f]{6}$`)

func (s Settings) Groups() []EmojiGroup {
	if s.EmojiGroups == nil {
		return defaultEmojiGroups
	}
	return s.EmojiGroups
}

type Form struct {
	Values            Settings
	GroupsJSON, Error string
	Saved             bool
}

func SettingsForm(s Settings, saved bool) Form {
	data, _ := json.MarshalIndent(s.Groups(), "", "  ")
	return Form{Values: s, Saved: saved, GroupsJSON: string(data)}
}

func ReadSettings(form url.Values) Form {
	settings := Settings{
		Enabled: form.Has("enabled"), Preview: form.Has("preview"),
		Fullscreen: form.Has("fullscreen"), Attachments: form.Has("attachments"),
		RequireReplyText: form.Has("require_reply_text"),
		ThemeColor:       strings.ToLower(strings.TrimSpace(form.Get("theme_color"))),
	}
	result := Form{Values: settings, GroupsJSON: form.Get("emoji_groups")}
	if settings.ThemeColor != "" && settings.ThemeColor != "default" && !editorColor.MatchString(settings.ThemeColor) {
		result.Error = "主题色应为 default 或六位颜色代码，例如 #2563eb。"
		return result
	}
	if strings.TrimSpace(result.GroupsJSON) == "" {
		return result
	}
	var groups []EmojiGroup
	if json.Unmarshal([]byte(result.GroupsJSON), &groups) != nil || len(groups) > 30 {
		result.Error = "请输入有效的表情分组 JSON，最多 30 组。"
		return result
	}
	keys := make(map[string]bool, len(groups))
	for _, group := range groups {
		if !emojiKey.MatchString(group.Key) || keys[group.Key] || !emojiText(group.Name, 30) ||
			group.Type != "grid" && group.Type != "kaomoji" || len(group.Items) == 0 || len(group.Items) > 400 {
			result.Error = "每组需要唯一的标识、名称、排版类型和 1 至 400 个表情。"
			return result
		}
		keys[group.Key] = true
		for _, item := range group.Items {
			if !emojiText(item, 80) {
				result.Error = "每个表情须为 1 至 80 个字符的单行文本。"
				return result
			}
		}
	}
	result.Values.EmojiGroups = groups
	return result
}

func emojiText(text string, limit int) bool {
	return strings.TrimSpace(text) != "" && utf8.ValidString(text) && utf8.RuneCountInString(text) <= limit && !strings.ContainsFunc(text, unicode.IsControl)
}

func Save(ctx context.Context, pool *pgxpool.Pool, settings Settings) error {
	_, err := pool.Exec(ctx, `UPDATE site_settings SET markdown_settings = $1 WHERE singleton`, settings)
	return err
}

// Preserve indentation and trailing spaces used for code blocks and hard breaks.
func Normalize(source string) string {
	return strings.Trim(strings.ReplaceAll(source, "\r\n", "\n"), "\n")
}

var renderer = goldmark.New(
	goldmark.WithExtensions(extension.Table, extension.Strikethrough, extension.TaskList),
	goldmark.WithParserOptions(parser.WithASTTransformers(util.Prioritized(paragraphLines{}, 100))),
	goldmark.WithRendererOptions(html.WithHardWraps()),
)

type paragraphLines struct{}

func (paragraphLines) Transform(doc *ast.Document, _ text.Reader, _ parser.Context) {
	for block := doc.FirstChild(); block != nil; {
		nextBlock := block.NextSibling()
		if paragraph, ok := block.(*ast.Paragraph); ok {
			splitParagraphLines(doc, paragraph, nextBlock)
		}
		block = nextBlock
	}
}

// Split only between inline nodes so formatting that spans a line break stays intact.
func splitParagraphLines(doc *ast.Document, paragraph *ast.Paragraph, nextBlock ast.Node) {
	for inline := paragraph.FirstChild(); inline != nil; {
		nextInline := inline.NextSibling()
		if inline.Parent() != paragraph {
			paragraph.AppendChild(paragraph, inline)
		}
		if line, ok := inline.(*ast.Text); ok && line.SoftLineBreak() && nextInline != nil {
			line.SetSoftLineBreak(false)
			paragraph = ast.NewParagraph()
			if nextBlock == nil {
				doc.AppendChild(doc, paragraph)
			} else {
				doc.InsertBefore(doc, nextBlock, paragraph)
			}
		}
		inline = nextInline
	}
}

func Render(source string, enabled bool) template.HTML {
	if enabled {
		return RenderWithTransform(source, nil)
	}
	return template.HTML(template.HTMLEscapeString(source))
}

// RenderWithTransform applies a document transform after parsing and before rendering Markdown.
func RenderWithTransform(source string, transform func(ast.Node)) template.HTML {
	input := []byte(source)
	doc := renderer.Parser().Parse(text.NewReader(input))
	if transform != nil {
		transform(doc)
	}
	var output bytes.Buffer
	// Goldmark omits raw HTML and unsafe link destinations by default.
	if err := renderer.Renderer().Render(&output, input, doc); err == nil {
		return template.HTML(output.String())
	}
	return template.HTML(template.HTMLEscapeString(source))
}

//go:embed templates/*.html
var Templates embed.FS
