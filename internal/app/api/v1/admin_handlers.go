package v1

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/cards"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/httpx"
	"github.com/rtlbd/routevpn-core/internal/platform/money"
	"github.com/rtlbd/routevpn-core/internal/users"
)

func httpxField(field, reason string) httpx.FieldError {
	return httpx.FieldError{Field: field, Reason: reason}
}

// queryTime parses an optional RFC 3339 query parameter.
func queryTime(q url.Values, name string, fc *fieldCheck) *time.Time {
	v := q.Get(name)
	if v == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		*fc = append(*fc, httpxField(name, "must be an RFC 3339 timestamp"))
		return nil
	}
	return &t
}

func (h *handlers) adminSearchUsers(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	limit, herr := httpx.ParseLimit(r, 20, 100)
	if herr != nil {
		return herr
	}
	f := users.SearchFilter{EmailPrefix: q.Get("email_prefix"), Status: users.Status(q.Get("status")), Limit: limit}
	var fc fieldCheck
	fc.optional("email_prefix", f.EmailPrefix, maxEmailLength)
	if f.Status != "" && !users.ValidStatus(f.Status) {
		fc = append(fc, httpxField("status", "must be one of pending_verification, active, suspended, deleted"))
	}
	f.CreatedAfter = queryTime(q, "created_after", &fc)
	f.CreatedBefore = queryTime(q, "created_before", &fc)
	if err := fc.err(); err != nil {
		return err
	}
	if c := q.Get("cursor"); c != "" {
		var cur users.Cursor
		if herr := httpx.DecodeCursor(c, &cur); herr != nil {
			return herr
		}
		f.After = &cur
	}
	list, next, err := h.Users.Search(r.Context(), p, f)
	if err != nil {
		return err
	}
	out, err := h.adminUserViews(r, p, list...)
	if err != nil {
		return err
	}
	meta := &httpx.Meta{Pagination: &httpx.Pagination{Limit: limit}}
	if next != nil {
		if meta.Pagination.NextCursor, err = httpx.EncodeCursor(next); err != nil {
			return err
		}
	}
	return httpx.WriteData(w, r, http.StatusOK, out, meta)
}

// adminCreateUserRequest is the body of POST /admin/users (ADR-0045). The
// password is only passed to the service; it is never logged or returned.
type adminCreateUserRequest struct {
	Email    string  `json:"email"`
	Name     *string `json:"name"`
	Password *string `json:"password"`
	Plan     *struct {
		PlanID    string  `json:"plan_id"`
		Sale      string  `json:"sale"`
		Currency  *string `json:"currency"`
		Reference *string `json:"reference"`
		Note      *string `json:"note"`
		Reason    *string `json:"reason"`
	} `json:"plan"`
}

// planFields are the fields of the plan object whose errors the payment and
// subscription services report without the "plan." prefix.
var planFields = map[string]bool{"plan_id": true, "currency": true, "reference": true, "note": true, "reason": true}

func (h *handlers) adminInviteUser(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req adminCreateUserRequest
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	fc.required("email", req.Email, maxEmailLength)
	n := auth.NewUser{Email: req.Email}
	n.Name = checkNewName(&fc, req.Name)
	n.Password = checkNewPassword(&fc, req.Password)
	if pl := req.Plan; pl != nil {
		start := &auth.PlanStart{PlanID: parseUUIDField(&fc, "plan.plan_id", pl.PlanID), Sale: auth.PlanSale(pl.Sale)}
		stray := func(field string, v *string, sale string) {
			if v != nil {
				fc = append(fc, httpxField(field, "is only accepted with sale "+sale))
			}
		}
		switch start.Sale {
		case auth.SalePaid:
			if pl.Currency == nil || !money.ValidCurrency(*pl.Currency) {
				fc = append(fc, httpxField("plan.currency", "is required: an ISO 4217 code such as BDT"))
			} else {
				start.Currency = *pl.Currency
			}
			if pl.Reference == nil {
				fc = append(fc, httpxField("plan.reference", "is required"))
			} else {
				fc.required("plan.reference", *pl.Reference, 200)
				start.Reference = *pl.Reference
			}
			if pl.Note != nil {
				fc.optional("plan.note", *pl.Note, maxReasonLength*4)
				start.Note = *pl.Note
			}
			stray("plan.reason", pl.Reason, "free")
		case auth.SaleFree:
			if pl.Reason != nil {
				fc.optional("plan.reason", *pl.Reason, maxReasonLength*4)
				start.Reason = *pl.Reason
			}
			stray("plan.currency", pl.Currency, "paid")
			stray("plan.reference", pl.Reference, "paid")
			stray("plan.note", pl.Note, "paid")
		default:
			fc = append(fc, httpxField("plan.sale", "must be paid or free"))
		}
		if req.Password == nil {
			fc = append(fc, httpxField("plan", "needs a password: an invited account starts without a plan"))
		}
		n.Plan = start
	}
	if err := fc.err(); err != nil {
		return err
	}
	u, err := h.Auth.CreateUser(r.Context(), p, n)
	if err != nil {
		return prefixFields(apiError(err), "plan.", planFields)
	}
	w.Header().Set("Location", "/api/v1/admin/users/"+u.ID.String())
	return h.writeAdminUser(w, r, p, http.StatusCreated, u)
}

