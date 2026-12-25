// Package v1 implements the /api/v1 REST endpoints of the identity modules
// (auth, profile, admin). It translates HTTP to service calls and domain
// errors to the public error catalogue; business rules live in the modules.
package v1

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/appinfo"
	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/backups"
	"github.com/rtlbd/routevpn-core/internal/billing"
	"github.com/rtlbd/routevpn-core/internal/cards"
	"github.com/rtlbd/routevpn-core/internal/devices"
	"github.com/rtlbd/routevpn-core/internal/engines"
	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/notifications"
	"github.com/rtlbd/routevpn-core/internal/payments"
	"github.com/rtlbd/routevpn-core/internal/plans"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/httpx"
	"github.com/rtlbd/routevpn-core/internal/platform/money"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/reseller"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
	"github.com/rtlbd/routevpn-core/internal/sysinfo"
	"github.com/rtlbd/routevpn-core/internal/usage"
	"github.com/rtlbd/routevpn-core/internal/users"
	"github.com/rtlbd/routevpn-core/internal/vpn"
	"github.com/rtlbd/routevpn-core/internal/wallet"
)

func errInvalidCredentials() *httpx.Error {
	return httpx.NewError(http.StatusUnauthorized, httpx.CodeInvalidLogin, "invalid e-mail address or password")
}

func errUnauthenticated() *httpx.Error {
	return httpx.NewError(http.StatusUnauthorized, httpx.CodeUnauthenticated, "missing, invalid or expired access token")
}

func conflict(msg string) *httpx.Error {
	return httpx.NewError(http.StatusConflict, httpx.CodeConflict, msg)
}

func forbidden(msg string) *httpx.Error {
	return httpx.NewError(http.StatusForbidden, httpx.CodeForbidden, msg)
}

func validation(field, reason string) *httpx.Error {
	return httpx.ErrValidation(httpx.FieldError{Field: field, Reason: reason})
}

