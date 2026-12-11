package themes

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	MaxZIPSize    = 4 << 20
	maxThemeFiles = 64
	ListItem      = "topic-list-item"
	Card          = "topic-card"
	TopicHeader   = "topic-header"
)

var themeFilePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

var themeAssetTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg",
	".webp": "image/webp", ".gif": "image/gif", ".woff2": "font/woff2",
}

type Manifest struct {
	Format      int    `json:"format"`
	ThemeAPI    int    `json:"themeApi"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description,omitempty"`
}

type themeLayout struct {
	Home  *themePageLayout `json:"home,omitempty"`
	Node  *themePageLayout `json:"node,omitempty"`
	Topic *themePageLayout `json:"topic,omitempty"`
}

type themePageLayout struct {
	RightSidebar *bool `json:"rightSidebar"`
}

type Bundle struct {
	manifest  Manifest
	layout    themeLayout
	templates map[string]*template.Template
	files     map[string][]byte
	hash      string
}

func (b *Bundle) HasListItem() bool {
	return b.templates[ListItem] != nil
}

func (b *Bundle) Manifest() Manifest { return b.manifest }

func (b *Bundle) ManifestJSON() []byte { return bytes.Clone(b.files["theme.json"]) }

func (b *Bundle) Hash() string { return b.hash }

func (b *Bundle) HasStylesheet() bool {
	_, ok := b.files["assets/style.css"]
	return ok
}

func (b *Bundle) Asset(name string) (*bytes.Reader, bool) {
	content, ok := b.files["assets/"+name]
	return bytes.NewReader(content), ok
}

func (b *Bundle) HidesRightSidebar(page string) bool {
	var layout *themePageLayout
	switch page {
	case "home":
		layout = b.layout.Home
	case "node":
		layout = b.layout.Node
	case "topic":
		layout = b.layout.Topic
	}
	return layout != nil && layout.RightSidebar != nil && !*layout.RightSidebar
}

func AssetType(name string) string {
	if name == "style.css" {
		return "text/css; charset=utf-8"
	}
	stem, ext := strings.TrimSuffix(name, path.Ext(name)), path.Ext(name)
	if !themeFilePattern.MatchString(stem) {
		return ""
	}
	return themeAssetTypes[ext]
}

func themeFileLimit(name string) int {
	switch name {
	case "theme.json", "layout.json":
		return MaxJSONSize
	case "templates/" + ListItem + ".html", "templates/" + Card + ".html", "templates/" + TopicHeader + ".html":
		return 24 << 10
	case "assets/style.css":
		return 128 << 10
	}
	if asset, ok := strings.CutPrefix(name, "assets/"); ok && AssetType(asset) != "" {
		return 2 << 20
	}
	return 0
}

func readThemeFiles(fsys fs.FS, strict bool) (map[string][]byte, error) {
	files := make(map[string][]byte)
	total := 0
	err := fs.WalkDir(fsys, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			switch name {
			case ".", "assets", "templates":
				return nil
			}
			if !strict {
				return fs.SkipDir
			}
			return fmt.Errorf("主题中存在未知目录 %q。", name)
		}
		limit := themeFileLimit(name)
		if limit == 0 && !strict {
			return nil
		}
		if limit == 0 || !entry.Type().IsRegular() || len(files) >= maxThemeFiles {
			return fmt.Errorf("主题中存在不支持的文件或文件过多 %q。", name)
		}
		file, err := fsys.Open(name)
		if err != nil {
			return err
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("无法读取主题文件 %q。", name)
		}
		data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
		if err != nil {
			return err
		}
		total += len(data)
		if len(data) > limit || total > MaxZIPSize {
			return fmt.Errorf("主题文件 %q 超出容量限制。", name)
		}
		files[name] = data
		return nil
	})
	return files, err
}

func ReadZIP(raw []byte) (*Bundle, error) {
	if len(raw) > MaxZIPSize {
		return nil, errors.New("主题 ZIP 不能超过 4 MiB。")
	}
	reader, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil || len(reader.File) > maxThemeFiles+2 {
		return nil, errors.New("主题 ZIP 无效或文件过多。")
	}
	seen := make(map[string]bool)
	for _, entry := range reader.File {
		name := strings.TrimSuffix(entry.Name, "/")
		if seen[name] || !fs.ValidPath(name) || (entry.Mode().IsDir() && name != "assets" && name != "templates") ||
			(!entry.Mode().IsDir() && (!entry.Mode().IsRegular() || themeFileLimit(name) == 0)) {
			return nil, fmt.Errorf("主题 ZIP 中存在重复或不支持的路径 %q。", entry.Name)
		}
		seen[name] = true
	}
	files, err := readThemeFiles(reader, true)
	if err != nil {
		return nil, err
	}
	bundle, err := parseThemeBundle(files)
	if err != nil {
		return nil, err
	}
	if _, err := bundle.ZIP(); err != nil {
		return nil, err
	}
	return bundle, nil
}

