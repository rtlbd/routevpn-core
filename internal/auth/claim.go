package auth

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/notifications"
	"github.com/rtlbd/routevpn-core/internal/platform/mail"
	"github.com/rtlbd/routevpn-core/internal/platform/queue"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Claiming an account (ADR-0031, amendment of 2026-12-13).
//
// A code that was e-mailed proves one thing: whoever enters it can read the
// mailbox. It proves nothing about who registered the account, chose its
// password or opened its sessions: anyone may register any address, and
// anyone may ask for a code to be sent to it. So whoever confirms an address
// with a code becomes the account's owner, and what was set up before stops
// working: the password becomes the one sent with the code, or none; every
// session ends; a second factor, its challenges, the passkeys and the
// verification link are removed.
//
// A confirmed account is never claimed: its owner is known. The link of the
// verification e-mail does not claim either (Service.VerifyEmail): it signs
// nobody in and changes no credential.
//
// # Lock order
//
// Every transaction of this package that writes an account's credentials
// takes the users row first (users.GetByIDForUpdate) and only then the rows
// that hang off it: user_totp, mfa_challenges, user_sessions and the
// single-use tokens and codes. Password sign-in does the same before it
// starts a session or a second-factor challenge, and compares the stored
// hash with the one it verified (Service.completeLogin). A sign-in and a
// credential change therefore cannot interleave: either the session exists
// before the change, which revokes it, or the sign-in sees the changed
// credential and is refused.
//
// Two transactions start elsewhere:
//
//   - VerifyLoginCode locks the address's row in email_login_codes first: a
//     sign-in code belongs to an address, which may have no account yet.
//     Nothing that holds a users row takes an email_login_codes row, and
//     claim must keep it that way.
//   - refresh locks a refresh token and its session, not the users row. Only
//     when it detects a reused token does it need the users row afterwards
//     (the notice it inserts refers to the user). If a transaction that
//     locks the users row and then revokes sessions runs at that very
//     moment, PostgreSQL ends one of the two (deadlock): a claim, a reset,
//     a password change, EnableMFA, DisableMFA (which takes the users row
//     first since the claim change), DeleteOwnAccount, and outside this
//     package a suspension or deletion by staff (internal/users) and a card
//     sign-in on a new device or a card reset (internal/cards). Except for
//     the claim and DisableMFA, each could meet a reused token that way
//     before accounts could be claimed.

// KindSendPasswordRemovedNotice is the job that tells the owner of an address
// that confirming it with a code removed the account's password. It is a
// kind of its own, with the payload of the other notices: a worker of an
// earlier release does not take jobs of a kind it does not know, so the
// notice waits for a new worker instead of failing in an old one.
const KindSendPasswordRemovedNotice = "auth.send_password_removed_notice" //nolint:gosec // a job kind, not a credential

// claimable reports whether a code may confirm the account's address: an
// e-mail account that nobody has confirmed yet (and that is not suspended
// or deleted).
func claimable(u *users.User) bool {
	return u.Kind == users.KindEmail && u.Status == users.StatusPendingVerification && !u.EmailVerified()
}

// newPassword is the password a claim gives an account.
type newPassword struct {
	// hash is what the claim stores: the hash of the password that came with
	// the code, or users.NoPassword when none came.
	hash string
	// sameAs is the hash the account had when the code was checked, if the
	// password that came with the code was verified against it and matched;
	// otherwise it is empty. The password counts as unchanged only while the
	// account still has that very hash (claim).
	sameAs string
}

