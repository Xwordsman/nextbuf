package pagination

import (
	"errors"
	"net/url"
	"slices"
	"strings"
)

type Request struct {
	Cursor string
	Before bool
}

type Links struct {
	Previous string
	Next     string
	First    string
}

type NumberedLink struct {
	Number  int64
	URL     string
	Current bool
}

func Numbered(current, total int64, pageURL func(int64) string) []NumberedLink {
	if total <= 1 {
		return nil
	}
	var links []NumberedLink
	addRange := func(first, last int64) {
		if len(links) != 0 && links[len(links)-1].Number+1 < first {
			links = append(links, NumberedLink{})
		}
		for page := first; page <= last; page++ {
			links = append(links, NumberedLink{Number: page, URL: pageURL(page), Current: page == current})
		}
	}
	if total <= 7 {
		addRange(1, total)
	} else {
		addRange(1, 1)
		addRange(max(2, min(current-2, total-5)), min(total-1, max(current+2, 6)))
		addRange(total, total)
	}
	return links
}

var ErrCursor = errors.New("invalid page cursor")

func ReadRequest(query url.Values) (Request, error) {
	for key, values := range query {
		if key != "after" && key != "before" {
			continue
		}
		if len(values) != 1 || values[0] == "" || len(values[0]) > 128 || query.Has("after") && query.Has("before") {
			return Request{}, ErrCursor
		}
		return Request{Cursor: values[0], Before: key == "before"}, nil
	}
	return Request{}, nil
}

func Slice[T any](items []T, size int, request Request, path string, key func(T) string) ([]T, Links) {
	if len(items) == 0 && request.Cursor != "" {
		return items, Links{First: path}
	}
	if len(items) == 0 {
		return items, Links{}
	}
	hasMore := len(items) > size
	if hasMore {
		items = items[:size]
	}
	hasPrevious, hasNext := request.Cursor != "", hasMore
	if request.Before {
		slices.Reverse(items)
		hasPrevious, hasNext = hasMore, true
	}
	var links Links
	separator := "?"
	if strings.Contains(path, "?") {
		separator = "&"
	}
	if hasPrevious {
		links.Previous = path + separator + "before=" + url.QueryEscape(key(items[0]))
	}
	if hasNext {
		links.Next = path + separator + "after=" + url.QueryEscape(key(items[len(items)-1]))
	}
	return items, links
}
