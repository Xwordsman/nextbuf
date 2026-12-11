package web

import (
	"net/http"

	"nextbuf/internal/forum/topics"
)

type adminNavPage struct {
	Path  string
	Title string
}

func (app *web) adminDashboard(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	stats, err := topics.Stats(r.Context(), app.store.pool, currentSite(r).Time.Zone)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	app.render(w, r, http.StatusOK, view{
		Kind: "admin-dashboard", Title: "控制台", User: actor, Stats: stats, AdminPage: true,
	})
}

func (app *web) registerAdminSettingsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+adminSiteSettingsPath, app.adminOnly(app.adminSiteSettings))
	mux.HandleFunc("GET "+watermarkPreview, app.adminOnly(app.watermarkPreview))
	mux.HandleFunc("POST "+adminSiteSettingsPath, app.adminOnly(app.adminSiteSettings))
	mux.HandleFunc("GET "+adminCommunityPagesPath, app.adminOnly(app.adminCommunityPages))
	mux.HandleFunc("POST "+adminCommunityPagesPath, app.adminOnly(app.adminCommunityPages))
	mux.HandleFunc("POST "+adminProfileCoverPath, app.adminOnly(app.updateSiteProfileCover))
	mux.HandleFunc("GET "+adminSEOSettingsPath, app.adminOnly(app.adminSEOSettings))
	mux.HandleFunc("POST "+adminSEOSettingsPath, app.adminOnly(app.adminSEOSettings))
	mux.HandleFunc("GET "+adminLinkSettingsPath, app.adminOnly(app.adminLinkSettings))
	mux.HandleFunc("POST "+adminLinkSettingsPath, app.adminOnly(app.adminLinkSettings))
	mux.HandleFunc("GET "+adminTrustPath, app.adminOnly(app.adminTrustSettings))
	mux.HandleFunc("POST "+adminTrustPath, app.adminOnly(app.adminTrustSettings))
	mux.HandleFunc("GET "+adminRegistrationPath, app.adminOnly(app.adminRegistrationSettings))
	mux.HandleFunc("POST "+adminRegistrationPath, app.adminOnly(app.adminRegistrationSettings))
	mux.HandleFunc("GET "+adminPointsPath, app.adminOnly(app.adminPointsSettings))
	mux.HandleFunc("POST "+adminPointsPath, app.adminOnly(app.adminPointsSettings))
	mux.HandleFunc("GET "+adminTimePath, app.adminOnly(app.adminTimeSettings))
	mux.HandleFunc("POST "+adminTimePath, app.adminOnly(app.adminTimeSettings))
	mux.HandleFunc("GET "+adminUploadPath, app.adminOnly(app.adminUploadSettings))
	mux.HandleFunc("POST "+adminUploadPath, app.adminOnly(app.adminUploadSettings))
	mux.HandleFunc("GET "+adminWatermarkPath, app.adminOnly(app.adminWatermarkSettings))
	mux.HandleFunc("POST "+adminWatermarkPath, app.adminOnly(app.adminWatermarkSettings))
	mux.HandleFunc("GET "+adminSearchPath, app.adminOnly(app.adminSearchSettings))
	mux.HandleFunc("POST "+adminSearchPath, app.adminOnly(app.adminSearchSettings))
	mux.HandleFunc("GET "+adminMailPath, app.adminOnly(app.adminMailSettings))
	mux.HandleFunc("POST "+adminMailPath, app.adminOnly(app.adminMailSettings))
	mux.HandleFunc("POST "+adminMailPath+"/test", app.adminOnly(app.adminTestMail))
	mux.HandleFunc("GET "+adminMailPreviewPath, app.adminOnly(app.adminMailPreview))
	mux.HandleFunc("POST "+adminMailPreviewPath, app.adminOnly(app.adminMailPreview))
	mux.HandleFunc("GET "+adminSecurityPath, app.adminOnly(app.adminSecuritySettings))
	mux.HandleFunc("POST "+adminSecurityPath, app.adminOnly(app.adminSecuritySettings))
	mux.HandleFunc("GET "+adminPostingPath, app.adminOnly(app.adminPostingSettings))
	mux.HandleFunc("POST "+adminPostingPath, app.adminOnly(app.adminPostingSettings))
	mux.HandleFunc("GET "+adminTOTPPath, app.adminAuthenticator(app.adminTOTP))
	mux.HandleFunc("POST "+adminTOTPPath, app.adminAuthenticator(app.adminTOTP))
	mux.HandleFunc("GET "+adminEntryPath, app.memberOnly(app.adminEntry))
	mux.HandleFunc("POST "+adminEntryPath, app.memberOnly(app.adminEntry))
	mux.HandleFunc("GET "+adminReviewPath, app.adminOnly(app.adminContentReviews))
	mux.HandleFunc("POST "+adminReviewPath, app.adminOnly(app.adminContentReviews))
}
