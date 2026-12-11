// Package examplethemes supplies the theme downloads in the admin panel.
package examplethemes

import (
	"bytes"
	"embed"
	"io/fs"

	"nextbuf/internal/themes"
)

//go:embed compact.json
var compactJSON []byte

//go:embed paper
var paper embed.FS

func CompactJSON() []byte { return bytes.Clone(compactJSON) }

func PaperZIP() ([]byte, error) {
	dir, err := fs.Sub(paper, "paper")
	if err != nil {
		return nil, err
	}
	return themes.PackFS(dir)
}
