package v1

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"
)

// AppRelease tells the mobile apps which builds the Core supports
// (GET /api/v1/app/config). Version codes are build numbers (Android
// versionCode); 0 means not set.
type AppRelease struct {
	AndroidMinVersionCode    int
	AndroidLatestVersionCode int
	AndroidUpdateURL         string
}

type appConfigView struct {
	Platform          string  `json:"platform"`
	MinVersionCode    int     `json:"min_version_code"`
	LatestVersionCode int     `json:"latest_version_code"`
	UpdateURL         *string `json:"update_url"`
	// Links, About, Login and Home are null when the stored record cannot
	// be read (or does not exist): "not available now", which an app answers by
	// keeping what it showed before. A link or text that is not set is a
	// null member inside them instead.
	Links *appLinksView `json:"links"`
	About *appAboutView `json:"about"`
	Login *appLoginView `json:"login"`
	Home  *appHomeView  `json:"home"`
	// Pages is null as a whole for the same reasons.
	Pages *appPagesView `json:"pages"`
	// Features are this deployment's optional capabilities.
	Features appFeaturesView `json:"features"`
}

// appFeaturesView: the answer is public and the same for every caller, so
// LocalSwitching is true only when every account may use the fleet
// profile (VPN_FLEET_MODE=all); with the mode staff, staff apps learn it
// from the profile itself (ADR-0048). CountryConnect is always true: this
// Core accepts POST /api/v1/vpn/connect country_code (an older one rejects
// the unknown field, so apps send it only when they see this).
type appFeaturesView struct {
	LocalSwitching bool `json:"local_switching"`
	CountryConnect bool `json:"country_connect"`
}

// appInfoReadTimeout bounds the reads of the links and texts and of the
// pages' versions in GET /api/v1/app/config, together. They are two small
// lookups; when the
// database stalls or the pool is exhausted, the update check answers
// without them after this long instead of waiting for the request
// deadline (HTTP_REQUEST_TIMEOUT, 20 s by default, as long as the app
// waits).
const appInfoReadTimeout = 2 * time.Second

// appConfig is GET /api/v1/app/config?platform=android: public, so an app
// can tell an outdated build to update before anyone signs in, and show
// the links, texts, notice and banners administrators set (ADR-0038,
// ADR-0050, ADR-0051) and know which pages are written (ADR-0053). The
// stored record is read on every request (at most appInfoReadTimeout); if
// that fails, the app still gets the version fields, with links, about,
// login, home and pages null so that it keeps its stored copy.
func (h *handlers) appConfig(w http.ResponseWriter, r *http.Request) error {
	platform := r.URL.Query().Get("platform")
	if platform != "android" {
		return fieldCheck{{Field: "platform", Reason: "must be android"}}.err()
	}
	v := appConfigView{
		Platform:          platform,
		MinVersionCode:    h.AppRelease.AndroidMinVersionCode,
		LatestVersionCode: h.AppRelease.AndroidLatestVersionCode,
		Features:          appFeaturesView{LocalSwitching: h.VPN != nil && h.VPN.LocalSwitchingForAll(), CountryConnect: true},
	}
	if u := h.AppRelease.AndroidUpdateURL; u != "" {
		v.UpdateURL = &u
	}
	ctx, cancel := context.WithTimeout(r.Context(), appInfoReadTimeout)
	content, err := h.AppInfo.Public(ctx)
	var pages map[string]int64
	if err == nil && content != nil {
		pages, err = h.AppInfo.PageVersions(ctx)
	}
	cancel()
	if err != nil {
		// Warn, not Error: the answer is degraded but served, and this runs
		// on every request while the database is unwell. A client that went
		// away is not worth a line. The error names the failure, never a
		// stored value.
		if !errors.Is(r.Context().Err(), context.Canceled) {
			h.Log.WarnContext(r.Context(), "app config: the app info could not be read; serving links, about, login, home and pages as null",
				slog.String("error", err.Error()))
		}
		content = nil
	}
	if content != nil {
		links, about := appContentViews(content)
		linkPages(&links, pages, h.SiteURL)
		login, home, versions := newAppLoginView(content.Login), newAppHomeView(content.Home), newAppPagesView(pages)
		v.Links, v.About, v.Login, v.Home, v.Pages = &links, &about, &login, &home, &versions
	}
	return writeData(w, r, http.StatusOK, v)
}