// checkNewName checks an optional display name's presence and size; the
// service applies the profile's rules. It returns "" when absent.
func checkNewName(fc *fieldCheck, name *string) string {
	if name == nil {
		return ""
	}
	if strings.TrimSpace(*name) == "" {
		*fc = append(*fc, httpxField("name", "must not be empty"))
		return ""
	}
	fc.optional("name", *name, 400)
	return *name
}

// checkNewPassword checks an optional password's presence and size; the
// service applies the password policy. A password that is present must
// not be empty (an empty one would silently turn into an invitation).
func checkNewPassword(fc *fieldCheck, pw *string) string {
	if pw == nil {
		return ""
	}
	if *pw == "" {
		*fc = append(*fc, httpxField("password", fmt.Sprintf("must be at least %d characters", auth.MinPasswordLength)))
		return ""
	}
	fc.optional("password", *pw, maxPasswordBytes)
	return *pw
}

// prefixFields renames the details of a validation error whose fields are
// in names to prefix+field (errors of a nested request object).
func prefixFields(err error, prefix string, names map[string]bool) error {
	var he *httpx.Error
	if !errors.As(err, &he) || len(he.Details) == 0 {
		return err
	}
	for i, d := range he.Details {
		if names[d.Field] {
			he.Details[i].Field = prefix + d.Field
		}
	}
	return he
}

func (h *handlers) adminGetUser(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "userID", "user ID")
	if err != nil {
		return err
	}
	u, err := h.Users.AdminGet(r.Context(), p, id)
	if err != nil {
		return err
	}
	return h.writeAdminUser(w, r, p, http.StatusOK, u)
}

