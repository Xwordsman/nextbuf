package plugins

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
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
	MaxZIPSize      = 4 << 20
	maxManifestSize = 16 << 10
	manifestName    = "app.json"
)

var (
	idPattern      = regexp.MustCompile(`^[a-z][a-z0-9-]{1,39}$`)
	reservedID     = regexp.MustCompile(`^(con|prn|aux|nul|com[0-9]|lpt[0-9])$`)
	versionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(-[a-zA-Z0-9]+([.-][a-zA-Z0-9]+)*)?$`)
	entryPattern   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,95}\.(js|mjs)$`)
	triggerPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
)

type Manifest struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Version     string   `json:"version"`
	Author      string   `json:"author,omitempty"`
	PluginAPI   int      `json:"pluginApi"`
	Kind        string   `json:"kind"`
	Entry       string   `json:"entry"`
	Description string   `json:"description,omitempty"`
	Triggers    []string `json:"triggers,omitempty"`
	Scopes      []string `json:"scopes,omitempty"`
}

type Bundle struct {
	manifest Manifest
	archive  []byte
	hash     string
}

func ReadZIP(raw []byte) (*Bundle, error) {
	if len(raw) > MaxZIPSize {
		return nil, errors.New("插件 ZIP 不能超过 4 MiB。")
	}
	reader, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil || len(reader.File) != 2 {
		return nil, errors.New("插件 ZIP 根目录须包含 app.json 和一个 JavaScript 入口文件。")
	}
	var manifestFile, entryFile *zip.File
	for _, file := range reader.File {
		if !file.Mode().IsRegular() {
			return nil, errors.New("插件 ZIP 只接受常规文件。")
		}
		switch {
		case file.Name == manifestName && manifestFile == nil:
			manifestFile = file
		case entryPattern.MatchString(file.Name) && entryFile == nil:
			entryFile = file
		default:
			return nil, errors.New("插件 ZIP 含有重复文件或不支持的文件路径。")
		}
	}
	if manifestFile == nil || entryFile == nil {
		return nil, errors.New("插件 ZIP 缺少 app.json 或 JavaScript 入口文件。")
	}
	manifestData, err := readEntry(manifestFile, maxManifestSize)
	if err != nil {
		return nil, err
	}
	manifest, err := parseManifest(manifestData)
	if err != nil {
		return nil, err
	}
	if manifest.Entry != entryFile.Name {
		return nil, errors.New("app.json 声明的入口文件与 ZIP 内的文件名不一致。")
	}
	entryData, err := readEntry(entryFile, MaxZIPSize-len(manifestData))
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(entryData) || len(bytes.TrimSpace(entryData)) == 0 {
		return nil, errors.New("插件入口须为非空的 UTF-8 JavaScript 文件。")
	}
	sum := sha256.Sum256(raw)
	return &Bundle{manifest: manifest, archive: bytes.Clone(raw), hash: hex.EncodeToString(sum[:])}, nil
}

func readEntry(entry *zip.File, limit int) ([]byte, error) {
	if entry.UncompressedSize64 > uint64(limit) {
		return nil, fmt.Errorf("插件文件 %q 超出解压容量限制。", entry.Name)
	}
	file, err := entry.Open()
	if err != nil {
		return nil, fmt.Errorf("无法读取插件文件 %q。", entry.Name)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil || len(data) > limit {
		return nil, fmt.Errorf("插件文件 %q 无法读取或超出解压容量限制。", entry.Name)
	}
	return data, nil
}

func parseManifest(raw []byte) (Manifest, error) {
	var manifest Manifest
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if !utf8.Valid(raw) || decoder.Decode(&manifest) != nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
		return manifest, errors.New("app.json 须为一个有效的 UTF-8 JSON 对象，并使用受支持的字段。")
	}
	if manifest.PluginAPI != 1 || manifest.Kind != "service" {
		return manifest, errors.New("当前支持 pluginApi 为 1、kind 为 service 的插件包。")
	}
	if !idPattern.MatchString(manifest.ID) || reservedID.MatchString(manifest.ID) ||
		len(manifest.Version) > 32 || !versionPattern.MatchString(manifest.Version) {
		return manifest, errors.New("app.json 中的插件 ID 或版本号无效。")
	}
	manifest.Name = strings.TrimSpace(manifest.Name)
	manifest.Author = strings.TrimSpace(manifest.Author)
	if manifest.Name == "" || utf8.RuneCountInString(manifest.Name) > 60 ||
		utf8.RuneCountInString(manifest.Author) > 60 || utf8.RuneCountInString(manifest.Description) > 240 ||
		strings.ContainsFunc(manifest.Name+manifest.Author+manifest.Description, unicode.IsControl) {
		return manifest, errors.New("app.json 中的名称、作者或描述无效。")
	}
	if !validDeclarations(manifest.Triggers, 32, triggerPattern.MatchString) ||
		!validDeclarations(manifest.Scopes, 3, validScope) {
		return manifest, errors.New("app.json 中的事件或权限声明无效或有重复。")
	}
	return manifest, nil
}

func validDeclarations(values []string, limit int, valid func(string) bool) bool {
	if len(values) > limit {
		return false
	}
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		if !valid(value) || seen[value] {
			return false
		}
		seen[value] = true
	}
	return true
}

func validScope(scope string) bool {
	return scope == "post.read" || scope == "post.write" || scope == "kv"
}
