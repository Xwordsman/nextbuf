package themes

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	DefaultID   = "default"
	MaxJSONSize = 16 << 10
)

var (
	themeIDPattern      = regexp.MustCompile(`^[a-z][a-z0-9-]{1,39}$`)
	themeVersionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-[a-zA-Z0-9.-]+)?$`)
	themeColorPattern   = regexp.MustCompile(`^#[a-fA-F0-9]{6}$`)
	themeHashPattern    = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

type Appearance struct {
	Format      int               `json:"format"`
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Version     string            `json:"version"`
	Description string            `json:"description,omitempty"`
	Font        string            `json:"font,omitempty"`
	Radius      *int              `json:"radius,omitempty"`
	TopicGap    *int              `json:"topicGap,omitempty"`
	LeftWidth   int               `json:"leftWidth,omitempty"`
	RightWidth  int               `json:"rightWidth,omitempty"`
	Light       map[string]string `json:"light,omitempty"`
	Dark        map[string]string `json:"dark,omitempty"`
}

var themeFonts = map[string]string{
	"system": `system-ui, "PingFang SC", "Microsoft YaHei", sans-serif`,
	"inter":  `Inter, "PingFang SC", "Microsoft YaHei", system-ui, sans-serif`,
	"serif":  `Georgia, "Noto Serif SC", "Songti SC", SimSun, serif`,
}

var themeColors = []struct{ Name, Variable string }{
	{"page", "bg-page"}, {"surface", "bg-canvas"}, {"elevated", "bg-elevated"},
	{"subtle", "bg-subtle"}, {"hover", "bg-hover"}, {"inset", "bg-inset"},
	{"border", "border"}, {"strongBorder", "border-strong"}, {"text", "text-primary"},
	{"secondary", "text-secondary"}, {"muted", "text-muted"}, {"accent", "accent"},
	{"accentHover", "accent-hover"}, {"accentSoft", "accent-soft"}, {"accentInk", "accent-ink"}, {"accentText", "accent-on"},
}

func ReadAppearance(raw []byte) (Appearance, error) {
	var pack Appearance
	if len(raw) > MaxJSONSize || !utf8.Valid(raw) {
		return pack, errors.New("请选择一个 16 KB 以内的 UTF-8 JSON 主题文件。")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&pack); err != nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
		return pack, errors.New("主题文件的 JSON 或字段格式有误，请参考示例主题。")
	}
	if pack.Format != 1 {
		return pack, errors.New("此站点只支持 format 为 1 的主题包。")
	}
	if !ValidID(pack.ID) || pack.ID == DefaultID {
		return pack, errors.New("主题标识需以小写字母开头，包含 2 至 40 个小写字母、数字或连字符，default 为内置标识。")
	}
	pack.Name, pack.Description = strings.TrimSpace(pack.Name), strings.TrimSpace(pack.Description)
	if pack.Name == "" || utf8.RuneCountInString(pack.Name) > 60 || utf8.RuneCountInString(pack.Description) > 240 ||
		strings.ContainsFunc(pack.Name+pack.Description, unicode.IsControl) {
		return pack, errors.New("请填写主题名称（最多 60 字），说明最多 240 字，两项均使用单行文本。")
	}
	if !ValidVersion(pack.Version) {
		return pack, errors.New("请使用类似 1.0.0 的主题版本号。")
	}
	if pack.Font != "" && themeFonts[pack.Font] == "" {
		return pack, errors.New("字体选项应为 system、inter 或 serif。")
	}
	if pack.Radius != nil && (*pack.Radius < 0 || *pack.Radius > 18) ||
		pack.TopicGap != nil && (*pack.TopicGap < 6 || *pack.TopicGap > 24) {
		return pack, errors.New("圆角为 0 至 18，帖子垂直内边距为 6 至 24，单位为像素。")
	}
	if pack.LeftWidth != 0 && (pack.LeftWidth < 180 || pack.LeftWidth > 260) ||
		pack.RightWidth != 0 && (pack.RightWidth < 254 || pack.RightWidth > 360) {
		return pack, errors.New("左侧栏宽度为 180 至 260，右侧栏宽度为 254 至 360，单位为像素。")
	}
	for _, palette := range []map[string]string{pack.Light, pack.Dark} {
		for name, value := range palette {
			known := false
			for _, color := range themeColors {
				known = known || color.Name == name
			}
			if !known || !themeColorPattern.MatchString(value) {
				return pack, fmt.Errorf("配色字段 %q 须使用已支持的名称和 #RRGGBB 色值。", name)
			}
		}
	}
	if pack.Stylesheet() == "" {
		return pack, errors.New("请至少设置一项配色、字体或布局属性。")
	}
	return pack, nil
}

func (pack Appearance) Stylesheet() string {
	var layout strings.Builder
	if font := themeFonts[pack.Font]; font != "" {
		fmt.Fprintf(&layout, "  --font-sans: %s;\n", font)
	}
	if pack.Radius != nil {
		radius := *pack.Radius
		fmt.Fprintf(&layout, "  --radius-sm: %dpx;\n  --radius-md: %dpx;\n  --radius-lg: %dpx;\n", max(0, radius-4), radius, min(22, radius+4))
	}
	if pack.TopicGap != nil {
		fmt.Fprintf(&layout, "  --topic-spacing: %dpx;\n", *pack.TopicGap)
	}
	if pack.LeftWidth != 0 {
		fmt.Fprintf(&layout, "  --left-w: clamp(180px, 18vw, %dpx);\n", pack.LeftWidth)
	}
	if pack.RightWidth != 0 {
		fmt.Fprintf(&layout, "  --right-w: clamp(254px, 24vw, %dpx);\n", pack.RightWidth)
	}

	var css strings.Builder
	writeThemeRule(&css, "body.forum-site", layout.String())
	var systemDark strings.Builder
	for _, palette := range []struct {
		selector string
		colors   map[string]string
		dark     bool
	}{
		{`html:not([data-theme="dark"]) body.forum-site`, pack.Light, false},
		{`html[data-theme="dark"] body.forum-site`, pack.Dark, true},
	} {
		var declarations strings.Builder
		for _, color := range themeColors {
			if value := palette.colors[color.Name]; themeColorPattern.MatchString(value) {
				fmt.Fprintf(&declarations, "  --%s: %s;\n", color.Variable, strings.ToLower(value))
			}
		}
		if palette.dark {
			writeThemeRule(&systemDark, `html[data-theme="system"] body.forum-site`, declarations.String())
		}
		writeThemeRule(&css, palette.selector, declarations.String())
	}
	if systemDark.Len() != 0 {
		fmt.Fprintf(&css, "@media (prefers-color-scheme: dark) {\n%s}\n", systemDark.String())
	}
	return css.String()
}

func writeThemeRule(css *strings.Builder, selector, declarations string) {
	if declarations != "" {
		fmt.Fprintf(css, "%s {\n%s}\n", selector, declarations)
	}
}

func ValidID(id string) bool { return themeIDPattern.MatchString(id) }

func ValidHash(hash string) bool { return themeHashPattern.MatchString(hash) }
