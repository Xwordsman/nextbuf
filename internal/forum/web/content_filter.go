package web

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/net/html"

	"nextbuf/internal/plugins/markdown"
)

var (
	errSensitiveContent       = errors.New("内容包含敏感词，请修改后重新提交。")
	errInvalidFilteredContent = errors.New("净化后的标题或正文为空，或超过长度限制，请修改后重新提交。")
	errContentQueued          = errors.New("内容已提交审核，审核通过后将公开显示。")
	errImageReplyText         = errors.New("图片回复需要附带文字。")
)

func checkImageReply(body string, minimum int, requireText bool) error {
	images, text := markdown.ImageContent(body)
	if len(images) == 0 {
		// A literal example or an incomplete image link is still a text reply.
		text = body
	}
	length := nonWhitespaceLength(text)
	if len(images) > 0 && length == 0 {
		if requireText {
			return errImageReplyText
		}
		return nil
	}
	if length < minimum {
		return &postBodyLengthError{min: minimum}
	}
	return nil
}

type postBodyLengthError struct{ min int }

type postTitleLengthError struct{ min int }

func (e *postTitleLengthError) Error() string {
	return fmt.Sprintf("标题至少需要 %d 个非空白字符。", e.min)
}

func (e *postBodyLengthError) Error() string {
	return fmt.Sprintf("正文至少需要 %d 个非空白字符。", e.min)
}

func nonWhitespaceLength(text string) int {
	count := 0
	for _, r := range text {
		if !unicode.IsSpace(r) {
			count++
		}
	}
	return count
}

func parseSensitiveWords(input string) ([]string, error) {
	var words []string
	seen := make(map[string]bool)
	for _, item := range strings.FieldsFunc(input, func(r rune) bool { return r == ',' || r == '，' || r == '\n' }) {
		word := strings.TrimSpace(item)
		key := strings.ToLower(word)
		if word == "" || seen[key] {
			continue
		}
		if len(words) >= 128 || !validPublishText(word, 64, false) || strings.HasPrefix(word, "*") ||
			strings.HasSuffix(word, "*") || strings.Contains(word, "**") || strings.Count(word, "*") > 2 {
			return nil, errors.New("最多 128 个词，每个最多 64 个字符。通配符 * 只能位于词中间，每个词最多两个且不能相邻。")
		}
		words = append(words, word)
		seen[key] = true
	}
	return words, nil
}

func stripHTMLTags(value string) string {
	var out strings.Builder
	tokens := html.NewTokenizer(strings.NewReader(value))
	for {
		switch tokens.Next() {
		case html.ErrorToken:
			return out.String()
		case html.TextToken:
			out.Write(tokens.Raw())
		case html.StartTagToken:
			tokens.NextIsNotRawText()
		}
	}
}

// Nil fields are outside the operation, such as the body in a metadata-only edit.
func (s securitySettings) filterContent(title, body *string, minBodyLength, minTitleLength int, markdownBody bool) (bool, error) {
	var pattern *regexp.Regexp
	if len(s.Words) != 0 {
		alternatives := make([]string, 0, len(s.Words))
		for _, word := range s.Words {
			alternatives = append(alternatives, strings.ReplaceAll(regexp.QuoteMeta(word), `\*`, `[^\s]*?`))
		}
		var err error
		pattern, err = regexp.Compile(`(?i)(?:` + strings.Join(alternatives, "|") + `)`)
		if err != nil {
			return false, err
		}
		pattern.Longest()
	}
	matched := false
	for _, field := range []struct {
		value     *string
		limit     int
		minimum   int
		multiline bool
	}{{title, postTitleLimit, minTitleLength, false}, {body, postBodyLimit, minBodyLength, true}} {
		if field.value == nil {
			continue
		}
		if s.TextMode == "strip" {
			*field.value = stripHTMLTags(*field.value)
			if !field.multiline || !markdownBody {
				*field.value = strings.TrimSpace(*field.value)
			}
		}
		if field.minimum > 0 && nonWhitespaceLength(*field.value) < field.minimum {
			if !field.multiline {
				return false, &postTitleLengthError{min: field.minimum}
			}
			return false, &postBodyLengthError{min: field.minimum}
		}
		if pattern != nil {
			if s.WordAction == "mask" {
				*field.value = pattern.ReplaceAllLiteralString(*field.value, "***")
			} else if pattern.MatchString(*field.value) {
				matched = true
			}
		}
		if *field.value == "" || !validPublishText(*field.value, field.limit, field.multiline) {
			return false, errInvalidFilteredContent
		}
	}
	if matched && s.WordAction == "reject" {
		return false, errSensitiveContent
	}
	return matched && s.WordAction == "review", nil
}
