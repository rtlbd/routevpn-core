package v1

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rtlbd/routevpn-core/internal/billing"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/httpx"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// The request checks of the creation endpoints (ADR-0045) answer before any
// service is called: these handlers have none.
func TestCreateUserRequestValidation(t *testing.T) {
	h := &handlers{Deps{Log: logger.Discard()}}
	const plan = "0193f4a0-0000-7000-8000-000000000001"
	const pw = "a handed over passphrase"
	for _, tc := range []struct {
		name   string
		hf     func(http.ResponseWriter, *http.Request) error
		body   string
		fields string
	}{
		{"admin: no e-mail", h.adminInviteUser, `{}`, "email"},
		{"admin: empty password", h.adminInviteUser, `{"email":"a@example.com","password":""}`, "password"},
		{"admin: blank name", h.adminInviteUser, `{"email":"a@example.com","name":" "}`, "name"},
		{"admin: plan without password", h.adminInviteUser, `{"email":"a@example.com","plan":{"plan_id":"` + plan + `","sale":"free"}}`, "plan"},
		{"admin: paid without currency and reference", h.adminInviteUser,
			`{"email":"a@example.com","password":"` + pw + `","plan":{"plan_id":"` + plan + `","sale":"paid"}}`, "plan.currency,plan.reference"},
		{"admin: paid with an empty reference and a lower-case currency", h.adminInviteUser,
			`{"email":"a@example.com","password":"` + pw + `","plan":{"plan_id":"` + plan + `","sale":"paid","currency":"bdt","reference":" "}}`,
			"plan.currency,plan.reference"},
		{"admin: paid with a reason", h.adminInviteUser,
			`{"email":"a@example.com","password":"` + pw + `","plan":{"plan_id":"` + plan + `","sale":"paid","currency":"BDT","reference":"r","reason":"x"}}`,
			"plan.reason"},
		{"admin: free with payment fields", h.adminInviteUser,
			`{"email":"a@example.com","password":"` + pw + `","plan":{"plan_id":"` + plan + `","sale":"free","currency":"BDT","reference":"r","note":"n"}}`,
			"plan.currency,plan.reference,plan.note"},
		{"admin: bad plan id and sale", h.adminInviteUser,
			`{"email":"a@example.com","password":"` + pw + `","plan":{"plan_id":"x","sale":"gift"}}`, "plan.plan_id,plan.sale"},
		{"reseller: plan without password", h.resellerInviteCustomer, `{"email":"a@example.com","plan_id":"` + plan + `"}`, "plan_id"},
		{"reseller: bad plan id", h.resellerInviteCustomer, `{"email":"a@example.com","password":"` + pw + `","plan_id":"x"}`, "plan_id"},
		{"reseller: empty password", h.resellerInviteCustomer, `{"email":"a@example.com","password":""}`, "password"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			req = req.WithContext(authctx.With(context.Background(), &authctx.Principal{}))
			rec := httptest.NewRecorder()
			h.wrap(tc.hf)(rec, req)
			var out struct {
				Error struct {
					Code    string `json:"code"`
					Details []struct {
						Field string `json:"field"`
					} `json:"details"`
				} `json:"error"`
			}
			_ = json.Unmarshal(rec.Body.Bytes(), &out)
			var fields []string
			for _, d := range out.Error.Details {
				fields = append(fields, d.Field)
			}
			if rec.Code != 422 || out.Error.Code != string(httpx.CodeValidationFailed) || strings.Join(fields, ",") != tc.fields {
				t.Fatalf("%d %s, want 422 on %s", rec.Code, rec.Body.String(), tc.fields)
			}
			if strings.Contains(rec.Body.String(), pw) {
				t.Fatal("the password is in the response")
			}
		})
	}
}

func TestPrefixFields(t *testing.T) {
	names := map[string]bool{"currency": true, "reference": true}
	err := prefixFields(apiError(billing.ErrNoPrice), "plan.", names)
	var he *httpx.Error
	if !errors.As(err, &he) || he.Details[0].Field != "plan.currency" {
		t.Fatalf("no price: %v", err)
	}
	err = prefixFields(apiError(&users.ValidationError{Fields: []users.FieldError{{Field: "email", Reason: "x"}, {Field: "reference", Reason: "y"}}}),
		"plan.", names)
	if !errors.As(err, &he) || he.Details[0].Field != "email" || he.Details[1].Field != "plan.reference" {
		t.Fatalf("mixed: %+v", he.Details)
	}
	plain := errors.New("boom")
	if got := prefixFields(plain, "plan.", names); !errors.Is(got, plain) {
		t.Fatalf("other errors pass through: %v", got)
	}
}
