package web

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"nextbuf/internal/forum/media"
)

const (
	adminUploadPath = adminPath + "/settings/uploads"
	maxUploadMB     = 50
	maxUploadQuota  = 10000
)

type uploadSettings struct {
	Extensions   string `json:"extensions"`
	ImageMB      int    `json:"image_mb"`
	AttachmentMB int    `json:"attachment_mb"`
	AvatarMB     int    `json:"avatar_mb"`
	DailyLimit   int    `json:"daily_limit"`
	PostLimit    *int   `json:"post_limit,omitempty"`
	Storage      string `json:"storage"`
	Directory    string `json:"directory"`
	Naming       string `json:"naming"`
	WebP         bool   `json:"webp"`
}

func (s uploadSettings) PostFileLimit() int {
	if s.PostLimit == nil {
		return maxPostFiles
	}
	return *s.PostLimit
}

func defaultUploadSettings() uploadSettings {
	return uploadSettings{
		Extensions: "jpg,jpeg,png,gif,webp,zip,rar,7z,txt,pdf,doc,docx",
		ImageMB:    5, AttachmentMB: 10, AvatarMB: 2, DailyLimit: 50,
		Storage: "local", Directory: "uploads", Naming: "uuid", WebP: true,
	}
}

func (s uploadSettings) Accept(avatar bool) string {
	var extensions []string
	for ext := range strings.SplitSeq(s.Extensions, ",") {
		if !avatar || uploadImageTypes[ext] != "" {
			extensions = append(extensions, "."+ext)
		}
	}
	return strings.Join(extensions, ",")
}

type uploadSettingsForm struct {
	Values       uploadSettings
	Errors       map[string]string
	Saved        bool
	MaxPostFiles int
}

var uploadExtension = regexp.MustCompile(`^[a-z0-9]{1,12}$`)

func (app *web) adminUploadSettings(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	data := view{Kind: "admin-uploads", Title: "上传设置", User: actor, AdminPage: true}
	form := &data.UploadForm
	form.Values = currentSite(r).Uploads
	form.MaxPostFiles = maxPostFiles
	if r.Method == http.MethodGet {
		form.Saved = r.URL.Query().Get("saved") == "1"
		app.render(w, r, http.StatusOK, data)
		return
	}
	if !parseForm(w, r) {
		form.Errors = map[string]string{"form": "无法读取设置，请重新提交。"}
		app.render(w, r, http.StatusBadRequest, data)
		return
	}
	issues := make(map[string]string)
	form.Errors = issues
	input := r.PostForm
	number := func(key string, min, max int) int {
		value, err := strconv.Atoi(input.Get(key))
		if err != nil || value < min || value > max {
			issues[key] = "请输入 " + strconv.Itoa(min) + " 至 " + strconv.Itoa(max) + " 之间的整数。"
		}
		return value
	}
	settings := uploadSettings{
		Extensions: strings.TrimSpace(input.Get("extensions")),
		ImageMB:    number("image_mb", 1, maxUploadMB), AttachmentMB: number("attachment_mb", 1, maxUploadMB),
		AvatarMB: number("avatar_mb", 1, maxUploadMB), DailyLimit: number("daily_limit", 0, maxUploadQuota),
		Storage: input.Get("storage"), Directory: strings.TrimSuffix(strings.TrimSpace(input.Get("directory")), "/"),
		Naming: input.Get("naming"), WebP: input.Get("webp") == "on",
	}
	postLimit := number("post_limit", 0, maxPostFiles)
	settings.PostLimit = &postLimit
	form.Values = settings
	var extensions []string
	seen := make(map[string]bool)
	for part := range strings.SplitSeq(strings.ReplaceAll(settings.Extensions, "，", ","), ",") {
		ext := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(part)), ".")
		if !uploadExtension.MatchString(ext) || len(extensions) >= 64 && !seen[ext] {
			issues["extensions"] = "请输入最多 64 个有效扩展名，用逗号分隔。"
			break
		}
		if !seen[ext] {
			seen[ext] = true
			extensions = append(extensions, ext)
		}
	}
	if settings.Storage != "local" {
		issues["storage"] = "请选择本地磁盘存储。"
	}
	if len(settings.Directory) > 160 || !media.ValidUploadDirectory(settings.Directory) {
		issues["directory"] = "请输入有效的相对目录，例如 uploads 或 data/uploads。"
	}
	switch settings.Naming {
	case "uuid", "datetime-random", "md5", "millis-random", "original-random":
	default:
		issues["naming"] = "请选择一个文件命名策略。"
	}
	if input.Get("webp") != "on" && input.Get("webp") != "off" {
		issues["webp"] = "请选择开启或关闭。"
	}
	if len(issues) != 0 {
		app.render(w, r, http.StatusUnprocessableEntity, data)
		return
	}
	if err := ensureUploadDirectory(settings.Directory); err != nil {
		issues["directory"] = "无法在站点工作目录中创建此目录，请检查路径和权限。"
		app.render(w, r, http.StatusUnprocessableEntity, data)
		return
	}
	settings.Extensions = strings.Join(extensions, ",")
	if _, err := app.store.pool.Exec(r.Context(), `UPDATE site_settings SET upload_settings = $1 WHERE singleton`, settings); err != nil {
		app.databaseError(w, r, err)
		return
	}
	seeOther(w, r, adminUploadPath+"?saved=1")
}