// apiError maps a domain error to the public error catalogue
// (docs/api/error-codes.md). Unknown errors stay as they are and are
// rendered as internal_error by httpx.WriteError, which logs them.
func apiError(err error) error {
	var (
		he *httpx.Error
		ve *users.ValidationError
		rl *auth.RateLimitError
	)
	switch {
	case errors.As(err, &he):
		return he
	case errors.As(err, &ve):
		details := make([]httpx.FieldError, len(ve.Fields))
		for i, f := range ve.Fields {
			details[i] = httpx.FieldError{Field: f.Field, Reason: f.Reason}
		}
		return httpx.ErrValidation(details...)
	case errors.As(err, &rl):
		e := httpx.NewError(http.StatusTooManyRequests, httpx.CodeRateLimited, "too many requests; retry later")
		e.RetryAfter = strconv.Itoa(int(math.Max(1, math.Ceil(rl.RetryAfter.Seconds()))))
		return e
	// The database cannot be reached (for example during a failover, until
	// the standby is promoted): no statement ran, so retrying is safe.
	case errors.Is(err, auth.ErrUnavailable), errors.Is(err, ratelimit.ErrUnavailable), database.IsUnavailable(err):
		e := httpx.NewError(http.StatusServiceUnavailable, httpx.CodeServiceUnavailable, "temporarily unavailable; retry later").WithCause(err)
		e.RetryAfter = "5"
		return e

	case errors.Is(err, auth.ErrInvalidCardCode):
		return httpx.NewError(http.StatusUnauthorized, httpx.CodeInvalidLogin, "this is not the number of a card of this account")
	case errors.Is(err, auth.ErrInvalidCredentials):
		return errInvalidCredentials()
	case errors.Is(err, auth.ErrPasskeySignIn):
		return httpx.NewError(http.StatusUnauthorized, httpx.CodeInvalidLogin, "the passkey could not be verified; try again or sign in another way")
	case errors.Is(err, auth.ErrInvalidCeremony):
		return httpx.NewError(http.StatusBadRequest, httpx.CodeInvalidToken, "the passkey request is invalid or expired; start again")
	case errors.Is(err, auth.ErrInvalidPasskey):
		return validation("credential", "the authenticator's response could not be verified, or the passkey is not kept on the authenticator")
	case errors.Is(err, auth.ErrPasskeyNotFound):
		return httpx.ErrNotFound()
	case errors.Is(err, auth.ErrPasskeyExists):
		return conflict("this passkey is already registered")
	case errors.Is(err, auth.ErrPasskeyLimit):
		return conflict(fmt.Sprintf("an account can have at most %d passkeys; remove one first", auth.MaxPasskeys))
	case errors.Is(err, auth.ErrPasswordNotSet):
		return conflict("set a password first")
	case errors.Is(err, auth.ErrPasskeyEmailNotVerified):
		return conflict("verify your e-mail address first")
	case errors.Is(err, auth.ErrInvalidAccessToken):
		return errUnauthenticated()
	case errors.Is(err, auth.ErrAccountSuspended):
		return httpx.NewError(http.StatusForbidden, httpx.CodeAccountSuspended, "this account is suspended")
	case errors.Is(err, auth.ErrInvalidToken):
		return httpx.NewError(http.StatusBadRequest, httpx.CodeInvalidToken, "the link is invalid, expired or already used")
	case errors.Is(err, auth.ErrInvalidRefreshToken):
		return httpx.NewError(http.StatusBadRequest, httpx.CodeInvalidToken, "the refresh token is invalid, expired or revoked")
	case errors.Is(err, auth.ErrInvalidMFAToken):
		return httpx.NewError(http.StatusBadRequest, httpx.CodeInvalidToken, "the sign-in challenge is invalid or expired; sign in again")
	case errors.Is(err, auth.ErrInvalidMFACode):
		return httpx.NewError(http.StatusUnauthorized, httpx.CodeInvalidMFACode, "invalid authentication code")
	case errors.Is(err, auth.ErrInvalidLoginCode):
		return httpx.NewError(http.StatusUnauthorized, httpx.CodeInvalidLoginCode, "the sign-in code is invalid or expired; ask for a new one")
	case errors.Is(err, auth.ErrInvalidEmailCode):
		return httpx.NewError(http.StatusUnauthorized, httpx.CodeInvalidLoginCode, "the code is invalid or expired; ask for a new one")
	case errors.Is(err, auth.ErrMFAAlreadyEnabled):
		return conflict("two-factor authentication is already enabled")
	case errors.Is(err, auth.ErrMFANotEnabled):
		return conflict("two-factor authentication is not enabled")
	case errors.Is(err, auth.ErrMFANotPending):
		return conflict("start two-factor setup first")
	case errors.Is(err, auth.ErrEmailNotVerified):
		return conflict("verify your e-mail address before enabling two-factor authentication")
	case errors.Is(err, admin.ErrTargetMFARequired):
		return conflict("the user must enable two-factor authentication before receiving roles with permissions")
	case errors.Is(err, auth.ErrSamePassword):
		return validation("new_password", "must differ from the current password")
	case errors.Is(err, auth.ErrSessionNotFound):
		return httpx.ErrNotFound()

	case errors.Is(err, auth.ErrSelfAction), errors.Is(err, users.ErrSelfAction), errors.Is(err, admin.ErrSelfAction):
		return forbidden("administrative actions on your own account are not allowed")
	case errors.Is(err, admin.ErrEscalation):
		return forbidden("you cannot grant or manage permissions you do not hold")
	case errors.Is(err, auth.ErrForbidden), errors.Is(err, users.ErrForbidden), errors.Is(err, admin.ErrForbidden):
		return httpx.ErrForbidden()

	case errors.Is(err, users.ErrNotFound), errors.Is(err, admin.ErrRoleNotFound):
		return httpx.ErrNotFound()
	case errors.Is(err, users.ErrEmailTaken):
		return conflict("an account with this e-mail address already exists")
	case errors.Is(err, users.ErrInvalidState):
		return conflict("the operation is not allowed in the account's current state")
	case errors.Is(err, users.ErrInvalidEmail):
		return validation("email", "must be a valid e-mail address")
	case errors.Is(err, admin.ErrRoleExists):
		return conflict("a role with this name already exists")
	case errors.Is(err, admin.ErrSystemRole):
		return conflict("system roles cannot be modified or deleted")
	case errors.Is(err, admin.ErrRoleInUse):
		return conflict("the role is still assigned to users")
	case errors.Is(err, admin.ErrUnknownPermission):
		return validation("permissions", "contains an unknown permission")
	case errors.Is(err, admin.ErrUnknownRole):
		return validation("roles", "contains an unknown role")
	case errors.Is(err, plans.ErrNotFound), errors.Is(err, subscriptions.ErrNotFound), errors.Is(err, devices.ErrNotFound):
		return httpx.ErrNotFound()
	case errors.Is(err, plans.ErrForbidden), errors.Is(err, subscriptions.ErrForbidden), errors.Is(err, devices.ErrForbidden):
		return httpx.ErrForbidden()
	case errors.Is(err, plans.ErrCodeTaken):
		return conflict("a plan with this code already exists")
	case errors.Is(err, subscriptions.ErrHasCurrent):
		return conflict("the user already has a current subscription; extend it instead")
	case errors.Is(err, subscriptions.ErrInvalidState):
		return conflict("the operation is not allowed in the subscription's current state")
	case errors.Is(err, subscriptions.ErrPlanArchived):
		return conflict("the plan is archived")
	case errors.Is(err, subscriptions.ErrAccountNotEligible):
		return conflict("the account must be active (e-mail verified, not suspended)")
	case errors.Is(err, devices.ErrSubscriptionRequired):
		return httpx.NewError(http.StatusForbidden, httpx.CodeSubscriptionRequired, "an active subscription is required")
	case errors.Is(err, devices.ErrLimitReached):
		msg := "the subscription's device limit is reached; revoke a device first"
		var le *devices.LimitError
		if errors.As(err, &le) {
			msg = "the subscription's device limit (" + strconv.Itoa(le.Limit) + ") is reached; revoke a device first"
		}
		return httpx.NewError(http.StatusConflict, httpx.CodeDeviceLimitReached, msg)
	case errors.Is(err, devices.ErrKeyInUse):
		return conflict("this public key is already registered; generate a new key pair")
	case errors.Is(err, devices.ErrRevoked):
		return conflict("the device is revoked")
	case errors.Is(err, engines.ErrForbidden):
		return httpx.ErrForbidden()
	case errors.Is(err, engines.ErrStaleSettings):
		return conflict("the VPN settings were changed meanwhile; reload them and try again")
	case errors.Is(err, engines.ErrStaleImpact):
		return conflict("the number of affected connections changed; preview the settings again and confirm the new number")
	case errors.Is(err, backups.ErrForbidden):
		return httpx.ErrForbidden()
	case errors.Is(err, backups.ErrNotFound):
		return httpx.ErrNotFound()
	case errors.Is(err, backups.ErrRunnerOffline):
		return conflict("the backup runner on the database host is not running; start routevpn-backup-runner.service")
	case errors.Is(err, backups.ErrStale):
		return conflict("changed meanwhile; reload and try again")
	case errors.Is(err, backups.ErrNameTaken):
		return conflict("a destination with this name already exists")
	case errors.Is(err, backups.ErrTooManyDestinations):
		return conflict("at most 8 destinations can be configured")
	case errors.Is(err, backups.ErrRestorePending):
		return conflict("a restore is already waiting or running")
	case errors.Is(err, backups.ErrVerifyPending):
		return conflict("a test restore is already waiting or running")
	case errors.Is(err, backups.ErrNotCancellable):
		return conflict("only a queued operation can be cancelled")
	case errors.Is(err, backups.ErrDatabaseMismatch):
		return httpx.ErrValidation(httpx.FieldError{Field: "confirm_database", Reason: "must be the name of the database"})
	case errors.Is(err, appinfo.ErrForbidden):
		return httpx.ErrForbidden()
	case errors.Is(err, sysinfo.ErrForbidden):
		return httpx.ErrForbidden()
	case errors.Is(err, sysinfo.ErrInvalidRange):
		return validation("range", "must be 1h, 24h, 7d or 30d")
	case errors.Is(err, appinfo.ErrStale):
		return conflict("the app links and texts were changed meanwhile; reload them and try again")
	case errors.Is(err, appinfo.ErrPageNotFound):
		return httpx.ErrNotFound()
	case errors.Is(err, nodes.ErrNotFound), errors.Is(err, nodes.ErrCertificateNotFound):
		return httpx.ErrNotFound()
	case errors.Is(err, nodes.ErrForbidden):
		return httpx.ErrForbidden()
	case errors.Is(err, nodes.ErrNameTaken):
		return conflict("a node with this name already exists (names of decommissioned nodes may be reused)")
	case errors.Is(err, nodes.ErrNotEnrolled):
		return conflict("the node must complete enrolment before it can be enabled")
	case errors.Is(err, nodes.ErrDecommissioned):
		return conflict("the node is decommissioned and can no longer be changed")
	case errors.Is(err, nodes.ErrStillEnabled):
		return conflict("disable the node, or put it into maintenance or draining, before decommissioning it")
	case errors.Is(err, nodes.ErrNotRetired):
		return conflict("an enrolled node must be decommissioned before it can be deleted")
	case errors.Is(err, nodes.ErrHasHistory):
		return conflict("the node has had peers, sessions or usage; it can be decommissioned but not deleted")
	case errors.Is(err, vpn.ErrSubscriptionRequired):
		return httpx.NewError(http.StatusForbidden, httpx.CodeSubscriptionRequired, "an active subscription is required")
	case errors.Is(err, vpn.ErrNotConnected):
		return httpx.NewError(http.StatusConflict, httpx.CodeConfigUnavailable,
			"the device has no active connection yet; connect it, then retry once the connection is active")
	case errors.Is(err, vpn.ErrKeyNotStored):
		return httpx.NewError(http.StatusConflict, httpx.CodeConfigUnavailable,
			"the device holds its own private key; create a new configuration for it")
	// A device without a fleet profile now, also because it holds no fleet
	// address yet, answers like another account's device: the answer never
	// tells why, nor anything about the pool (ADR-0048).
	case errors.Is(err, vpn.ErrDeviceNotFound), errors.Is(err, vpn.ErrPeerNotFound), errors.Is(err, vpn.ErrNodeNotFound),
		errors.Is(err, ipam.ErrNoPool), errors.Is(err, vpn.ErrProfileUnavailable):
		return httpx.ErrNotFound()
	case errors.Is(err, vpn.ErrInvalidScope):
		return validation("scope", "must be session or fleet")
	case errors.Is(err, vpn.ErrForbidden):
		return httpx.ErrForbidden()
	case errors.Is(err, vpn.ErrAccountInactive):
		return httpx.NewError(http.StatusForbidden, httpx.CodeAccountSuspended, "the account must be active to connect")
	case errors.Is(err, vpn.ErrDeviceRevoked):
		return conflict("the device is revoked or has no active key")
	case errors.Is(err, vpn.ErrRegionNotAllowed):
		return forbidden("the region is not included in your plan")
	case errors.Is(err, vpn.ErrInvalidRegion):
		return validation("region_code", "must look like 'sg' or 'us-east'")
	case errors.Is(err, vpn.ErrInvalidCountry):
		return validation("country_code", "must be a two-letter country code such as 'BD'")
	case errors.Is(err, vpn.ErrRegionAndCountry):
		return validation("country_code", "cannot be combined with region_code")
	case errors.Is(err, vpn.ErrNoServer):
		e := httpx.NewError(http.StatusServiceUnavailable, httpx.CodeNoServerAvailable, "no VPN server is available right now; retry later")
		e.RetryAfter = "30"
		return e
	case errors.Is(err, vpn.ErrEngineUnknown):
		// Only reachable if a node lost its engine report after a peer was
		// placed on it; the client retries like any unavailable server.
		e := httpx.NewError(http.StatusServiceUnavailable, httpx.CodeNoServerAvailable, "the VPN server is not ready; retry later")
		e.RetryAfter = "30"
		return e
	case errors.Is(err, ipam.ErrInvalidPrefix):
		return validation("cidr", strings.TrimPrefix(err.Error(), "ipam: invalid pool prefix: "))
	case errors.Is(err, ipam.ErrPoolInUse):
		return conflict("the pool has live connections; it cannot be changed")
	case errors.Is(err, ipam.ErrPoolOverlap):
		return conflict("the prefix overlaps another pool of the node")
	case errors.Is(err, ipam.ErrPoolHistory):
		return conflict("earlier connections used the pool; change its prefix instead of removing it")
	case errors.Is(err, vpn.ErrBandwidthExceeded):
		return httpx.NewError(http.StatusForbidden, httpx.CodeBandwidthLimitReached,
			"the data included in your plan for the current period is used up; it renews when the next period starts")

	case errors.Is(err, payments.ErrProviderUnavailable):
		e := httpx.NewError(http.StatusServiceUnavailable, httpx.CodePaymentProviderUnavailable, "online payment is not available")
		e.RetryAfter = "3600"
		return e
	case errors.Is(err, payments.ErrProviderFailed):
		e := httpx.NewError(http.StatusServiceUnavailable, httpx.CodePaymentProviderUnavailable, "the payment provider failed; retry later")
		e.RetryAfter = "30"
		return e
	case errors.Is(err, payments.ErrUnknownProvider):
		return httpx.ErrNotFound()
	case errors.Is(err, payments.ErrInvalidSignature), errors.Is(err, payments.ErrInvalidEvent):
		return httpx.ErrInvalidRequest("the webhook could not be verified")
	case errors.Is(err, payments.ErrPlanUnavailable):
		return validation("plan_id", "cannot be bought")
	case errors.Is(err, billing.ErrNoPrice):
		return validation("currency", "the plan has no price in this currency")
	case errors.Is(err, billing.ErrInvalidCurrency):
		return validation("currency", "must be an ISO 4217 code such as BDT")
	case errors.Is(err, billing.ErrInvalidAmount):
		return validation("amount_minor", "must be 0 to 1000000000000 (minor units)")
	case errors.Is(err, billing.ErrUserNotFound), errors.Is(err, billing.ErrPlanNotFound), errors.Is(err, billing.ErrPriceNotFound):
		return httpx.ErrNotFound()
	case errors.Is(err, subscriptions.ErrPlanChange):
		return conflict("the current subscription is for another plan; customers change it with POST /wallet/plan-changes")
	case errors.Is(err, payments.ErrAccountInactive), errors.Is(err, reseller.ErrAccountInactive):
		return conflict("the account must be active (e-mail verified, not suspended)")
	case errors.Is(err, payments.ErrInvalidState):
		return conflict("the operation is not allowed in the payment's current state")
	case errors.Is(err, payments.ErrInvalidAmount):
		return validation("amount_minor", "must be at least 1 and at most the amount not yet refunded; a payment held for review is returned in full")
	case errors.Is(err, payments.ErrDuplicateReference):
		return conflict("a payment with this reference was already recorded")
	case errors.Is(err, payments.ErrReferenceCredited):
		return httpx.NewError(http.StatusConflict, httpx.CodeReferenceAlreadyUsed, "the money with this reference was already added to a customer's wallet")
	case errors.Is(err, payments.ErrInsufficientBalance), errors.Is(err, wallet.ErrInsufficientBalance):
		return httpx.NewError(http.StatusConflict, httpx.CodeInsufficientBalance, "the wallet balance is too low")
	case errors.Is(err, payments.ErrPriceChanged):
		return httpx.NewError(http.StatusConflict, httpx.CodePriceChanged, "the price of the plan has changed; read the catalogue again")
	case errors.Is(err, payments.ErrSubscriptionSuspended):
		return conflict("the current subscription is suspended")
	case errors.Is(err, payments.ErrSubscriptionChanged):
		return conflict("the subscription was renewed or changed meanwhile; read it again")
	case errors.Is(err, payments.ErrChangeUnavailable):
		return conflict("the subscription cannot change to this plan")
	case errors.Is(err, payments.ErrTooManyDevices):
		return httpx.NewError(http.StatusConflict, httpx.CodeDeviceLimitReached, "more devices are active than the plan allows; remove some first")
	case errors.Is(err, payments.ErrNotRenewable):
		return conflict("there is no active subscription to this plan, it ends with its period, or the plan is not on sale")
	case errors.Is(err, payments.ErrAccountDeleted), errors.Is(err, wallet.ErrAccountDeleted):
		return conflict("the account is deleted")
	case errors.Is(err, wallet.ErrLimitReached):
		return httpx.NewError(http.StatusConflict, httpx.CodeWalletLimitReached,
			"the wallet can hold at most "+money.Format(wallet.MaxBalance, wallet.Currency))
	case errors.Is(err, wallet.ErrAccountInactive):
		return conflict("the account must be active (e-mail verified, not suspended)")
	case errors.Is(err, wallet.ErrSettingsChanged):
		return conflict("the settings were changed meanwhile; read them again")
	case errors.Is(err, wallet.ErrMethodUnavailable):
		return conflict("this payment method is not on offer now")
	case errors.Is(err, wallet.ErrTooManyPending):
		return conflict(fmt.Sprintf("%d top-ups are waiting for approval already", wallet.MaxPending))
	case errors.Is(err, wallet.ErrAlreadySubmitted):
		return httpx.NewError(http.StatusConflict, httpx.CodeReferenceAlreadyUsed, "this transaction ID or reference was already submitted")
	case errors.Is(err, wallet.ErrReferenceUsed):
		return httpx.NewError(http.StatusConflict, httpx.CodeReferenceAlreadyUsed, "this transaction ID or reference was already used for a payment")
	case errors.Is(err, wallet.ErrInvalidState):
		return conflict("the top-up is no longer pending")
	case errors.Is(err, wallet.ErrNotFound):
		return httpx.ErrNotFound()
	case errors.Is(err, wallet.ErrForbidden):
		return httpx.ErrForbidden()
	case errors.Is(err, payments.ErrInvalidReference):
		return validation("reference", "is required: at most 200 characters without control characters")
	case errors.Is(err, payments.ErrNotFound), errors.Is(err, billing.ErrNotFound), errors.Is(err, cards.ErrNotFound),
		errors.Is(err, reseller.ErrNotFound), errors.Is(err, reseller.ErrCustomerNotFound), errors.Is(err, notifications.ErrNotFound):
		return httpx.ErrNotFound()
	case errors.Is(err, payments.ErrForbidden), errors.Is(err, cards.ErrForbidden), errors.Is(err, reseller.ErrForbidden),
		errors.Is(err, usage.ErrForbidden):
		return httpx.ErrForbidden()

	case errors.Is(err, cards.ErrInvalidCard):
		return httpx.NewError(http.StatusUnprocessableEntity, httpx.CodeInvalidCard, "the card number is not valid")
	case errors.Is(err, cards.ErrSelfApproval):
		return httpx.NewError(http.StatusForbidden, httpx.CodeForbidden, "a card batch must be approved by another administrator")
	case errors.Is(err, cards.ErrBatchRemoved):
		return conflict("the card batch was removed")
	case errors.Is(err, cards.ErrBatchState):
		return conflict("not allowed in the card batch's current state")
	case errors.Is(err, cards.ErrCardState):
		return conflict("not allowed in the card's current state")
	case errors.Is(err, cards.ErrNumberUnavailable):
		return conflict("the card was made before card numbers were kept, so its number cannot be shown")
	case errors.Is(err, cards.ErrPlanArchived):
		return conflict("the plan is archived")
	case errors.Is(err, cards.ErrCardInUse):
		return httpx.NewError(http.StatusConflict, httpx.CodeCardInUse,
			"this card was added to an e-mail account; sign in to that account instead")
	case errors.Is(err, cards.ErrNotCardAccount):
		return validation("card_code", "only a card account confirms with a card number; send the password")
	case errors.Is(err, cards.ErrCardNotFound):
		return httpx.ErrNotFound()
	case errors.Is(err, cards.ErrCardNotBound):
		return conflict("the card was redeemed by an e-mail account as a renewal; no device is bound to it")
	case errors.Is(err, cards.ErrCardLapsed):
		return conflict("the card's subscription has ended or is suspended, so it cannot be moved to a new device")

	case errors.Is(err, reseller.ErrNotReseller):
		return forbidden("this account is not a reseller")
	case errors.Is(err, reseller.ErrSuspended):
		return forbidden("the reseller account is suspended")
	case errors.Is(err, reseller.ErrExists):
		return conflict("the account is already a reseller")
	case errors.Is(err, reseller.ErrInsufficientBalance):
		return httpx.NewError(http.StatusConflict, httpx.CodeInsufficientBalance, "the wallet balance is too low")
	case errors.Is(err, reseller.ErrInvalidAPIKey):
		return httpx.NewError(http.StatusUnauthorized, httpx.CodeUnauthenticated, "the API key is wrong or turned off, or may not be used from this address")
	case errors.Is(err, reseller.ErrAPIDisabled):
		return forbidden("the API is not turned on for this reseller; ask an administrator")
	case errors.Is(err, reseller.ErrTooManyKeys):
		return conflict("the reseller has the most API keys allowed; turn one off first")
	case errors.Is(err, reseller.ErrSpendLimit):
		return httpx.NewError(http.StatusConflict, httpx.CodeSpendLimitReached, "the 24-hour spending limit of the API key or of the reseller is reached")
	case errors.Is(err, reseller.ErrReferenceUsed):
		return conflict("the reference was already used for a different order, or by another API key or the dashboard")
	case errors.Is(err, reseller.ErrPlanNotOffered):
		return validation("plan_id", "is not offered to this reseller")
	case errors.Is(err, reseller.ErrInvalidAmount):
		return validation("amount_minor", "is out of range")
	case errors.Is(err, reseller.ErrInvalidState):
		return conflict("the operation is not allowed in the reseller's current state")

	case errors.Is(err, admin.ErrInvalidRole):
		// Field-level role errors are *users.ValidationError and are mapped
		// above; this is only the bare "missing name" case.
		return validation("name", "is required")
	}
	return err
}