// PackDirectory packages the supported files in a development theme directory.
func PackDirectory(dir string) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return PackFS(root.FS())
}

func PackFS(dir fs.FS) ([]byte, error) {
	files, err := readThemeFiles(dir, false)
	if err != nil {
		return nil, err
	}
	bundle, err := parseThemeBundle(files)
	if err != nil {
		return nil, err
	}
	return bundle.ZIP()
}

func readThemeJSON(raw []byte, dst any) error {
	if !utf8.Valid(raw) {
		return errors.New("JSON 文件必须使用 UTF-8。")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	if decoder.Decode(new(json.RawMessage)) != io.EOF {
		return errors.New("文件只可包含一个 JSON 对象。")
	}
	return nil
}

func parseThemeBundle(files map[string][]byte) (*Bundle, error) {
	bundle := &Bundle{files: files, templates: make(map[string]*template.Template)}
	if err := readThemeJSON(files["theme.json"], &bundle.manifest); err != nil {
		return nil, fmt.Errorf("无法读取 theme.json：%w", err)
	}
	m := bundle.manifest
	if m.Format != 2 || m.ThemeAPI != 1 {
		return nil, errors.New("此站点支持 format 为 2、themeApi 为 1 的 ZIP 主题。")
	}
	if !ValidID(m.ID) || m.ID == DefaultID || !ValidVersion(m.Version) ||
		strings.TrimSpace(m.Name) == "" || utf8.RuneCountInString(m.Name) > 60 || utf8.RuneCountInString(m.Description) > 240 ||
		strings.ContainsFunc(m.Name+m.Description, unicode.IsControl) {
		return nil, errors.New("theme.json 中的主题标识、版本、名称或说明无效。")
	}
	if raw, ok := files["layout.json"]; ok {
		if err := readThemeJSON(raw, &bundle.layout); err != nil {
			return nil, fmt.Errorf("无法读取 layout.json：%w", err)
		}
	}
	if css, ok := files["assets/style.css"]; ok && !utf8.Valid(css) {
		return nil, errors.New("style.css 必须使用 UTF-8。")
	}
	for _, slot := range []string{ListItem, Card, TopicHeader} {
		name := "templates/" + slot + ".html"
		raw, ok := files[name]
		if !ok {
			continue
		}
		tmpl, err := template.New(slot).Parse(string(raw))
		if !utf8.Valid(raw) || err != nil || len(tmpl.Templates()) != 1 {
			return nil, fmt.Errorf("主题模板 %s 的语法无效：%v", name, err)
		}
		if err := validateThemeActions(tmpl.Tree.Root); err != nil {
			return nil, fmt.Errorf("主题模板 %s：%w", name, err)
		}
		if _, err := renderThemeFragment(tmpl, sampleThemeTopic, false); err != nil {
			return nil, fmt.Errorf("主题模板 %s：%w", name, err)
		}
		bundle.templates[slot] = tmpl
	}
	hash := sha256.New()
	for _, name := range bundle.fileNames() {
		fmt.Fprintf(hash, "%s\x00%d\x00", name, len(files[name]))
		hash.Write(files[name])
	}
	bundle.hash = hex.EncodeToString(hash.Sum(nil))
	return bundle, nil
}

func ValidVersion(version string) bool {
	return len(version) <= 32 && themeVersionPattern.MatchString(version)
}

func (b *Bundle) fileNames() []string {
	names := make([]string, 0, len(b.files))
	for name := range b.files {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func (b *Bundle) ZIP() ([]byte, error) {
	var data bytes.Buffer
	writer := zip.NewWriter(&data)
	for _, name := range b.fileNames() {
		entry, err := writer.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate})
		if err != nil {
			return nil, err
		}
		if _, err := entry.Write(b.files[name]); err != nil {
			return nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	if data.Len() > MaxZIPSize {
		return nil, errors.New("主题打包后超过 4 MiB。")
	}
	return data.Bytes(), nil
}