func (h *handlers) adminUpdateUser(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "userID", "user ID")
	if err != nil {
		return err
	}
	var req struct {
		profilePatchRequest
		Metadata json.RawMessage `json:"metadata"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	patch, err := req.toPatch()
	if err != nil {
		return err
	}
	var metadata map[string]any
	if req.Metadata != nil {
		if bytes.Equal(bytes.TrimSpace(req.Metadata), []byte("null")) {
			return validation("metadata", "must be an object; send {} to clear it")
		}
		dec := json.NewDecoder(bytes.NewReader(req.Metadata))
		dec.UseNumber()
		if err := dec.Decode(&metadata); err != nil || metadata == nil {
			return validation("metadata", "must be an object")
		}
	}
	if patch.Empty() && metadata == nil {
		return httpx.ErrInvalidRequest("nothing to update")
	}
	u, err := h.Users.AdminUpdate(r.Context(), p, id, patch, metadata)
	if err != nil {
		return err
	}
	return h.writeAdminUser(w, r, p, http.StatusOK, u)
}

func (h *handlers) adminDeleteUser(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "userID", "user ID")
	if err != nil {
		return err
	}
	if err := h.Users.AdminDelete(r.Context(), p, id); err != nil {
		return err
	}
	return noContent(w)
}

func (h *handlers) adminSuspendUser(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "userID", "user ID")
	if err != nil {
		return err
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	fc.required("reason", req.Reason, maxReasonLength*4)
	if err := fc.err(); err != nil {
		return err
	}
	u, err := h.Users.Suspend(r.Context(), p, id, req.Reason)
	if err != nil {
		return err
	}
	return h.writeAdminUser(w, r, p, http.StatusOK, u)
}

func (h *handlers) adminReactivateUser(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "userID", "user ID")
	if err != nil {
		return err
	}
	u, err := h.Users.Reactivate(r.Context(), p, id)
	if err != nil {
		return err
	}
	return h.writeAdminUser(w, r, p, http.StatusOK, u)
}

func (h *handlers) adminGetUserRoles(w http.ResponseWriter, r *http.Request) error {
	id, err := uuidParam(r, "userID", "user ID")
	if err != nil {
		return err
	}
	// Loading the account first turns an unknown ID into 404. The route
	// requires roles:read only, so this lookup must not demand users:read.
	if _, err := h.Users.Get(r.Context(), id); err != nil {
		return err
	}
	roles, err := h.Admin.UserRoles(r.Context(), id)
	if err != nil {
		return err
	}
	if roles == nil {
		roles = []string{}
	}
	return writeData(w, r, http.StatusOK, userRolesView{Roles: roles})
}

func (h *handlers) adminSetUserRoles(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "userID", "user ID")
	if err != nil {
		return err
	}
	var req struct {
		Roles *[]string `json:"roles"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	if req.Roles == nil {
		return validation("roles", "is required (send [] to remove every role)")
	}
	if len(*req.Roles) > maxRoleListLength {
		return validation("roles", "has too many entries")
	}
	roles, err := h.Admin.AssignRoles(r.Context(), p, id, *req.Roles)
	if err != nil {
		return err
	}
	if roles == nil {
		roles = []string{}
	}
	return writeData(w, r, http.StatusOK, userRolesView{Roles: roles})
}

func (h *handlers) adminListSessions(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "userID", "user ID")
	if err != nil {
		return err
	}
	list, err := h.Auth.AdminListSessions(r.Context(), p, id)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newSessionViews(list, uuid.Nil))
}

func (h *handlers) adminRevokeSessions(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "userID", "user ID")
	if err != nil {
		return err
	}
	n, err := h.Auth.AdminRevokeSessions(r.Context(), p, id)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, revokedView{Revoked: n})
}

func (h *handlers) adminListRoles(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	list, err := h.Admin.ListRoles(r.Context(), p)
	if err != nil {
		return err
	}
	out := make([]roleView, len(list))
	for i, role := range list {
		out[i] = newRoleView(role)
	}
	return writeData(w, r, http.StatusOK, out)
}

func permissionList(raw []string) []authctx.Permission {
	out := make([]authctx.Permission, len(raw))
	for i, p := range raw {
		out[i] = authctx.Permission(p)
	}
	return out
}

func (h *handlers) adminCreateRole(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req struct {
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Permissions []string `json:"permissions"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	fc.required("name", req.Name, 50)
	fc.optional("description", req.Description, 1000)
	if len(req.Permissions) > len(admin.Catalogue()) {
		fc = append(fc, httpxField("permissions", "has too many entries"))
	}
	if err := fc.err(); err != nil {
		return err
	}
	role, err := h.Admin.CreateRole(r.Context(), p, req.Name, req.Description, permissionList(req.Permissions))
	if err != nil {
		return err
	}
	w.Header().Set("Location", "/api/v1/admin/roles/"+role.ID.String())
	return writeData(w, r, http.StatusCreated, newRoleView(role))
}

func (h *handlers) adminGetRole(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "roleID", "role ID")
	if err != nil {
		return err
	}
	role, err := h.Admin.GetRole(r.Context(), p, id)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newRoleView(role))
}

func (h *handlers) adminUpdateRole(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "roleID", "role ID")
	if err != nil {
		return err
	}
	var req struct {
		Description optString `json:"description"`
		Permissions *[]string `json:"permissions"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var desc *string
	if req.Description.Set {
		if req.Description.Null {
			return validation("description", "must not be null; send \"\" to clear it")
		}
		if len(req.Description.Value) > 1000 || !utf8.ValidString(req.Description.Value) {
			return validation("description", "is too long or not valid UTF-8")
		}
		desc = &req.Description.Value
	}
	var perms []authctx.Permission
	if req.Permissions != nil {
		if len(*req.Permissions) > len(admin.Catalogue()) {
			return validation("permissions", "has too many entries")
		}
		perms = permissionList(*req.Permissions)
	}
	if desc == nil && req.Permissions == nil {
		return httpx.ErrInvalidRequest("nothing to update")
	}
	role, err := h.Admin.UpdateRole(r.Context(), p, id, desc, perms, req.Permissions != nil)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newRoleView(role))
}

