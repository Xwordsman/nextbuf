package web

import (
	"html/template"
	"net/url"
	"path"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"nextbuf/internal/forum/media"
	"nextbuf/internal/forum/topics"
)

type cardImage struct {
	URL, Caption string
	Manual       bool
}

func cardImages(topic topics.Topic, manual bool) []cardImage {
	images := make([]cardImage, 0, len(topic.Images))
	for _, image := range topic.Images {
		images = append(images, cardImage{image.URL, image.Caption, manual && animatedImageURL(image.URL)})
	}
	return images
}

func animatedImageURL(src string) bool {
	address, err := url.Parse(src)
	if err != nil || address.Scheme != "" && address.Scheme != "http" && address.Scheme != "https" {
		return false
	}
	switch strings.ToLower(path.Ext(address.Path)) {
	case ".gif", ".apng":
		return true
	}
	return false
}

func renderReadingBody(source string, enabled, manual bool, uploads []media.Attachment, options ...postMentions) template.HTML {
	var mentions postMentions
	if len(options) > 0 {
		mentions = options[0]
	}
	body := mentions.render(source, enabled)
	if !enabled || !manual {
		return body
	}
	var output strings.Builder
	tokens := html.NewTokenizer(strings.NewReader(string(body)))
	insideLink := false
	for kind := tokens.Next(); kind != html.ErrorToken; kind = tokens.Next() {
		if kind == html.StartTagToken || kind == html.SelfClosingTagToken || kind == html.EndTagToken {
			raw := string(tokens.Raw())
			token := tokens.Token()
			if token.DataAtom == atom.A {
				insideLink = kind == html.StartTagToken
			}
			if token.DataAtom == atom.Img && kind != html.EndTagToken {
				var src, alt string
				for _, attr := range token.Attr {
					switch attr.Key {
					case "src":
						src = attr.Val
					case "alt":
						alt = attr.Val
					}
				}
				if animatedImageURL(src) || animatedInlineUpload(src, uploads) {
					src, alt = template.HTMLEscapeString(src), template.HTMLEscapeString(alt)
					if insideLink {
						output.WriteString(`<span>动图`)
						if alt != "" {
							output.WriteString(` · ` + alt)
						}
						output.WriteString(`</span>`)
					} else {
						output.WriteString(`<a class="play-image" data-play-image data-image-alt="` + alt + `" href="` + src + `">播放动图</a>`)
					}
					continue
				}
			}
			output.WriteString(raw)
			continue
		}
		output.Write(tokens.Raw())
	}
	return template.HTML(output.String())
}

func animatedInlineUpload(src string, uploads []media.Attachment) bool {
	if !strings.HasPrefix(src, media.UploadURLPrefix) {
		return false
	}
	address, err := url.Parse(src)
	if err != nil {
		return false
	}
	for _, upload := range uploads {
		if upload.URL() == address.Path {
			return upload.IsAnimated()
		}
	}
	return false
}