// claim makes the caller, who has just proved control of the mailbox with a
// code, the owner of an account that nobody had confirmed, and confirms its
// address. locked is the account, locked by tx and claimable. next is the
// password the account gets: the one sent with the code, or none. method is
// the audited way the address was confirmed.
//
// The address is told when the claim takes a password away: with the notice
// of its own kind when the account is left without one, and with the notice
// of a password change when another password takes its place. Nothing is
// sent when the account had no password, or when the password that came
// with the code is the one the account has.
//
// The caller decides afterwards whether the code also signs in.
func (s *Service) claim(ctx context.Context, tx pgx.Tx, locked *users.User, next newPassword, method string) error {
	uid := locked.ID
	hadPassword := locked.PasswordHash != users.NoPassword
	passwordSet := next.hash != users.NoPassword
	// Replaced by a different one, as far as is known: the same password is
	// recognised only by the check against the hash the row still holds. A
	// hash that changed since that check (a password change, or the same
	// password hashed again by a sign-in) counts as a different password; a
	// notice too many is better than none.
	replaced := hadPassword && passwordSet && next.sameAs != locked.PasswordHash
	if err := users.SetPasswordHash(ctx, tx, uid, next.hash); err != nil {
		return err
	}
	// A second factor, also one whose setup was started and not finished,
	// and the challenges of sign-ins that passed the previous password.
	if err := s.repo.deleteTOTP(ctx, tx, uid); err != nil {
		return err
	}
	if err := s.repo.deleteChallenges(ctx, tx, uid); err != nil {
		return err
	}
	revoked, err := s.repo.RevokeAllSessions(ctx, tx, uid, ReasonPasswordReset)
	if err != nil {
		return err
	}
	// The link and the code of the verification e-mails have nothing left to
	// confirm.
	if err := s.repo.consumeVerificationTokens(ctx, tx, uid); err != nil {
		return err
	}
	if _, err := consumeAccountCodes(ctx, tx, uid, CodePurposeVerifyEmail); err != nil {
		return err
	}
	if err := users.MarkEmailVerified(ctx, tx, uid); err != nil {
		return err
	}
	switch {
	case hadPassword && !passwordSet:
		// The registrant and the owner are often the same person, whose
		// client did not send the password again: tell them it is gone, and
		// how to set one. If they are not the same person, the owner learns
		// that someone used the address.
		if err := enqueueEmail(ctx, tx, KindSendPasswordRemovedNotice, userPayload{UserID: uid}, ""); err != nil {
			return err
		}
	case replaced:
		// Whoever chose the previous password and reads this mailbox (someone
		// who registered their own address, and whose code another person
		// used) learns that it stopped working, as after a reset.
		if err := securityNotice(ctx, tx, uid, notifications.PasswordChanged); err != nil {
			return err
		}
	}
	// Passkeys too (ADR-0043): whoever set the account up may have added
	// one. Registration needs a verified address, so a claimable account
	// should have none; any found are removed all the same (audited, near
	// the end for the reason below).
	if _, err := s.removePasskeys(ctx, tx, uid, audit.User(uid, "auth.passkeys_removed"), "email_claimed"); err != nil {
		return err
	}
	// Last, because audit.Record holds the audit chain lock until tx ends.
	// The keys are pw_set, had_pw and pw_replaced on purpose: audit.Record
	// replaces the value of every key that contains "password"
	// (logger.IsSensitiveKey), which would turn these booleans into
	// "[REDACTED]".
	return audit.Record(ctx, tx, audit.User(uid, "auth.email_verified").Target("user", uid.String()).
		With("method", method).With("pw_set", passwordSet).With("had_pw", hadPassword).With("pw_replaced", replaced).
		With("sessions_revoked", revoked))
}

// sendPasswordRemoved tells the owner of an address that confirming it with
// a code removed the password the account was registered with (worker
// side).
func (m *Mailer) sendPasswordRemoved(ctx context.Context, job *queue.Job) error {
	var p userPayload
	if err := job.DecodePayload(&p); err != nil {
		return err
	}
	u, err := m.loadRecipient(ctx, p.UserID)
	if err != nil || u == nil {
		return err
	}
	return m.send(ctx, mail.Message{
		To:      u.Email,
		Subject: "Your RouteVPN password was removed",
		Text: "Your e-mail address was confirmed with a code that was sent to this mailbox.\n\n" +
			"The password chosen when this RouteVPN account was registered has been removed, and every earlier sign-in " +
			"was signed out. A code shows that someone can read this mailbox; it does not show who chose that password.\n\n" +
			"To sign in with a password again, choose a new one here:\n\n" +
			m.link("/forgot-password", "") + "\n\n" +
			"If you did not confirm this address, someone else can read your e-mail: " +
			"secure your mailbox first, then choose a new password.\n",
	})
}
