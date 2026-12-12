package config

import (
	"net/url"
	"strings"
)

// AppReleaseConfig tells the mobile apps which versions the Core supports
// (GET /api/v1/app/config). Version codes are the platform's build numbers
// (Android versionCode); 0 means "not set".
type AppReleaseConfig struct {
	// AndroidMinVersionCode is the oldest Android build the Core still
	// serves: older builds ask the user to update
	// (APP_ANDROID_MIN_VERSION_CODE).
	AndroidMinVersionCode int
	// AndroidLatestVersionCode is the newest Android build
	// (APP_ANDROID_LATEST_VERSION_CODE).
	AndroidLatestVersionCode int
	// AndroidUpdateURL is where the update is (APP_ANDROID_UPDATE_URL):
	// an https URL, or empty.
	AndroidUpdateURL string
}

func loadAppRelease(l *loader, c *Config) {
	a := AppReleaseConfig{
		AndroidMinVersionCode:    l.intRange("APP_ANDROID_MIN_VERSION_CODE", 0, 0, 2100000000),
		AndroidLatestVersionCode: l.intRange("APP_ANDROID_LATEST_VERSION_CODE", 0, 0, 2100000000),
		AndroidUpdateURL:         strings.TrimSpace(l.str("APP_ANDROID_UPDATE_URL", "")),
	}
	if a.AndroidLatestVersionCode != 0 && a.AndroidMinVersionCode > a.AndroidLatestVersionCode {
		l.errorf("APP_ANDROID_MIN_VERSION_CODE: must not be greater than APP_ANDROID_LATEST_VERSION_CODE")
	}
	if a.AndroidUpdateURL != "" {
		u, err := url.Parse(a.AndroidUpdateURL)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || len(a.AndroidUpdateURL) > 2048 {
			l.errorf("APP_ANDROID_UPDATE_URL: must be an absolute https URL without credentials")
		}
	}
	c.AppRelease = a
}
