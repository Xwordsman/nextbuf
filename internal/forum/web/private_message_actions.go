package web

import (
	"bytes"
	"errors"
	"image"
	"io"
	"net/http"
	"time"

	"nextbuf/internal/forum/media"
	"nextbuf/internal/forum/messages"
)

func parsePrivateMessageForm(w http.ResponseWriter, r *http.Request) bool {
	const formLimit = 160 << 10
	if !multipartUpload(r) {
		return parseFormWithLimit(w, r, formLimit)
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(80 * time.Second))
	r.Body = http.MaxBytesReader(w, r.Body, messages.ImageLimit+formLimit)
	return r.ParseMultipartForm(512<<10) == nil
}

func readPrivateImage(r *http.Request) (messages.Image, error) {
	var result messages.Image
	if r.MultipartForm == nil || len(r.MultipartForm.File) == 0 {
		return result, nil
	}
	files := r.MultipartForm.File["image"]
	if len(files) != 1 || len(r.MultipartForm.File) != 1 {
		return result, errors.New("每条消息可发送一张图片。")
	}
	file := files[0]
	if file.Filename == "" || file.Size == 0 {
		return result, errors.New("请选择有效图片。")
	}
	if file.Size > messages.ImageLimit {
		return result, errors.New("图片大小不能超过 5 MB。")
	}
	source, err := file.Open()
	if err != nil {
		return result, errors.New("无法读取图片。")
	}
	defer source.Close()
	data, err := io.ReadAll(io.LimitReader(source, messages.ImageLimit+1))
	if err != nil || len(data) > messages.ImageLimit {
		return result, errors.New("无法读取图片。")
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "jpeg" && format != "png" && format != "gif" && format != "webp") || config.Width < 1 || config.Height < 1 {
		return result, errors.New("请选择有效的 JPG、PNG、GIF 或 WebP 图片。")
	}
	if config.Height > media.MaxImagePixels || config.Width > media.MaxImagePixels/config.Height {
		return result, errors.New("图片的像素总数不能超过 800 万。")
	}
	if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
		return result, errors.New("无法解码图片，请选择其他文件。")
	}
	return messages.Image{Data: data, Type: "image/" + format, Width: config.Width, Height: config.Height}, nil
}

func servePrivateMessageImage(w http.ResponseWriter, r *http.Request, image messages.Image) {
	w.Header().Set("Content-Type", image.Type)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(image.Data))
}

func (app *web) privateMessageImage(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	conversation, message := parseAdminNodeID(r.PathValue("conversation")), parseAdminNodeID(r.PathValue("message"))
	image, err := messages.GetImage(r.Context(), app.store.pool, actor.ID, conversation, message)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	servePrivateMessageImage(w, r, image)
}

func (app *web) deletePrivateMessage(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	conversation, message := parseAdminNodeID(r.PathValue("conversation")), parseAdminNodeID(r.PathValue("message"))
	if err := messages.Delete(r.Context(), app.store.pool, actor.ID, conversation, message); err != nil {
		app.contentError(w, r, err)
		return
	}
	if r.Header.Get("Accept") == "application/json" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	seeOther(w, r, messages.MessageLocation(conversation, message))
}

func (app *web) readAllPrivateMessages(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if err := messages.MarkAllRead(r.Context(), app.store.pool, actor.ID); err != nil {
		app.databaseError(w, r, err)
		return
	}
	if r.Header.Get("Accept") == "application/json" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	seeOther(w, r, messages.Path)
}
