package v1

import (
	"bytes"
	"encoding/json"
	"net/http"

	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/platform/httpx"
)

// Passkeys (ADR-0043). The outer request objects are strict like every
// other body; the authenticator's `credential` is kept raw and handed to the
// WebAuthn parser, because browsers add fields to it (transports,
// clientExtensionResults, authenticatorAttachment, ...) that differ by
// browser and version.

// passkeyCredential checks the raw `credential` of a passkey request: a
// JSON object of at most auth.MaxCredentialBytes.
func passkeyCredential(fc *fieldCheck, raw json.RawMessage) {
	switch t := bytes.TrimSpace(raw); {
	case len(t) == 0 || bytes.Equal(t, []byte("null")):
		*fc = append(*fc, httpx.FieldError{Field: "credential", Reason: "is required"})
	case t[0] != '{':
		*fc = append(*fc, httpx.FieldError{Field: "credential", Reason: "must be an object"})
	case len(t) > auth.MaxCredentialBytes:
		*fc = append(*fc, httpx.FieldError{Field: "credential", Reason: "is too large"})
	}
}

// passkeyReauthRequest is PasskeyReauth.
type passkeyReauthRequest struct {
	Password string `json:"password"`
	Code     string `json:"code"`
	CardCode string `json:"card_code"`
}

// validate bounds the fields. Which one is required depends on the account
// (auth.Passkeys checks it): an e-mail account without a password sends
// none and is told to set one (409).
func (q passkeyReauthRequest) validate() (auth.Reauth, error) {
	var fc fieldCheck
	fc.optional("password", q.Password, maxPasswordBytes)
	fc.optional("code", q.Code, maxCodeLength)
	fc.optional("card_code", q.CardCode, maxCardInput)
	if q.CardCode != "" && (q.Password != "" || q.Code != "") {
		fc = append(fc, httpx.FieldError{Field: "card_code", Reason: "send either password (and code) or card_code"})
	}
	if err := fc.err(); err != nil {
		return auth.Reauth{}, err
	}
	return auth.Reauth{Password: q.Password, Code: q.Code, CardCode: q.CardCode}, nil
}

// passkeyLoginOptions: POST /api/v1/auth/passkey/options. The body is
// optional ({} or none).
func (h *handlers) passkeyLoginOptions(w http.ResponseWriter, r *http.Request) error {
	var req struct{}
	if err := decodeOptional(r, &req); err != nil {
		return err
	}
	c, err := h.Passkeys.LoginOptions(r.Context())
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newCeremonyView(c))
}

// passkeyLoginVerify: POST /api/v1/auth/passkey/verify.
func (h *handlers) passkeyLoginVerify(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		CeremonyID string          `json:"ceremony_id"`
		Credential json.RawMessage `json:"credential"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	fc.required("ceremony_id", req.CeremonyID, maxTokenLength)
	passkeyCredential(&fc, req.Credential)
	if err := fc.err(); err != nil {
		return err
	}
	pair, err := h.Passkeys.Login(r.Context(), req.CeremonyID, req.Credential)
	if err != nil {
		return err
	}
	return h.writeTokens(w, r, newTokenView(pair, h.Now()))
}

// listPasskeys: GET /api/v1/profile/passkeys.
func (h *handlers) listPasskeys(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	list, err := h.Passkeys.ListPasskeys(r.Context(), p)
	if err != nil {
		return err
	}
	out := make([]passkeyView, len(list))
	for i := range list {
		out[i] = newPasskeyView(&list[i])
	}
	return writeData(w, r, http.StatusOK, out)
}

// passkeyRegistrationOptions: POST /api/v1/profile/passkeys/options.
func (h *handlers) passkeyRegistrationOptions(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req passkeyReauthRequest
	if err := decode(r, &req); err != nil {
		return err
	}
	re, err := req.validate()
	if err != nil {
		return err
	}
	c, err := h.Passkeys.RegistrationOptions(r.Context(), p, re)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newCeremonyView(c))
}

// addPasskey: POST /api/v1/profile/passkeys (Idempotency-Key).
func (h *handlers) addPasskey(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req struct {
		CeremonyID string          `json:"ceremony_id"`
		Name       string          `json:"name"`
		Credential json.RawMessage `json:"credential"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	fc.required("ceremony_id", req.CeremonyID, maxTokenLength)
	fc.required("name", req.Name, 4*auth.MaxPasskeyName)
	passkeyCredential(&fc, req.Credential)
	if err := fc.err(); err != nil {
		return err
	}
	pk, err := h.Passkeys.Register(r.Context(), p, req.CeremonyID, req.Name, req.Credential)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusCreated, newPasskeyView(pk))
}

// renamePasskey: PATCH /api/v1/profile/passkeys/{passkeyID}.
func (h *handlers) renamePasskey(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "passkeyID", "passkey ID")
	if err != nil {
		return err
	}
	var req struct {
		Name string `json:"name"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	fc.required("name", req.Name, 4*auth.MaxPasskeyName)
	if err := fc.err(); err != nil {
		return err
	}
	pk, err := h.Passkeys.RenamePasskey(r.Context(), p, id, req.Name)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newPasskeyView(pk))
}

// removePasskey: POST /api/v1/profile/passkeys/{passkeyID}/remove.
func (h *handlers) removePasskey(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "passkeyID", "passkey ID")
	if err != nil {
		return err
	}
	var req passkeyReauthRequest
	if err := decode(r, &req); err != nil {
		return err
	}
	re, err := req.validate()
	if err != nil {
		return err
	}
	if err := h.Passkeys.RemovePasskey(r.Context(), p, id, re); err != nil {
		return err
	}
	return noContent(w)
}
