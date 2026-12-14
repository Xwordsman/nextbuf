package media

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const UploadURLPrefix = "/assets/uploads/"

type Attachment struct {
	Key       string `json:"key"`
	Name      string `json:"name"`
	MediaType string `json:"media_type"`
	Directory string `json:"directory,omitempty"`
	Legacy    bool   `json:"legacy,omitempty"`
	Inline    bool   `json:"inline,omitempty"`
}

func (u Attachment) URL() string   { return UploadURLPrefix + u.Key }
func (u Attachment) IsImage() bool { return strings.HasPrefix(u.MediaType, "image/") }

func (u Attachment) IsVideo() bool {
	if strings.HasPrefix(u.MediaType, "video/") {
		return true
	}
	if u.MediaType != "application/octet-stream" || VideoType(u.Key) == "" {
		return false
	}
	file := u.open()
	if file == nil {
		return false
	}
	defer file.Close()
	return DetectVideoType(u.Key, file) != ""
}

func (u Attachment) IsAnimated() bool {
	if u.MediaType == "image/gif" {
		return true
	}
	if u.MediaType != "image/png" && u.MediaType != "image/webp" {
		return false
	}
	file := u.open()
	if file == nil {
		return false
	}
	defer file.Close()
	if u.MediaType == "image/png" {
		return AnimatedPNG(file)
	}
	return AnimatedWebP(file)
}

func (u Attachment) open() *os.File {
	if u.Directory == "" || !ValidUploadKey(u.Key) {
		return nil
	}
	root, err := os.OpenRoot(".")
	if err != nil {
		return nil
	}
	defer root.Close()
	file, err := root.Open(filepath.Join(u.Directory, u.Key))
	if err != nil {
		return nil
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		return nil
	}
	return file
}

func VideoType(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mp4":
		return "video/mp4"
	case ".webm":
		return "video/webm"
	default:
		return ""
	}
}

func DetectVideoType(name string, source io.Reader) string {
	want := VideoType(name)
	if want == "" {
		return ""
	}
	var sample [512]byte
	n, _ := io.ReadFull(source, sample[:])
	if http.DetectContentType(sample[:n]) != want {
		return ""
	}
	// Go recognizes the shared EBML header. Require WebM's document type as well.
	if want == "video/webm" && !strings.Contains(string(sample[:n]), "\x42\x82\x84webm") {
		return ""
	}
	return want
}
