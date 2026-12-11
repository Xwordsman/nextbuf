package web

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
)

const topicHighlightAssetPrefix = "/assets/topic-highlight/v1/"

var topicHighlightPresets = [...]struct{ Value, Label string }{
	{"accent", "默认高亮"}, {"red", "红"}, {"orange", "橙"},
	{"green", "绿"}, {"blue", "蓝"}, {"purple", "紫"},
}

var topicHighlightHex = regexp.MustCompile(`^#[0-9a-f]{6}$`)

func topicHighlightAsset(color string) string {
	if !topicHighlightHex.MatchString(color) {
		return ""
	}
	return topicHighlightAssetPrefix + color[1:]
}

// The asset depends only on the color. It works for server-rendered pages and feed fragments.
func serveTopicHighlight(w http.ResponseWriter, r *http.Request) {
	color := "#" + r.PathValue("rgb")
	if !topicHighlightHex.MatchString(color) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	fmt.Fprintf(w, "[data-topic-highlighted=\"%s\"]{--topic-highlight-color:%s}", color, color)
}

type topicHighlightForm struct {
	Preset, Hex string
	Bold        bool
}

func topicHighlightSettings(color string, bold bool) topicHighlightForm {
	if topicHighlightHex.MatchString(color) {
		return topicHighlightForm{Preset: "custom", Hex: color, Bold: bold}
	}
	return topicHighlightForm{Preset: color, Bold: bold}
}

func (f topicHighlightForm) color() (string, error) {
	if f.Preset == "custom" {
		color := strings.ToLower(strings.TrimSpace(f.Hex))
		if topicHighlightHex.MatchString(color) {
			return color, nil
		}
		return "", &threadManagementError{"请输入六位颜色代码，例如 #4A67D6。"}
	}
	for _, preset := range topicHighlightPresets {
		if f.Preset == preset.Value {
			return preset.Value, nil
		}
	}
	return "", &threadManagementError{"请选择标题颜色。"}
}

func (f topicHighlightForm) PreviewColor() string {
	color, err := f.color()
	if err != nil {
		return "accent"
	}
	return color
}

func applyTopicHighlight(ctx context.Context, tx pgx.Tx, topic lockedTopic, post moderationPost, actorID int64, action string, options *topicHighlightForm) error {
	highlighted := action == "highlight"
	color, bold := "accent", false
	if highlighted && options != nil {
		var err error
		color, err = options.color()
		if err != nil {
			return err
		}
		bold = options.Bold
	}
	updated, err := tx.Exec(ctx, `UPDATE topics SET is_highlighted = $2, highlight_color = $3, highlight_bold = $4
		WHERE id = $1 AND (is_highlighted IS DISTINCT FROM $2 OR ($5 AND
		(highlight_color IS DISTINCT FROM $3 OR highlight_bold IS DISTINCT FROM $4)))`,
		topic.id, highlighted, color, bold, options != nil)
	if err != nil || updated.RowsAffected() == 0 {
		return err
	}
	return recordForumEvent(ctx, tx, adminTopicActions[action].Event, topic.nodeID, topic.id, post.id, actorID)
}
