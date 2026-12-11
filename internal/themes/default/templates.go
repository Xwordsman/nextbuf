package defaulttheme

import (
	"embed"
	"html/template"
)

//go:embed templates/*.html templates/admin/*.html
var templateFiles embed.FS

func ParseTemplates(funcs template.FuncMap) (*template.Template, error) {
	return template.New("pages").Funcs(funcs).ParseFS(templateFiles, "templates/*.html", "templates/admin/*.html")
}
