package v1

import (
	"net/http"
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
}

// appConfig is GET /api/v1/app/config?platform=android: public, so an app
// can tell an outdated build to update before anyone signs in.
func (h *handlers) appConfig(w http.ResponseWriter, r *http.Request) error {
	platform := r.URL.Query().Get("platform")
	if platform != "android" {
		return fieldCheck{{Field: "platform", Reason: "must be android"}}.err()
	}
	v := appConfigView{
		Platform:          platform,
		MinVersionCode:    h.AppRelease.AndroidMinVersionCode,
		LatestVersionCode: h.AppRelease.AndroidLatestVersionCode,
	}
	if u := h.AppRelease.AndroidUpdateURL; u != "" {
		v.UpdateURL = &u
	}
	return writeData(w, r, http.StatusOK, v)
}
