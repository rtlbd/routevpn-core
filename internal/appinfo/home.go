package appinfo

import (
	"time"

	"github.com/rtlbd/routevpn-core/internal/users"
)

// Home is what the app's main (VPN) screen shows besides the connection;
// nil for nothing. Its banner is separate from the login screen's
// (ADR-0051).
type Home struct {
	Banner *Banner
}

// At returns h without a banner that has ended at now.
func (h Home) At(now time.Time) Home {
	h.Banner = h.Banner.at(now)
	return h
}

// changed lists the API names of the parts that differ between h and o.
func (h Home) changed(o Home) []string {
	if h.Banner.equal(o.Banner) {
		return nil
	}
	return []string{"home.banner"}
}

// NormalizeHome is NormalizeLogin for the main screen: the banner follows
// the same rules ("home.banner.title.bn").
func NormalizeHome(h Home) (Home, error) {
	var c checker
	out := Home{Banner: c.banner("home.banner", h.Banner)}
	if len(c.errs) > 0 {
		return Home{}, &users.ValidationError{Fields: c.errs}
	}
	return out, nil
}
