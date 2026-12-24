package v1

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/appinfo"
	"github.com/rtlbd/routevpn-core/internal/platform/httpx"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// The FAQ, privacy policy and terms of service (ADR-0053): served to the
// apps and the public website by GET /api/v1/app/pages/{page}, written by
// the admin endpoints below. The service checks app:read and app:write as
// well as the route table.

type appSectionView struct {
	Title appTextView `json:"title"`
	Text  appTextView `json:"text"`
}

type appPageView struct {
	Page string `json:"page"`
	// Version is the page's generation: what GET /api/v1/app/config names.
	Version   int64            `json:"version"`
	UpdatedAt *time.Time       `json:"updated_at"`
	Sections  []appSectionView `json:"sections"`
}

type adminAppPageView struct {
	Page       string           `json:"page"`
	Sections   []appSectionView `json:"sections"`
	Generation int64            `json:"generation"`
	UpdatedAt  *time.Time       `json:"updated_at"`
	UpdatedBy  *uuid.UUID       `json:"updated_by"`
}

func newAppSectionViews(sections []appinfo.Section) []appSectionView {
	out := make([]appSectionView, len(sections))
	for i, s := range sections {
		out[i] = appSectionView{Title: appTextView(s.Title), Text: appTextView(s.Text)}
	}
	return out
}

func newAdminAppPageView(p *appinfo.Page) adminAppPageView {
	return adminAppPageView{Page: p.Name, Sections: newAppSectionViews(p.Sections), Generation: p.Generation,
		UpdatedAt: utc(p.UpdatedAt), UpdatedBy: p.UpdatedBy}
}

// appPagesView names the version of each written page; null for one that
// is not written.
type appPagesView struct {
	FAQ     *int64 `json:"faq"`
	Privacy *int64 `json:"privacy"`
	Terms   *int64 `json:"terms"`
}

func newAppPagesView(versions map[string]int64) appPagesView {
	at := func(name string) *int64 {
		if v, ok := versions[name]; ok {
			return &v
		}
		return nil
	}
	return appPagesView{FAQ: at(appinfo.PageFAQ), Privacy: at(appinfo.PagePrivacy), Terms: at(appinfo.PageTerms)}
}

// linkPages points the links of the written pages at their public address
// on the website at siteURL, for apps from before ADR-0053, which open the
// links in a browser. Those apps accept only https links, so without an
// https address the stored links stay.
func linkPages(links *appLinksView, versions map[string]int64, siteURL string) {
	if !strings.HasPrefix(siteURL, "https://") {
		return
	}
	for name, link := range map[string]**string{appinfo.PageFAQ: &links.FAQ, appinfo.PagePrivacy: &links.Privacy, appinfo.PageTerms: &links.Terms} {
		if _, written := versions[name]; written {
			u := siteURL + "/" + name
			*link = &u
		}
	}
}

// appPage is GET /api/v1/app/pages/{page}: public, 404 for a page that is
// not written.
func (h *handlers) appPage(w http.ResponseWriter, r *http.Request) error {
	p, err := h.AppInfo.PublicPage(r.Context(), chi.URLParam(r, "page"))
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, appPageView{Page: p.Name, Version: p.Generation, UpdatedAt: utc(p.UpdatedAt), Sections: newAppSectionViews(p.Sections)})
}

func (h *handlers) adminListAppPages(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	pages, err := h.AppInfo.Pages(r.Context(), p)
	if err != nil {
		return err
	}
	out := make([]adminAppPageView, len(pages))
	for i, pg := range pages {
		out[i] = newAdminAppPageView(pg)
	}
	return writeData(w, r, http.StatusOK, out)
}

type appSectionInput struct {
	Title appTextInput `json:"title"`
	Text  appTextInput `json:"text"`
}

func (h *handlers) adminSaveAppPage(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req struct {
		BaseGeneration *int64             `json:"base_generation"`
		Sections       *[]appSectionInput `json:"sections"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var errs fieldCheck
	switch {
	case req.BaseGeneration == nil:
		errs = append(errs, httpx.FieldError{Field: "base_generation", Reason: "is required: the generation you edited"})
	case *req.BaseGeneration < 1:
		errs = append(errs, httpx.FieldError{Field: "base_generation", Reason: "must be at least 1"})
	}
	var sections []appinfo.Section
	if req.Sections == nil {
		errs = append(errs, httpx.FieldError{Field: "sections", Reason: "is required: a list, empty to take the page off"})
	} else {
		for _, s := range *req.Sections {
			sections = append(sections, appinfo.Section{Title: appinfo.Text(s.Title), Text: appinfo.Text(s.Text)})
		}
	}
	// Every invalid value at once, with the rules the service applies.
	if _, err := appinfo.NormalizePage(sections); err != nil {
		var ve *users.ValidationError
		if !errors.As(err, &ve) {
			return err
		}
		for _, f := range ve.Fields {
			errs = append(errs, httpx.FieldError{Field: f.Field, Reason: f.Reason})
		}
	}
	if err := errs.err(); err != nil {
		return err
	}
	page, err := h.AppInfo.SavePage(r.Context(), p, chi.URLParam(r, "page"), *req.BaseGeneration, sections)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newAdminAppPageView(page))
}