func (h *handlers) adminDeleteRole(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "roleID", "role ID")
	if err != nil {
		return err
	}
	if err := h.Admin.DeleteRole(r.Context(), p, id); err != nil {
		return err
	}
	return noContent(w)
}

func (h *handlers) adminListPermissions(w http.ResponseWriter, r *http.Request) error {
	cat := admin.Catalogue()
	out := make([]permissionView, len(cat))
	for i, d := range cat {
		out[i] = permissionView{Name: d.Name, Description: d.Description}
	}
	return writeData(w, r, http.StatusOK, out)
}

type auditCursor struct {
	BeforeID int64 `json:"b"`
}

func (h *handlers) adminListAudit(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	limit, herr := httpx.ParseLimit(r, 50, 100)
	if herr != nil {
		return herr
	}
	f := audit.Filter{Action: q.Get("action"), TargetType: q.Get("target_type"), TargetID: q.Get("target_id"), Limit: limit}
	var fc fieldCheck
	fc.optional("action", f.Action, 100)
	fc.optional("target_type", f.TargetType, 50)
	fc.optional("target_id", f.TargetID, 200)
	if v := q.Get("actor_id"); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			fc = append(fc, httpxField("actor_id", "must be a UUID"))
		} else {
			f.ActorID = &id
		}
	}
	f.From = queryTime(q, "from", &fc)
	f.To = queryTime(q, "to", &fc)
	if err := fc.err(); err != nil {
		return err
	}
	if c := q.Get("cursor"); c != "" {
		var cur auditCursor
		if herr := httpx.DecodeCursor(c, &cur); herr != nil {
			return herr
		}
		if cur.BeforeID <= 0 {
			return validation("cursor", "is not a valid cursor")
		}
		f.BeforeID = cur.BeforeID
	}
	entries, next, err := audit.List(r.Context(), h.Audit, f)
	if err != nil {
		return err
	}
	out := make([]auditEntryView, len(entries))
	for i, e := range entries {
		out[i] = newAuditEntryView(e)
	}
	meta := &httpx.Meta{Pagination: &httpx.Pagination{Limit: limit}}
	if next > 0 {
		if meta.Pagination.NextCursor, err = httpx.EncodeCursor(auditCursor{BeforeID: next}); err != nil {
			return err
		}
	}
	return httpx.WriteData(w, r, http.StatusOK, out, meta)
}

// adminUserViews answers accounts to an administrator: a card account
// names its first card (serial, last digits, batch; ADR-0041) for a caller
// with cards:read.
func (h *handlers) adminUserViews(r *http.Request, p *authctx.Principal, list ...*users.User) ([]adminUserView, error) {
	out := make([]adminUserView, len(list))
	var ids []uuid.UUID
	for i, u := range list {
		out[i] = newAdminUserView(u)
		if u.Kind == users.KindCard {
			ids = append(ids, u.ID)
		}
	}
	if len(ids) == 0 || h.Cards == nil || !p.Has(cards.PermRead) {
		return out, nil
	}
	found, err := h.Cards.AccountCards(r.Context(), p, ids)
	if err != nil {
		return nil, err
	}
	for i := range out {
		if c, ok := found[out[i].ID]; ok {
			out[i].Card = &accountCardView{ID: c.ID, Serial: c.Serial, Hint: c.Hint, BatchID: c.BatchID, BatchName: c.BatchName}
		}
	}
	return out, nil
}

func (h *handlers) writeAdminUser(w http.ResponseWriter, r *http.Request, p *authctx.Principal, status int, u *users.User) error {
	v, err := h.adminUserViews(r, p, u)
	if err != nil {
		return err
	}
	return writeData(w, r, status, v[0])
}
