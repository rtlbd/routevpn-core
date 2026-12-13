package v1

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/rtlbd/routevpn-core/internal/platform/httpx"
	"github.com/rtlbd/routevpn-core/internal/users"
)

func chiURLParam(r *http.Request, name string) string { return chi.URLParam(r, name) }

func (h *handlers) profileResponse(w http.ResponseWriter, r *http.Request, u *users.User, status int) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	roles, err := h.Admin.UserRoles(r.Context(), p.UserID)
	if err != nil {
		return err
	}
	view := newProfileView(u, p, roles)
	if u.Kind == users.KindCard && h.Cards != nil {
		hint, err := h.Cards.AccountCardHint(r.Context(), u.ID)
		if err != nil {
			return err
		}
		if hint != "" {
			view.CardLast4 = &hint
		}
	}
	return writeData(w, r, status, view)
}

func (h *handlers) getProfile(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	u, err := h.Users.Get(r.Context(), p.UserID)
	if err != nil {
		return err
	}
	return h.profileResponse(w, r, u, http.StatusOK)
}

type profilePatchRequest struct {
	DisplayName optString `json:"display_name"`
	Locale      optString `json:"locale"`
	Timezone    optString `json:"timezone"`
}

// toPatch converts the request; display_name may be null (cleared), the
// other fields may not.
func (req profilePatchRequest) toPatch() (users.ProfilePatch, error) {
	var patch users.ProfilePatch
	var fc fieldCheck
	if req.DisplayName.Set {
		if req.DisplayName.Null {
			patch.ClearDisplayName = true
		} else {
			v := req.DisplayName.Value
			patch.DisplayName = &v
		}
	}
	for _, f := range []struct {
		name string
		v    optString
		dst  **string
	}{{"locale", req.Locale, &patch.Locale}, {"timezone", req.Timezone, &patch.Timezone}} {
		if !f.v.Set {
			continue
		}
		if f.v.Null {
			fc = append(fc, httpxField(f.name, "must not be null"))
			continue
		}
		v := f.v.Value
		*f.dst = &v
	}
	return patch, fc.err()
}

func (h *handlers) updateProfile(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req profilePatchRequest
	if err := decode(r, &req); err != nil {
		return err
	}
	patch, err := req.toPatch()
	if err != nil {
		return err
	}
	u, err := h.Users.UpdateOwnProfile(r.Context(), p, patch)
	if err != nil {
		return err
	}
	return h.profileResponse(w, r, u, http.StatusOK)
}

func (h *handlers) changePassword(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	fc.required("current_password", req.CurrentPassword, maxPasswordBytes)
	fc.required("new_password", req.NewPassword, maxPasswordBytes)
	if err := fc.err(); err != nil {
		return err
	}
	if err := h.Auth.ChangePassword(r.Context(), p, req.CurrentPassword, req.NewPassword); err != nil {
		return err
	}
	return noContent(w)
}

func (h *handlers) deleteAccount(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req struct {
		Password string `json:"password"`
		Code     string `json:"code"`
		// CardCode confirms the deletion of a card account, which has no
		// password: the number of a card it redeemed.
		CardCode string `json:"card_code"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	if req.CardCode != "" {
		fc.optional("card_code", req.CardCode, maxCardInput)
		if req.Password != "" || req.Code != "" {
			fc = append(fc, httpx.FieldError{Field: "card_code", Reason: "send either password (and code) or card_code"})
		}
		if err := fc.err(); err != nil {
			return err
		}
		if err := h.Cards.DeleteOwnAccount(r.Context(), p, req.CardCode); err != nil {
			return err
		}
		return noContent(w)
	}
	fc.required("password", req.Password, maxPasswordBytes)
	fc.optional("code", req.Code, maxCodeLength)
	if err := fc.err(); err != nil {
		return err
	}
	if err := h.Auth.DeleteOwnAccount(r.Context(), p, req.Password, req.Code); err != nil {
		return err
	}
	return noContent(w)
}

func (h *handlers) listSessions(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	list, err := h.Auth.ListOwnSessions(r.Context(), p)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newSessionViews(list, p.SessionID))
}

func (h *handlers) revokeSession(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "sessionID", "session ID")
	if err != nil {
		return err
	}
	if err := h.Auth.RevokeOwnSession(r.Context(), p, id); err != nil {
		return err
	}
	return noContent(w)
}

func (h *handlers) mfaStatus(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	st, err := h.Auth.GetMFAStatus(r.Context(), p)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, mfaStatusView{Enabled: st.Enabled, Pending: st.Pending, RecoveryCodesRemaining: st.RecoveryCodesRemaining})
}

func (h *handlers) mfaSetup(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	s, err := h.Auth.SetupMFA(r.Context(), p)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, mfaSetupView{Secret: s.Secret, OTPAuthURI: s.URI})
}

type codeRequest struct {
	Code string `json:"code"`
}

func (c codeRequest) validate() error {
	var fc fieldCheck
	fc.required("code", c.Code, maxCodeLength)
	return fc.err()
}

func (h *handlers) mfaEnable(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	fc.required("password", req.Password, maxPasswordBytes)
	fc.required("code", req.Code, maxCodeLength)
	if err := fc.err(); err != nil {
		return err
	}
	codes, err := h.Auth.EnableMFA(r.Context(), p, req.Password, req.Code)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, recoveryCodesView{RecoveryCodes: codes})
}

func (h *handlers) mfaDisable(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	fc.required("password", req.Password, maxPasswordBytes)
	fc.required("code", req.Code, maxCodeLength)
	if err := fc.err(); err != nil {
		return err
	}
	if err := h.Auth.DisableMFA(r.Context(), p, req.Password, req.Code); err != nil {
		return err
	}
	return noContent(w)
}

func (h *handlers) mfaRegenerate(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req codeRequest
	if err := decode(r, &req); err != nil {
		return err
	}
	if err := req.validate(); err != nil {
		return err
	}
	codes, err := h.Auth.RegenerateRecoveryCodes(r.Context(), p, req.Code)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, recoveryCodesView{RecoveryCodes: codes})
}
