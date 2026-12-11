package web

import (
	"net/http"
	"net/url"
	"slices"
	"strings"

	"nextbuf/internal/forum/media"
)

var adminForumPages = [...]adminNavPage{
	{Path: adminNodesPath, Title: "节点管理"},
	{Path: adminTopicsPath, Title: "主题管理"},
	{Path: adminRepliesPath, Title: "回帖管理"},
	{Path: adminAttachmentsPath, Title: "附件管理"},
	{Path: adminReportsPath, Title: "举报管理"},
}

func isAdminForumPath(path string) bool {
	if target, err := url.ParseRequestURI(path); err == nil {
		if target.Path == adminNodeReviewPath {
			return true
		}
		if rest, ok := strings.CutPrefix(target.Path, adminNodeReviewPath+"/"); ok {
			id, action, _ := strings.Cut(rest, "/")
			return parseAdminNodeID(id) > 0 && action == "review"
		}
		if rest, ok := strings.CutPrefix(target.Path, adminNodesPath+"/"); ok {
			id, action, _ := strings.Cut(rest, "/")
			if action == "members" {
				return parseAdminNodeID(id) > 0
			}
		}
	}
	if path == adminNodesPath+"/new" || path == adminNodeCategoriesPath || path == adminNodeCategoriesPath+"/new" {
		return true
	}
	if rest, ok := strings.CutPrefix(path, adminNodeCategoriesPath+"/"); ok {
		id, action, _ := strings.Cut(rest, "/")
		return parseAdminNodeID(id) > 0 && (action == "edit" || action == "delete")
	}
	if rest, ok := strings.CutPrefix(path, adminNodesPath+"/"); ok {
		id, action, _ := strings.Cut(rest, "/")
		return parseAdminNodeID(id) > 0 && (action == "edit" || action == "delete" || action == "logo")
	}
	if target, err := url.ParseRequestURI(path); err == nil {
		if target.Path == adminTopicsPath || target.Path == adminRepliesPath || target.Path == adminAttachmentsPath || target.Path == adminReportsPath {
			return true
		}
		if rest, ok := strings.CutPrefix(target.Path, adminAttachmentsPath+"/"); ok {
			key, action, _ := strings.Cut(rest, "/")
			return media.ValidUploadKey(key) && (action == "file" || action == "delete")
		}
		if rest, ok := strings.CutPrefix(target.Path, adminRepliesPath+"/"); ok {
			id, action, _ := strings.Cut(rest, "/")
			return parseAdminNodeID(id) > 0 && (action == "action" || action == "destroy")
		}
		if rest, ok := strings.CutPrefix(target.Path, adminTopicsPath+"/"); ok {
			id, action, hasAction := strings.Cut(rest, "/")
			if parseAdminNodeID(id) == 0 {
				return false
			}
			switch action {
			case "":
				return !hasAction
			case "edit", "action", "destroy":
				return true
			default:
				key, ok := strings.CutPrefix(action, "files/")
				return ok && media.ValidUploadKey(key)
			}
		}
	}
	return slices.ContainsFunc(adminForumPages[:], func(page adminNavPage) bool {
		return page.Path == path
	})
}

func (app *web) registerAdminForumRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+adminNodesPath, app.adminOnly(app.adminNodes))
	mux.HandleFunc("GET "+adminNodesPath+"/{id}/logo", app.adminOnly(app.previewNodeLogo))
	mux.HandleFunc("GET "+adminNodeReviewPath, app.adminOnly(privateRoute(app.adminNodeApplications)))
	mux.HandleFunc("GET "+adminNodeCategoriesPath, app.adminOnly(app.adminNodeCategories))
	mux.HandleFunc("POST "+adminNodesPath+"/reclassify", app.adminOnly(app.adminNodeReclassify))
	mux.HandleFunc("GET "+adminTopicsPath, app.backendOnly(app.adminTopics))
	mux.HandleFunc("GET "+adminTopicsPath+"/{id}", app.backendOnly(app.adminTopicPreview))
	mux.HandleFunc("POST "+adminTopicsPath+"/{id}/action", app.backendOnly(app.adminTopicAction))
	mux.HandleFunc("GET "+adminTopicsPath+"/{id}/files/{key}", app.backendOnly(app.adminTopicUpload))
	mux.HandleFunc("GET "+adminRepliesPath, app.backendOnly(app.adminReplies))
	mux.HandleFunc("POST "+adminRepliesPath+"/{id}/action", app.backendOnly(app.adminReplyAction))
	mux.HandleFunc("GET "+adminAttachmentsPath, app.backendOnly(app.adminAttachments))
	mux.HandleFunc("GET "+adminAttachmentsPath+"/{key}/file", app.backendOnly(app.adminAttachmentFile))
	mux.HandleFunc("GET "+adminReportsPath, app.backendOnly(app.adminReports))
	mux.HandleFunc("POST "+adminReportsPath+"/{id}/resolve", app.backendOnly(app.adminResolveReport))
	mux.HandleFunc("POST "+adminReportsPath+"/node/{id}/resolve", app.backendOnly(app.adminResolveNodeReport))
	for _, method := range []string{"GET ", "POST "} {
		mux.HandleFunc(method+adminNodeReviewPath+"/{id}/review", app.adminOnly(privateRoute(app.adminNodeApplication)))
		mux.HandleFunc(method+adminNodesPath+"/{id}/members", app.adminOnly(privateRoute(app.nodeManage)))
		mux.HandleFunc(method+adminNodesPath+"/new", app.adminOnly(app.adminNodeForm))
		mux.HandleFunc(method+adminNodesPath+"/{id}/edit", app.adminOnly(app.adminNodeForm))
		mux.HandleFunc(method+adminNodesPath+"/{id}/delete", app.adminOnly(app.adminNodeDelete))
		mux.HandleFunc(method+adminNodeCategoriesPath+"/new", app.adminOnly(app.adminNodeCategory))
		mux.HandleFunc(method+adminNodeCategoriesPath+"/{id}/edit", app.adminOnly(app.adminNodeCategory))
		mux.HandleFunc(method+adminNodeCategoriesPath+"/{id}/delete", app.adminOnly(app.adminNodeCategory))
		mux.HandleFunc(method+adminTopicsPath+"/{id}/edit", app.backendOnly(app.adminEditTopic))
		mux.HandleFunc(method+adminTopicsPath+"/{id}/destroy", app.backendOnly(app.adminTopicDestroy))
		mux.HandleFunc(method+adminRepliesPath+"/{id}/destroy", app.backendOnly(app.adminReplyDestroy))
		mux.HandleFunc(method+adminAttachmentsPath+"/{key}/delete", app.backendOnly(app.adminAttachmentDelete))
	}
}
