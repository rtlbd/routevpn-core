package config

import (
	"strings"
	"testing"
)

func TestAppReleaseSettings(t *testing.T) {
	c, err := Load(testSource(t, baseEnv(), nil), ComponentAPI)
	if err != nil {
		t.Fatal(err)
	}
	if a := c.AppRelease; a.AndroidMinVersionCode != 0 || a.AndroidLatestVersionCode != 0 || a.AndroidUpdateURL != "" {
		t.Fatalf("defaults: %+v", a)
	}

	env := baseEnv()
	env["APP_ANDROID_MIN_VERSION_CODE"] = "17"
	env["APP_ANDROID_LATEST_VERSION_CODE"] = "18"
	env["APP_ANDROID_UPDATE_URL"] = "https://example.com/app.apk"
	if c, err = Load(testSource(t, env, nil), ComponentAPI); err != nil {
		t.Fatal(err)
	}
	if a := c.AppRelease; a.AndroidMinVersionCode != 17 || a.AndroidLatestVersionCode != 18 || a.AndroidUpdateURL != "https://example.com/app.apk" {
		t.Fatalf("custom: %+v", a)
	}

	for name, tc := range map[string]struct{ key, value, want string }{
		"min above latest": {"APP_ANDROID_MIN_VERSION_CODE", "19", "must not be greater than"},
		"negative":         {"APP_ANDROID_MIN_VERSION_CODE", "-1", "APP_ANDROID_MIN_VERSION_CODE"},
		"not a number":     {"APP_ANDROID_LATEST_VERSION_CODE", "x", "APP_ANDROID_LATEST_VERSION_CODE"},
		"http URL":         {"APP_ANDROID_UPDATE_URL", "http://example.com/app.apk", "APP_ANDROID_UPDATE_URL"},
		"credentials":      {"APP_ANDROID_UPDATE_URL", "https://u:p@example.com/", "APP_ANDROID_UPDATE_URL"},
		"relative":         {"APP_ANDROID_UPDATE_URL", "/app.apk", "APP_ANDROID_UPDATE_URL"},
	} {
		t.Run(name, func(t *testing.T) {
			e := baseEnv()
			e["APP_ANDROID_MIN_VERSION_CODE"] = "17"
			e["APP_ANDROID_LATEST_VERSION_CODE"] = "18"
			e[tc.key] = tc.value
			_, err := Load(testSource(t, e, nil), ComponentAPI)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%s=%s: %v", tc.key, tc.value, err)
			}
		})
	}
}
