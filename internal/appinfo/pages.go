package appinfo

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/users"
)

// Names of the pages (ADR-0053). Migration 00075 seeds a row for each; the
// application role can neither insert nor delete rows.
const (
	PageFAQ     = "faq"
	PagePrivacy = "privacy"
	PageTerms   = "terms"
)

// PageNames lists the pages in the order the API and the dashboard do.
var PageNames = []string{PageFAQ, PagePrivacy, PageTerms}

// Limits of a page. The apps apply the same ones to what they are served:
// raising one here needs an app release first (docs/modules/app-info.md#pages).
const (
	MaxPageSections = 50
	// MaxSectionTitleChars and MaxSectionTextChars are Unicode code points
	// per language.
	MaxSectionTitleChars = 120
	MaxSectionTextChars  = 4000
	// MaxPageBytes bounds all titles and texts of a page together, in
	// UTF-8 bytes, so that a page stays small to serve and to store.
	MaxPageBytes = 256 << 10
)

// Section is a question and its answer, or a heading and its text. The
// text is plain, with line breaks; a line that starts with "- " is a
// bullet. The JSON names are those of the stored column.
type Section struct {
	Title Text `json:"title"`
	Text  Text `json:"text"`
}

// Page is a stored page. Without sections it is not written yet and is not
// served.
type Page struct {
	Name     string
	Sections []Section
	// Generation grows by one with every change; 1 for the seeded row.
	Generation int64
	// UpdatedAt and UpdatedBy are nil until an administrator saves;
	// UpdatedBy also once that account is deleted.
	UpdatedAt *time.Time
	UpdatedBy *uuid.UUID
}

// NormalizePage returns sections in canonical form, or a
// *users.ValidationError with one entry per invalid value, named by the
// section's position from 0 ("sections.2.title.bn"). Values are trimmed
// and an empty one becomes nil; line breaks become \n. A section needs its
// title and its text in at least one language: the apps show the other
// language when theirs is not set.
func NormalizePage(sections []Section) ([]Section, error) {
	var c checker
	if len(sections) > MaxPageSections {
		c.fail("sections", fmt.Sprintf("must be at most %d", MaxPageSections))
		return nil, &users.ValidationError{Fields: c.errs}
	}
	out := make([]Section, 0, len(sections))
	size := 0
	for i, s := range sections {
		at := fmt.Sprintf("sections.%d", i)
		n := Section{Title: c.text(at+".title", s.Title, MaxSectionTitleChars, true), Text: c.lines(at+".text", s.Text)}
		for _, v := range []*string{n.Title.EN, n.Title.BN, n.Text.EN, n.Text.BN} {
			if v != nil {
				size += len(*v)
			}
		}
		out = append(out, n)
	}
	if size > MaxPageBytes {
		c.fail("sections", fmt.Sprintf("must be at most %d KiB of text in all", MaxPageBytes>>10))
	}
	if len(c.errs) > 0 {
		return nil, &users.ValidationError{Fields: c.errs}
	}
	return out, nil
}

var lineBreaks = strings.NewReplacer("\r\n", "\n", "\r", "\n")

// lines is checker.text for a text of several lines.
func (c *checker) lines(field string, t Text) Text {
	one := func(name string, v *string) *string {
		if v == nil {
			return nil
		}
		s := lineBreaks.Replace(*v)
		return c.value(name, &s, checkLines)
	}
	out := Text{EN: one(field+".en", t.EN), BN: one(field+".bn", t.BN)}
	if out.empty() {
		c.fail(field, "is required in at least one language")
	}
	return out
}

// checkLines returns why v is not an acceptable section text, or "": every
// line follows checkText.
func checkLines(v string) string {
	if utf8.RuneCountInString(v) > MaxSectionTextChars {
		return fmt.Sprintf("must be at most %d characters", MaxSectionTextChars)
	}
	for line := range strings.SplitSeq(v, "\n") {
		if reason := checkText(line, MaxSectionTextChars); reason != "" {
			return reason
		}
	}
	return ""
}

func samePage(a, b []Section) bool {
	return slices.EqualFunc(a, b, func(x, y Section) bool { return x.Title.equal(y.Title) && x.Text.equal(y.Text) })
}
