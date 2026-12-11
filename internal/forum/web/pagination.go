package web

import (
	"encoding/base64"
	"strconv"
	"strings"
	"time"

	"nextbuf/internal/forum/pagination"
	"nextbuf/internal/forum/topics"
)

func decodeTopicCursor(value, order string) (*topics.Cursor, error) {
	if value == "" {
		return nil, nil
	}
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(value)
	if err != nil {
		return nil, pagination.ErrCursor
	}
	stamp, idString, found := strings.Cut(string(decoded), "/")
	if !found {
		return nil, pagination.ErrCursor
	}
	activity, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		return nil, pagination.ErrCursor
	}
	idString, replyString, hasReplies := strings.Cut(idString, "/")
	if hasReplies != (order == "hot") {
		return nil, pagination.ErrCursor
	}
	id, err := strconv.ParseInt(idString, 10, 64)
	if err != nil || id <= 0 {
		return nil, pagination.ErrCursor
	}
	cursor := &topics.Cursor{Time: activity, ID: id}
	if hasReplies {
		replies, err := strconv.ParseInt(replyString, 10, 32)
		if err != nil || replies < 1 {
			return nil, pagination.ErrCursor
		}
		count := int(replies)
		cursor.Replies = &count
	}
	return cursor, nil
}
