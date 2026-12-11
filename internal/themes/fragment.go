package themes

import (
	"bytes"
	"errors"
	"fmt"
	"html/template"
	"net/url"
	"reflect"
	"strings"
	"text/template/parse"
	"unicode"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"nextbuf/internal/forum/avatars"
)

type Topic struct {
	Title, TopicURL, Author, AuthorURL, AvatarURL, Node, NodeURL           string
	Created, CreatedISO, Excerpt, LastReply, LastReplyISO, LastReplyAuthor string
	Assets                                                                 string
	Replies                                                                int
	Views                                                                  int64
	Featured                                                               bool
}

var sampleThemeTopic = Topic{
	Title: "示例主题", TopicURL: "/t/1", Author: "主题作者", AuthorURL: "/u/example",
	AvatarURL: avatars.DefaultURL("example"), Node: "综合讨论", NodeURL: "/go/general",
	Created: "昨天", CreatedISO: "2026-01-01T00:00:00Z", Excerpt: "示例正文", Replies: 1, Views: 18,
	Assets: "/assets/themes/example/1.0.0/hash/",
}

func validateThemeActions(nodes *parse.ListNode) error {
	if nodes == nil {
		return nil
	}
	for _, node := range nodes.Nodes {
		switch action := node.(type) {
		case *parse.TextNode:
			continue
		case *parse.ActionNode:
			if validThemePipe(action.Pipe) {
				continue
			}
		case *parse.IfNode:
			if validThemePipe(action.Pipe) {
				if err := validateThemeActions(action.List); err != nil {
					return err
				}
				if err := validateThemeActions(action.ElseList); err != nil {
					return err
				}
				continue
			}
		}
		return errors.New("模板仅支持公开字段及对这些字段使用 if / else。")
	}
	return nil
}

func validThemePipe(pipe *parse.PipeNode) bool {
	if len(pipe.Decl) != 0 || len(pipe.Cmds) != 1 || len(pipe.Cmds[0].Args) != 1 {
		return false
	}
	field, ok := pipe.Cmds[0].Args[0].(*parse.FieldNode)
	if !ok || len(field.Ident) != 1 {
		return false
	}
	_, ok = reflect.TypeFor[Topic]().FieldByName(field.Ident[0])
	return ok
}

func renderThemeFragment(tmpl *template.Template, data Topic, newTab bool) (template.HTML, error) {
	var source bytes.Buffer
	if err := tmpl.Execute(&source, data); err != nil {
		return "", err
	}
	context := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
	nodes, err := html.ParseFragment(&source, context)
	if err != nil {
		return "", err
	}
	var normalized bytes.Buffer
	for _, node := range nodes {
		if err := validateThemeElement(node); err != nil {
			return "", err
		}
		if newTab {
			setTopicTarget(node, data.TopicURL)
		}
		if err := html.Render(&normalized, node); err != nil {
			return "", err
		}
	}
	if strings.TrimSpace(normalized.String()) == "" {
		return "", errors.New("主题模板没有可展示的内容。")
	}
	return template.HTML(normalized.String()), nil
}

func setTopicTarget(node *html.Node, topicURL string) {
	if node.Type == html.ElementNode && node.DataAtom == atom.A {
		for _, attr := range node.Attr {
			if attr.Key == "href" && attr.Val == topicURL {
				node.Attr = append(node.Attr, html.Attribute{Key: "target", Val: "_blank"}, html.Attribute{Key: "rel", Val: "noopener"})
				break
			}
		}
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		setTopicTarget(child, topicURL)
	}
}

func validateThemeElement(node *html.Node) error {
	if node.Type == html.TextNode || node.Type == html.CommentNode {
		return nil
	}
	if node.Type != html.ElementNode || node.Namespace != "" {
		return errors.New("主题模板含有不支持的节点。")
	}
	switch node.Data {
	case "a", "article", "div", "header", "h1", "h2", "h3", "p", "span", "time", "img", "small", "strong", "em", "ul", "ol", "li", "figure", "figcaption", "br", "i":
	default:
		return fmt.Errorf("主题模板不支持 <%s>。", node.Data)
	}
	for _, attr := range node.Attr {
		if attr.Namespace != "" || !validThemeAttribute(node.Data, attr) {
			return fmt.Errorf("主题模板不支持 %s 属性。", attr.Key)
		}
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if err := validateThemeElement(child); err != nil {
			return err
		}
	}
	return nil
}

func validThemeAttribute(tag string, attr html.Attribute) bool {
	switch attr.Key {
	case "class", "title", "aria-label", "aria-hidden":
		return true
	case "datetime":
		return tag == "time"
	case "alt", "width", "height", "loading", "decoding":
		return tag == "img"
	case "href", "src":
		if (tag != "a" || attr.Key != "href") && (tag != "img" || attr.Key != "src") {
			return false
		}
		address, err := url.Parse(attr.Val)
		return err == nil && address.Host == "" && address.Scheme == "" && strings.HasPrefix(attr.Val, "/") &&
			!strings.HasPrefix(attr.Val, "//") && !strings.Contains(attr.Val, `\`) && !strings.Contains(address.Path, `\`) &&
			!strings.ContainsFunc(attr.Val, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) })
	}
	return false
}

func (b *Bundle) Render(slot string, data Topic, newTab bool) (template.HTML, error) {
	if !b.HasFragment(slot) {
		return "", nil
	}
	return renderThemeFragment(b.templates[slot], data, newTab)
}

func (b *Bundle) HasFragment(slot string) bool { return b != nil && b.templates[slot] != nil }
