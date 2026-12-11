// Package payments takes payments through provider adapters with
// server-side confirmation (webhooks; client-reported status is never
// trusted), records manual payments, approvals and refunds, and manages
// customer prices. No real payment provider is integrated yet.
//
// Design: docs/modules/payments.md
package payments
