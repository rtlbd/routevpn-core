<!-- Generated from api/openapi/openapi.yaml by `make api-docs`. Do not edit by hand. -->

# API Reference

Every endpoint of the RouteVPN Core REST API, with its authentication,
permission, parameters, an example request and example responses. The pages
are generated from the contract, [api/openapi/openapi.yaml](../openapi.yaml)
(OpenAPI 3.2.1), and the router's route tables, so they always list exactly the implemented
endpoints. Change the spec and run `make api-docs`; never edit these
files by hand.

Background that applies to every endpoint:

- [api-conventions.md](../api-conventions.md): envelope, pagination,
  idempotency, rate limits, versioning.
- [authentication.md](../authentication.md): tokens, refresh, two-factor
  authentication, the dashboard's cookie transport.
- [error-codes.md](../error-codes.md): every error code.
- [endpoint-reference.md](../endpoint-reference.md): hand-written notes on
  behaviour, grouped by phase.

## Running the examples

The examples use two shell variables:

```bash
export API=https://api.routevpn.example   # or http://localhost:8080 for the local stack (make dev-up)
export TOKEN=...                          # an access token, see below
```

Get an access token by signing in ([Authentication](auth.md)): the
response's `data.access_token` is valid for 15 minutes, and
`data.refresh_token` gets a new pair. Staff accounts finish the sign-in
with their second factor. Admin endpoints need a staff account with
two-factor authentication and the permission shown for the endpoint.
Creating requests that support it take an `Idempotency-Key` header
(`uuidgen` makes one). The examples pipe nicely into `jq`.

## Example values

Example bodies are checked against the schema when the reference is
generated, so every field, type, format and enum value shown is one the API
accepts or returns. The values themselves are illustrative: IDs are
well-formed but made up (the same object keeps the same ID across examples),
times are fixed, and nullable fields are shown as `null` when they are
usually empty (for example `revoked_at` of a live object). Lists show one
item.

## All endpoints (245)

### [Operations](operations.md)

| Method | Path | Summary | Access |
|---|---|---|---|
| `GET` | `/healthz` | [Liveness probe](operations.md#liveness-probe) | public |
| `GET` | `/readyz` | [Readiness probe](operations.md#readiness-probe) | public |

### [Authentication](auth.md)

| Method | Path | Summary | Access |
|---|---|---|---|
| `POST` | `/api/v1/auth/register` | [Register an account](auth.md#register-an-account) | public |
| `POST` | `/api/v1/auth/login` | [Sign in with e-mail and password](auth.md#sign-in-with-e-mail-and-password) | public |
| `POST` | `/api/v1/auth/mfa/verify` | [Complete sign-in with a second factor](auth.md#complete-sign-in-with-a-second-factor) | public |
| `POST` | `/api/v1/auth/passkey/options` | [Start a sign-in with a passkey](auth.md#start-a-sign-in-with-a-passkey) | public |
| `POST` | `/api/v1/auth/passkey/verify` | [Complete a sign-in with a passkey](auth.md#complete-a-sign-in-with-a-passkey) | public |
| `POST` | `/api/v1/auth/refresh` | [Rotate the refresh token](auth.md#rotate-the-refresh-token) | public |
| `POST` | `/api/v1/auth/logout` | [Sign out the current session](auth.md#sign-out-the-current-session) | signed in |
| `POST` | `/api/v1/auth/verify-email` | [Confirm an e-mail address](auth.md#confirm-an-e-mail-address) | public |
| `POST` | `/api/v1/auth/resend-verification` | [Send a new verification e-mail](auth.md#send-a-new-verification-e-mail) | signed in |
| `POST` | `/api/v1/auth/forgot-password` | [Request a password reset e-mail](auth.md#request-a-password-reset-e-mail) | public |
| `POST` | `/api/v1/auth/identify` | [Tell whether an e-mail address has an account](auth.md#tell-whether-an-e-mail-address-has-an-account) | public |
| `POST` | `/api/v1/auth/email-code` | [E-mail a sign-in code](auth.md#e-mail-a-sign-in-code) | public |
| `POST` | `/api/v1/auth/email-code/verify` | [Sign in with an e-mail code](auth.md#sign-in-with-an-e-mail-code) | public |
| `POST` | `/api/v1/auth/reset-password` | [Set a new password with a reset or invitation token](auth.md#set-a-new-password-with-a-reset-or-invitation-token) | public |
| `POST` | `/api/v1/auth/verify-email/code` | [Confirm an e-mail address with a code](auth.md#confirm-an-e-mail-address-with-a-code) | public |
| `POST` | `/api/v1/auth/reset-password/code` | [Set a new password with a code](auth.md#set-a-new-password-with-a-code) | public |
| `POST` | `/api/v1/auth/resend-code` | [E-mail a new verification or reset code](auth.md#e-mail-a-new-verification-or-reset-code) | public |

### [Profile](profile.md)

| Method | Path | Summary | Access |
|---|---|---|---|
| `GET` | `/api/v1/profile` | [Get the caller's account](profile.md#get-the-callers-account) | signed in |
| `PATCH` | `/api/v1/profile` | [Update the caller's profile](profile.md#update-the-callers-profile) | signed in |
| `POST` | `/api/v1/profile/password` | [Change the caller's password](profile.md#change-the-callers-password) | signed in |
| `POST` | `/api/v1/profile/delete` | [Delete the caller's account](profile.md#delete-the-callers-account) | signed in |
| `GET` | `/api/v1/profile/prices` | [The caller's own prices](profile.md#the-callers-own-prices) | signed in |
| `GET` | `/api/v1/profile/sessions` | [List the caller's active sessions](profile.md#list-the-callers-active-sessions) | signed in |
| `DELETE` | `/api/v1/profile/sessions/{sessionID}` | [Sign out one of the caller's sessions](profile.md#sign-out-one-of-the-callers-sessions) | signed in |
| `GET` | `/api/v1/profile/2fa` | [Get the caller's two-factor status](profile.md#get-the-callers-two-factor-status) | signed in |
| `POST` | `/api/v1/profile/2fa/setup` | [Start two-factor enrolment](profile.md#start-two-factor-enrolment) | signed in |
| `POST` | `/api/v1/profile/2fa/enable` | [Confirm two-factor enrolment](profile.md#confirm-two-factor-enrolment) | signed in |
| `POST` | `/api/v1/profile/2fa/disable` | [Turn two-factor authentication off](profile.md#turn-two-factor-authentication-off) | signed in |
| `POST` | `/api/v1/profile/2fa/recovery-codes` | [Replace the recovery codes](profile.md#replace-the-recovery-codes) | signed in |
| `GET` | `/api/v1/profile/passkeys` | [List the caller's passkeys](profile.md#list-the-callers-passkeys) | signed in |
| `POST` | `/api/v1/profile/passkeys` | [Add a passkey](profile.md#add-a-passkey) | signed in |
| `POST` | `/api/v1/profile/passkeys/options` | [Start adding a passkey](profile.md#start-adding-a-passkey) | signed in |
| `PATCH` | `/api/v1/profile/passkeys/{passkeyID}` | [Rename a passkey](profile.md#rename-a-passkey) | signed in |
| `POST` | `/api/v1/profile/passkeys/{passkeyID}/remove` | [Remove a passkey](profile.md#remove-a-passkey) | signed in |

### [Mobile app](app.md)

| Method | Path | Summary | Access |
|---|---|---|---|
| `GET` | `/api/v1/app/config` | [Supported builds of a mobile app, and its links and texts](app.md#supported-builds-of-a-mobile-app-and-its-links-and-texts) | public |
| `GET` | `/api/v1/app/pages/{page}` | [The FAQ, privacy policy or terms of service](app.md#the-faq-privacy-policy-or-terms-of-service) | public |

### [Plans](plans.md)

| Method | Path | Summary | Access |
|---|---|---|---|
| `GET` | `/api/v1/plans` | [List the plan catalogue](plans.md#list-the-plan-catalogue) | public |

### [Subscriptions](subscriptions.md)

| Method | Path | Summary | Access |
|---|---|---|---|
| `GET` | `/api/v1/subscriptions` | [List the caller's subscriptions](subscriptions.md#list-the-callers-subscriptions) | signed in |
| `GET` | `/api/v1/subscriptions/current` | [Get the caller's current subscription](subscriptions.md#get-the-callers-current-subscription) | signed in |

### [Devices](devices.md)

| Method | Path | Summary | Access |
|---|---|---|---|
| `GET` | `/api/v1/devices` | [List the caller's devices](devices.md#list-the-callers-devices) | signed in |
| `POST` | `/api/v1/devices` | [Register a device](devices.md#register-a-device) | signed in |
| `GET` | `/api/v1/devices/{deviceID}` | [Get one of the caller's devices](devices.md#get-one-of-the-callers-devices) | signed in |
| `PATCH` | `/api/v1/devices/{deviceID}` | [Rename a device or update its reported app version](devices.md#rename-a-device-or-update-its-reported-app-version) | signed in |
| `DELETE` | `/api/v1/devices/{deviceID}` | [Revoke a device](devices.md#revoke-a-device) | signed in |
| `POST` | `/api/v1/devices/{deviceID}/keys` | [Replace the device's key](devices.md#replace-the-devices-key) | signed in |
| `GET` | `/api/v1/devices/{deviceID}/connections` | [List the device's recent connects](devices.md#list-the-devices-recent-connects) | signed in |
| `GET` | `/api/v1/devices/{deviceID}/config` | [Get the device's complete configuration](devices.md#get-the-devices-complete-configuration) | signed in |
| `GET` | `/api/v1/devices/{deviceID}/network` | [Get the device's fleet network profile](devices.md#get-the-devices-fleet-network-profile) | signed in |

### [VPN](vpn.md)

| Method | Path | Summary | Access |
|---|---|---|---|
| `GET` | `/api/v1/vpn/servers` | [Regions with an available server](vpn.md#regions-with-an-available-server) | signed in |
| `POST` | `/api/v1/vpn/connect` | [Connect a device](vpn.md#connect-a-device) | signed in |
| `POST` | `/api/v1/vpn/disconnect` | [Disconnect a device](vpn.md#disconnect-a-device) | signed in |
| `GET` | `/api/v1/vpn/connections` | [The caller's connections](vpn.md#the-callers-connections) | signed in |
| `GET` | `/api/v1/vpn/connections/{connectionID}` | [One connection with its configuration](vpn.md#one-connection-with-its-configuration) | signed in |
| `GET` | `/api/v1/vpn/sessions` | [The caller's recent VPN sessions](vpn.md#the-callers-recent-vpn-sessions) | signed in |

### [Usage](usage.md)

| Method | Path | Summary | Access |
|---|---|---|---|
| `GET` | `/api/v1/usage` | [The caller's traffic](usage.md#the-callers-traffic) | signed in |

### [Payments and invoices](payments.md)

| Method | Path | Summary | Access |
|---|---|---|---|
| `GET` | `/api/v1/payments` | [The caller's payments](payments.md#the-callers-payments) | signed in |
| `POST` | `/api/v1/payments` | [Start a payment for a plan](payments.md#start-a-payment-for-a-plan) | signed in |
| `GET` | `/api/v1/payments/{paymentID}` | [One of the caller's payments](payments.md#one-of-the-callers-payments) | signed in |
| `POST` | `/api/v1/payments/webhooks/{provider}` | [Payment provider webhook](payments.md#payment-provider-webhook) | public |
| `GET` | `/api/v1/invoices` | [The caller's invoices](payments.md#the-callers-invoices) | signed in |
| `GET` | `/api/v1/invoices/{invoiceID}` | [One of the caller's invoices](payments.md#one-of-the-callers-invoices) | signed in |
| `GET` | `/api/v1/transactions` | [The caller's ledger](payments.md#the-callers-ledger) | signed in |
| `GET` | `/api/v1/wallet` | [The caller's wallet](payments.md#the-callers-wallet) | signed in |
| `GET` | `/api/v1/wallet/transactions` | [The caller's wallet ledger](payments.md#the-callers-wallet-ledger) | signed in |
| `GET` | `/api/v1/wallet/topups` | [The caller's top-ups](payments.md#the-callers-top-ups) | signed in |
| `POST` | `/api/v1/wallet/topups` | [Submit a top-up](payments.md#submit-a-top-up) | signed in |
| `POST` | `/api/v1/wallet/topups/{topupID}/cancel` | [Withdraw a pending top-up](payments.md#withdraw-a-pending-top-up) | signed in |
| `GET` | `/api/v1/wallet/auto-renew` | [Automatic renewal of the caller's plan](payments.md#automatic-renewal-of-the-callers-plan) | signed in |
| `PUT` | `/api/v1/wallet/auto-renew` | [Turn automatic renewal on or off](payments.md#turn-automatic-renewal-on-or-off) | signed in |
| `POST` | `/api/v1/wallet/purchases` | [Buy a plan with the wallet](payments.md#buy-a-plan-with-the-wallet) | signed in |
| `GET` | `/api/v1/wallet/plan-changes` | [What changing the plan costs](payments.md#what-changing-the-plan-costs) | signed in |
| `POST` | `/api/v1/wallet/plan-changes` | [Change the plan](payments.md#change-the-plan) | signed in |
| `DELETE` | `/api/v1/wallet/plan-changes` | [Keep the current plan](payments.md#keep-the-current-plan) | signed in |

### [Scratch cards](cards.md)

| Method | Path | Summary | Access |
|---|---|---|---|
| `POST` | `/api/v1/cards/activate` | [Sign in with a scratch card](cards.md#sign-in-with-a-scratch-card) | public |
| `POST` | `/api/v1/cards/redeem` | [Redeem a card on the signed-in account (renewal)](cards.md#redeem-a-card-on-the-signed-in-account-renewal) | signed in |

### [Notifications](notifications.md)

| Method | Path | Summary | Access |
|---|---|---|---|
| `GET` | `/api/v1/notifications` | [The caller's notifications](notifications.md#the-callers-notifications) | signed in |
| `PATCH` | `/api/v1/notifications/{notificationID}` | [Mark a notification read](notifications.md#mark-a-notification-read) | signed in |

### [Reseller](reseller.md)

| Method | Path | Summary | Access |
|---|---|---|---|
| `GET` | `/api/v1/reseller/account` | [The caller's reseller account](reseller.md#the-callers-reseller-account) | reseller |
| `GET` | `/api/v1/reseller/business` | [Customers and purchases at a glance](reseller.md#customers-and-purchases-at-a-glance) | reseller |
| `GET` | `/api/v1/reseller/transactions` | [The wallet ledger](reseller.md#the-wallet-ledger) | reseller |
| `GET` | `/api/v1/reseller/plans` | [Plans the reseller may sell](reseller.md#plans-the-reseller-may-sell) | reseller |
| `GET` | `/api/v1/reseller/customers` | [The reseller's customers](reseller.md#the-resellers-customers) | reseller |
| `POST` | `/api/v1/reseller/customers` | [Create a customer](reseller.md#create-a-customer) | reseller |
| `GET` | `/api/v1/reseller/customers/{userID}` | [One customer with their subscription](reseller.md#one-customer-with-their-subscription) | reseller |
| `POST` | `/api/v1/reseller/customers/{userID}/subscriptions` | [Sell a customer one term](reseller.md#sell-a-customer-one-term) | reseller |
| `GET` | `/api/v1/reseller/card-stats` | [Statistics of the reseller's cards](reseller.md#statistics-of-the-resellers-cards) | reseller |
| `GET` | `/api/v1/reseller/card-batches` | [The reseller's card batches](reseller.md#the-resellers-card-batches) | reseller |
| `POST` | `/api/v1/reseller/card-batches` | [Buy a batch of scratch cards](reseller.md#buy-a-batch-of-scratch-cards) | reseller |
| `GET` | `/api/v1/reseller/card-batches/{batchID}` | [One of the reseller's card batches](reseller.md#one-of-the-resellers-card-batches) | reseller |
| `POST` | `/api/v1/reseller/card-batches/{batchID}/export` | [Export the batch's unused cards again](reseller.md#export-the-batchs-unused-cards-again) | reseller |
| `GET` | `/api/v1/reseller/cards` | [Cards of the reseller's batches](reseller.md#cards-of-the-resellers-batches) | reseller |
| `POST` | `/api/v1/reseller/cards/reset` | [Reset a card from the reseller's batches, by number](reseller.md#reset-a-card-from-the-resellers-batches-by-number) | reseller |
| `POST` | `/api/v1/reseller/cards/{cardID}/reset` | [Reset a card from the reseller's batches, by ID](reseller.md#reset-a-card-from-the-resellers-batches-by-id) | reseller |
| `POST` | `/api/v1/reseller/cards/{cardID}/reveal` | [Show the full number of one of the reseller's unused cards](reseller.md#show-the-full-number-of-one-of-the-resellers-unused-cards) | reseller |
| `GET` | `/api/v1/reseller/api-keys` | [The reseller's API settings and keys](reseller.md#the-resellers-api-settings-and-keys) | reseller |
| `POST` | `/api/v1/reseller/api-keys` | [Make an API key](reseller.md#make-an-api-key) | reseller |
| `POST` | `/api/v1/reseller/api-keys/{keyID}/revoke` | [Turn an API key off for good](reseller.md#turn-an-api-key-off-for-good) | reseller |

### [Node setup](node-setup.md)

| Method | Path | Summary | Access |
|---|---|---|---|
| `GET` | `/api/v1/node-setup/script` | [The node setup script](node-setup.md#the-node-setup-script) | public |
| `GET` | `/api/v1/node-setup/manifest` | [The settings of the node being set up](node-setup.md#the-settings-of-the-node-being-set-up) | node setup token |
| `GET` | `/api/v1/node-setup/files/{name}` | [A file of the Agent release](node-setup.md#a-file-of-the-agent-release) | node setup token |

### [Admin: accounts, roles and audit](admin-accounts.md)

| Method | Path | Summary | Access |
|---|---|---|---|
| `GET` | `/api/v1/admin/users` | [Search accounts](admin-accounts.md#search-accounts) | `users:read` |
| `POST` | `/api/v1/admin/users` | [Create a user](admin-accounts.md#create-a-user) | `users:create` |
| `GET` | `/api/v1/admin/users/{userID}` | [Get an account](admin-accounts.md#get-an-account) | `users:read` |
| `PATCH` | `/api/v1/admin/users/{userID}` | [Update an account's profile or metadata](admin-accounts.md#update-an-accounts-profile-or-metadata) | `users:write` |
| `DELETE` | `/api/v1/admin/users/{userID}` | [Delete (anonymise) an account](admin-accounts.md#delete-anonymise-an-account) | `users:delete` |
| `POST` | `/api/v1/admin/users/{userID}/suspend` | [Suspend an account](admin-accounts.md#suspend-an-account) | `users:suspend` |
| `POST` | `/api/v1/admin/users/{userID}/reactivate` | [Lift a suspension](admin-accounts.md#lift-a-suspension) | `users:suspend` |
| `GET` | `/api/v1/admin/users/{userID}/roles` | [Get an account's roles](admin-accounts.md#get-an-accounts-roles) | `roles:read` |
| `PUT` | `/api/v1/admin/users/{userID}/roles` | [Replace an account's roles](admin-accounts.md#replace-an-accounts-roles) | `roles:assign` |
| `GET` | `/api/v1/admin/users/{userID}/sessions` | [List an account's active sessions](admin-accounts.md#list-an-accounts-active-sessions) | `sessions:read` |
| `DELETE` | `/api/v1/admin/users/{userID}/sessions` | [Sign an account out everywhere](admin-accounts.md#sign-an-account-out-everywhere) | `sessions:revoke` |
| `GET` | `/api/v1/admin/roles` | [List roles](admin-accounts.md#list-roles) | `roles:read` |
| `POST` | `/api/v1/admin/roles` | [Create a custom role](admin-accounts.md#create-a-custom-role) | `roles:write` |
| `GET` | `/api/v1/admin/roles/{roleID}` | [Get a role](admin-accounts.md#get-a-role) | `roles:read` |
| `PATCH` | `/api/v1/admin/roles/{roleID}` | [Update a custom role](admin-accounts.md#update-a-custom-role) | `roles:write` |
| `DELETE` | `/api/v1/admin/roles/{roleID}` | [Delete a custom role](admin-accounts.md#delete-a-custom-role) | `roles:write` |
| `GET` | `/api/v1/admin/permissions` | [List the permission catalogue](admin-accounts.md#list-the-permission-catalogue) | `roles:read` |
| `GET` | `/api/v1/admin/audit-logs` | [Search the audit log](admin-accounts.md#search-the-audit-log) | `audit:read` |
| `GET` | `/api/v1/admin/users/{userID}/devices` | [List a user's devices](admin-accounts.md#list-a-users-devices) | `devices:read` |
| `GET` | `/api/v1/admin/users/{userID}/wallet` | [An account's wallet](admin-accounts.md#an-accounts-wallet) | `payments:read` |
| `GET` | `/api/v1/admin/users/{userID}/wallet/auto-renew` | [Automatic renewal of an account's plan](admin-accounts.md#automatic-renewal-of-an-accounts-plan) | `payments:read` |
| `GET` | `/api/v1/admin/users/{userID}/wallet/transactions` | [An account's wallet ledger](admin-accounts.md#an-accounts-wallet-ledger) | `payments:read` |
| `POST` | `/api/v1/admin/users/{userID}/wallet/topups` | [Add money to an account's wallet](admin-accounts.md#add-money-to-an-accounts-wallet) | `payments:write` |
| `POST` | `/api/v1/admin/users/{userID}/wallet/adjust` | [Correct an account's wallet](admin-accounts.md#correct-an-accounts-wallet) | `payments:write` |
| `GET` | `/api/v1/admin/users/{userID}/prices` | [A customer's own prices](admin-accounts.md#a-customers-own-prices) | `plans:read` |
| `PUT` | `/api/v1/admin/users/{userID}/prices/{planID}` | [Set a customer's own price for a plan](admin-accounts.md#set-a-customers-own-price-for-a-plan) | `plans:write` |
| `DELETE` | `/api/v1/admin/users/{userID}/prices/{planID}` | [Remove a customer's own price](admin-accounts.md#remove-a-customers-own-price) | `plans:write` |
| `GET` | `/api/v1/admin/users/{userID}/usage` | [A user's traffic](admin-accounts.md#a-users-traffic) | `usage:read` |

### [Admin: plans and subscriptions](admin-plans-subscriptions.md)

| Method | Path | Summary | Access |
|---|---|---|---|
| `GET` | `/api/v1/admin/plans` | [List all plans](admin-plans-subscriptions.md#list-all-plans) | `plans:read` |
| `POST` | `/api/v1/admin/plans` | [Create a plan](admin-plans-subscriptions.md#create-a-plan) | `plans:write` |
| `GET` | `/api/v1/admin/plans/{planID}` | [Get a plan](admin-plans-subscriptions.md#get-a-plan) | `plans:read` |
| `PATCH` | `/api/v1/admin/plans/{planID}` | [Update a plan](admin-plans-subscriptions.md#update-a-plan) | `plans:write` |
| `GET` | `/api/v1/admin/subscriptions` | [List subscriptions](admin-plans-subscriptions.md#list-subscriptions) | `subscriptions:read` |
| `POST` | `/api/v1/admin/subscriptions` | [Grant a subscription](admin-plans-subscriptions.md#grant-a-subscription) | `subscriptions:write` |
| `GET` | `/api/v1/admin/subscriptions/{subscriptionID}` | [Get a subscription](admin-plans-subscriptions.md#get-a-subscription) | `subscriptions:read` |
| `GET` | `/api/v1/admin/subscriptions/{subscriptionID}/history` | [Get a subscription's history](admin-plans-subscriptions.md#get-a-subscriptions-history) | `subscriptions:read` |
| `POST` | `/api/v1/admin/subscriptions/{subscriptionID}/extend` | [Extend a subscription](admin-plans-subscriptions.md#extend-a-subscription) | `subscriptions:write` |
| `POST` | `/api/v1/admin/subscriptions/{subscriptionID}/suspend` | [Suspend a subscription](admin-plans-subscriptions.md#suspend-a-subscription) | `subscriptions:write` |
| `POST` | `/api/v1/admin/subscriptions/{subscriptionID}/reactivate` | [Lift a suspension](admin-plans-subscriptions.md#lift-a-suspension) | `subscriptions:write` |
| `POST` | `/api/v1/admin/subscriptions/{subscriptionID}/cancel` | [Cancel a subscription](admin-plans-subscriptions.md#cancel-a-subscription) | `subscriptions:write` |
| `POST` | `/api/v1/admin/subscriptions/{subscriptionID}/withdraw-cancellation` | [Withdraw a scheduled cancellation](admin-plans-subscriptions.md#withdraw-a-scheduled-cancellation) | `subscriptions:write` |

### [Admin: nodes](admin-nodes.md)

| Method | Path | Summary | Access |
|---|---|---|---|
| `GET` | `/api/v1/admin/nodes` | [List VPN nodes](admin-nodes.md#list-vpn-nodes) | `nodes:read` |
| `POST` | `/api/v1/admin/nodes` | [Add a VPN node](admin-nodes.md#add-a-vpn-node) | `nodes:write` |
| `GET` | `/api/v1/admin/nodes/{nodeID}` | [Get a VPN node](admin-nodes.md#get-a-vpn-node) | `nodes:read` |
| `PATCH` | `/api/v1/admin/nodes/{nodeID}` | [Edit a VPN node](admin-nodes.md#edit-a-vpn-node) | `nodes:write` |
| `DELETE` | `/api/v1/admin/nodes/{nodeID}` | [Delete a node no customer used](admin-nodes.md#delete-a-node-no-customer-used) | `nodes:write` |
| `POST` | `/api/v1/admin/nodes/{nodeID}/enable` | [Enable a node](admin-nodes.md#enable-a-node) | `nodes:write` |
| `POST` | `/api/v1/admin/nodes/{nodeID}/disable` | [Disable a node](admin-nodes.md#disable-a-node) | `nodes:write` |
| `POST` | `/api/v1/admin/nodes/{nodeID}/maintenance` | [Put a node into maintenance](admin-nodes.md#put-a-node-into-maintenance) | `nodes:write` |
| `POST` | `/api/v1/admin/nodes/{nodeID}/drain` | [Drain a node](admin-nodes.md#drain-a-node) | `nodes:write` |
| `PUT` | `/api/v1/admin/nodes/{nodeID}/fleet` | [Opt a node into the fleet or out of it](admin-nodes.md#opt-a-node-into-the-fleet-or-out-of-it) | `nodes:write` |
| `POST` | `/api/v1/admin/nodes/{nodeID}/decommission` | [Decommission a node](admin-nodes.md#decommission-a-node) | `nodes:write` |
| `POST` | `/api/v1/admin/nodes/{nodeID}/enrolment-token` | [Issue a node enrolment token](admin-nodes.md#issue-a-node-enrolment-token) | `nodes:enrol` |
| `POST` | `/api/v1/admin/nodes/setup` | [Create a node for the one-command setup](admin-nodes.md#create-a-node-for-the-one-command-setup) | `nodes:enrol` |
| `POST` | `/api/v1/admin/nodes/{nodeID}/setup-command` | [Issue a new setup command for a node](admin-nodes.md#issue-a-new-setup-command-for-a-node) | `nodes:enrol` |
| `POST` | `/api/v1/admin/nodes/{nodeID}/probe` | [Test a real connection through a node](admin-nodes.md#test-a-real-connection-through-a-node) | `nodes:write` |
| `GET` | `/api/v1/admin/nodes/{nodeID}/certificates` | [List a node's certificates](admin-nodes.md#list-a-nodes-certificates) | `nodes:read` |
| `POST` | `/api/v1/admin/nodes/{nodeID}/certificates/{certificateID}/revoke` | [Revoke a node certificate](admin-nodes.md#revoke-a-node-certificate) | `nodes:enrol` |
| `GET` | `/api/v1/admin/nodes/{nodeID}/heartbeats` | [Recent heartbeats of a node](admin-nodes.md#recent-heartbeats-of-a-node) | `nodes:read` |
| `GET` | `/api/v1/admin/nodes/{nodeID}/metrics` | [A node's heartbeats over time](admin-nodes.md#a-nodes-heartbeats-over-time) | `nodes:read` |
| `GET` | `/api/v1/admin/nodes/{nodeID}/ip-pool` | [A node's tunnel address pool](admin-nodes.md#a-nodes-tunnel-address-pool) | `nodes:read` |
| `PUT` | `/api/v1/admin/nodes/{nodeID}/ip-pool` | [Set a node's tunnel address pool](admin-nodes.md#set-a-nodes-tunnel-address-pool) | `nodes:write` |
| `GET` | `/api/v1/admin/nodes/{nodeID}/ip-pools` | [All tunnel address pools of a node](admin-nodes.md#all-tunnel-address-pools-of-a-node) | `nodes:read` |
| `PUT` | `/api/v1/admin/nodes/{nodeID}/engines/{engineID}/ip-pools/{family}` | [Set an engine's tunnel address pool](admin-nodes.md#set-an-engines-tunnel-address-pool) | `nodes:write` |
| `DELETE` | `/api/v1/admin/nodes/{nodeID}/engines/{engineID}/ip-pools/{family}` | [Remove an engine's tunnel address pool](admin-nodes.md#remove-an-engines-tunnel-address-pool) | `nodes:write` |
| `POST` | `/api/v1/admin/nodes/{nodeID}/reconcile` | [Reconcile a node now](admin-nodes.md#reconcile-a-node-now) | `nodes:write` |
| `GET` | `/api/v1/admin/vpn/settings` | [VPN engine settings and the sync state of every engine](admin-nodes.md#vpn-engine-settings-and-the-sync-state-of-every-engine) | `nodes:read` |
| `PUT` | `/api/v1/admin/vpn/settings` | [Save the VPN engine settings](admin-nodes.md#save-the-vpn-engine-settings) | `nodes:write` |
| `POST` | `/api/v1/admin/vpn/settings/preview` | [What saving these VPN engine settings would affect](admin-nodes.md#what-saving-these-vpn-engine-settings-would-affect) | `nodes:read` |
| `GET` | `/api/v1/admin/vpn/fleet` | [The fleet's address pools and installations](admin-nodes.md#the-fleets-address-pools-and-installations) | `nodes:read` |

### [Admin: devices, connections and sessions](admin-vpn.md)

| Method | Path | Summary | Access |
|---|---|---|---|
| `GET` | `/api/v1/admin/devices/{deviceID}` | [Get a device](admin-vpn.md#get-a-device) | `devices:read` |
| `GET` | `/api/v1/admin/devices/{deviceID}/connections` | [List a device's recent connects](admin-vpn.md#list-a-devices-recent-connects) | `devices:read` |
| `POST` | `/api/v1/admin/devices/{deviceID}/revoke` | [Revoke a user's device](admin-vpn.md#revoke-a-users-device) | `devices:revoke` |
| `GET` | `/api/v1/admin/peers` | [List VPN peers](admin-vpn.md#list-vpn-peers) | `peers:read` |
| `GET` | `/api/v1/admin/peers/{peerID}` | [A VPN peer with its history](admin-vpn.md#a-vpn-peer-with-its-history) | `peers:read` |
| `POST` | `/api/v1/admin/peers/{peerID}/revoke` | [Revoke a VPN peer](admin-vpn.md#revoke-a-vpn-peer) | `peers:revoke` |
| `GET` | `/api/v1/admin/vpn-sessions` | [List VPN sessions](admin-vpn.md#list-vpn-sessions) | `peers:read` |

### [Admin: payments, wallets, invoices and ledger](admin-billing.md)

| Method | Path | Summary | Access |
|---|---|---|---|
| `GET` | `/api/v1/admin/payments` | [List payments](admin-billing.md#list-payments) | `payments:read` |
| `POST` | `/api/v1/admin/payments` | [Record a payment received by other means](admin-billing.md#record-a-payment-received-by-other-means) | `payments:write` |
| `GET` | `/api/v1/admin/payments/{paymentID}` | [A payment with its webhook events](admin-billing.md#a-payment-with-its-webhook-events) | `payments:read` |
| `POST` | `/api/v1/admin/payments/{paymentID}/approve` | [Apply a payment held for review](admin-billing.md#apply-a-payment-held-for-review) | `payments:write` |
| `POST` | `/api/v1/admin/payments/{paymentID}/refund` | [Refund a payment](admin-billing.md#refund-a-payment) | `payments:refund` |
| `GET` | `/api/v1/admin/wallet/summary` | [The wallets in numbers](admin-billing.md#the-wallets-in-numbers) | `payments:read` |
| `GET` | `/api/v1/admin/wallet/settings` | [Where customers send money](admin-billing.md#where-customers-send-money) | `payments:read` |
| `PUT` | `/api/v1/admin/wallet/settings` | [Set where customers send money](admin-billing.md#set-where-customers-send-money) | `payments:write` |
| `GET` | `/api/v1/admin/wallet/topups` | [List top-ups](admin-billing.md#list-top-ups) | `payments:read` |
| `POST` | `/api/v1/admin/wallet/topups/{topupID}/approve` | [Approve a top-up](admin-billing.md#approve-a-top-up) | `payments:write` |
| `POST` | `/api/v1/admin/wallet/topups/{topupID}/reject` | [Reject a top-up](admin-billing.md#reject-a-top-up) | `payments:write` |
| `GET` | `/api/v1/admin/invoices` | [List invoices](admin-billing.md#list-invoices) | `payments:read` |
| `GET` | `/api/v1/admin/invoices/{invoiceID}` | [One invoice](admin-billing.md#one-invoice) | `payments:read` |
| `GET` | `/api/v1/admin/transactions` | [The money ledger](admin-billing.md#the-money-ledger) | `payments:read` |

### [Admin: scratch cards](admin-cards.md)

| Method | Path | Summary | Access |
|---|---|---|---|
| `GET` | `/api/v1/admin/card-stats` | [Card manager statistics](admin-cards.md#card-manager-statistics) | `cards:read` |
| `GET` | `/api/v1/admin/card-batches` | [List card batches](admin-cards.md#list-card-batches) | `cards:read` |
| `POST` | `/api/v1/admin/card-batches` | [Create a batch of scratch cards](admin-cards.md#create-a-batch-of-scratch-cards) | `cards:write` |
| `GET` | `/api/v1/admin/card-batches/{batchID}` | [A card batch](admin-cards.md#a-card-batch) | `cards:read` |
| `POST` | `/api/v1/admin/card-batches/{batchID}/approve` | [Approve a staff card batch](admin-cards.md#approve-a-staff-card-batch) | `cards:write` |
| `POST` | `/api/v1/admin/card-batches/{batchID}/suspend` | [Suspend a card batch](admin-cards.md#suspend-a-card-batch) | `cards:write` |
| `POST` | `/api/v1/admin/card-batches/{batchID}/reactivate` | [Reactivate a suspended card batch](admin-cards.md#reactivate-a-suspended-card-batch) | `cards:write` |
| `POST` | `/api/v1/admin/card-batches/{batchID}/remove` | [Remove a card batch](admin-cards.md#remove-a-card-batch) | `cards:write` |
| `POST` | `/api/v1/admin/card-batches/{batchID}/export` | [Export the batch's unused cards again](admin-cards.md#export-the-batchs-unused-cards-again) | `cards:write` |
| `GET` | `/api/v1/admin/cards` | [List cards](admin-cards.md#list-cards) | `cards:read` |
| `POST` | `/api/v1/admin/cards/reset` | [Reset a card, by number](admin-cards.md#reset-a-card-by-number) | `cards:write` |
| `POST` | `/api/v1/admin/cards/{cardID}/reset` | [Reset a card, by ID](admin-cards.md#reset-a-card-by-id) | `cards:write` |
| `POST` | `/api/v1/admin/cards/{cardID}/reveal` | [Show a card's full number](admin-cards.md#show-a-cards-full-number) | `cards:reveal` |
| `POST` | `/api/v1/admin/cards/{cardID}/suspend` | [Suspend one card](admin-cards.md#suspend-one-card) | `cards:write` |
| `POST` | `/api/v1/admin/cards/{cardID}/reactivate` | [Reactivate one card](admin-cards.md#reactivate-one-card) | `cards:write` |

### [Admin: resellers](admin-resellers.md)

| Method | Path | Summary | Access |
|---|---|---|---|
| `GET` | `/api/v1/admin/resellers` | [List resellers](admin-resellers.md#list-resellers) | `resellers:read` |
| `POST` | `/api/v1/admin/resellers` | [Create a reseller](admin-resellers.md#create-a-reseller) | `resellers:write` |
| `GET` | `/api/v1/admin/resellers/summary` | [Count resellers](admin-resellers.md#count-resellers) | `resellers:read` |
| `GET` | `/api/v1/admin/resellers/default-plans` | [Plans a new reseller could sell](admin-resellers.md#plans-a-new-reseller-could-sell) | `resellers:read` |
| `GET` | `/api/v1/admin/resellers/{resellerID}` | [One reseller](admin-resellers.md#one-reseller) | `resellers:read` |
| `PATCH` | `/api/v1/admin/resellers/{resellerID}` | [Rename a reseller](admin-resellers.md#rename-a-reseller) | `resellers:write` |
| `POST` | `/api/v1/admin/resellers/{resellerID}/suspend` | [Suspend a reseller](admin-resellers.md#suspend-a-reseller) | `resellers:write` |
| `POST` | `/api/v1/admin/resellers/{resellerID}/reactivate` | [Reactivate a reseller](admin-resellers.md#reactivate-a-reseller) | `resellers:write` |
| `POST` | `/api/v1/admin/resellers/{resellerID}/credit` | [Credit a reseller's wallet](admin-resellers.md#credit-a-resellers-wallet) | `resellers:write` |
| `POST` | `/api/v1/admin/resellers/{resellerID}/adjust` | [Correct a reseller's wallet](admin-resellers.md#correct-a-resellers-wallet) | `resellers:write` |
| `GET` | `/api/v1/admin/resellers/{resellerID}/transactions` | [A reseller's wallet ledger](admin-resellers.md#a-resellers-wallet-ledger) | `resellers:read` |
| `GET` | `/api/v1/admin/resellers/{resellerID}/plans` | [A reseller's plans](admin-resellers.md#a-resellers-plans) | `resellers:read` |
| `PUT` | `/api/v1/admin/resellers/{resellerID}/plans/{planID}` | [Set a reseller's own price for a plan](admin-resellers.md#set-a-resellers-own-price-for-a-plan) | `resellers:write` |
| `DELETE` | `/api/v1/admin/resellers/{resellerID}/plans/{planID}` | [Remove a reseller's own price](admin-resellers.md#remove-a-resellers-own-price) | `resellers:write` |
| `GET` | `/api/v1/admin/resellers/{resellerID}/business` | [A reseller's customers and purchases at a glance](admin-resellers.md#a-resellers-customers-and-purchases-at-a-glance) | `resellers:read` |
| `GET` | `/api/v1/admin/resellers/{resellerID}/customers` | [A reseller's customers](admin-resellers.md#a-resellers-customers) | `resellers:read` |
| `GET` | `/api/v1/admin/resellers/{resellerID}/api` | [A reseller's API settings and keys](admin-resellers.md#a-resellers-api-settings-and-keys) | `resellers:read` |
| `PUT` | `/api/v1/admin/resellers/{resellerID}/api` | [Turn a reseller's use of the API on or off](admin-resellers.md#turn-a-resellers-use-of-the-api-on-or-off) | `resellers:write` |
| `POST` | `/api/v1/admin/resellers/{resellerID}/api-keys/{keyID}/revoke` | [Turn a reseller's API key off for good](admin-resellers.md#turn-a-resellers-api-key-off-for-good) | `resellers:write` |

### [Admin: mobile app](admin-app.md)

| Method | Path | Summary | Access |
|---|---|---|---|
| `GET` | `/api/v1/admin/app-info` | [The links and texts the mobile apps show](admin-app.md#the-links-and-texts-the-mobile-apps-show) | `app:read` |
| `PUT` | `/api/v1/admin/app-info` | [Change the links and texts the mobile apps show](admin-app.md#change-the-links-and-texts-the-mobile-apps-show) | `app:write` |
| `GET` | `/api/v1/admin/app-pages` | [The FAQ, privacy policy and terms of service](admin-app.md#the-faq-privacy-policy-and-terms-of-service) | `app:read` |
| `PUT` | `/api/v1/admin/app-pages/{page}` | [Write the FAQ, privacy policy or terms of service](admin-app.md#write-the-faq-privacy-policy-or-terms-of-service) | `app:write` |

### [Admin: backups and restores](admin-backups.md)

| Method | Path | Summary | Access |
|---|---|---|---|
| `GET` | `/api/v1/admin/backups` | [Backups, off-host destinations, the backup runner and recent operations](admin-backups.md#backups-off-host-destinations-the-backup-runner-and-recent-operations) | `backups:read` |
| `GET` | `/api/v1/admin/backups/operations` | [Backup and restore operations](admin-backups.md#backup-and-restore-operations) | `backups:read` |
| `POST` | `/api/v1/admin/backups/operations` | [Start a backup, an off-host copy, or a test or listing of a destination](admin-backups.md#start-a-backup-an-off-host-copy-or-a-test-or-listing-of-a-destination) | `backups:manage` |
| `GET` | `/api/v1/admin/backups/operations/{operationID}` | [One backup or restore operation](admin-backups.md#one-backup-or-restore-operation) | `backups:read` |
| `POST` | `/api/v1/admin/backups/operations/{operationID}/cancel` | [Cancel a queued operation](admin-backups.md#cancel-a-queued-operation) | `backups:read` |
| `POST` | `/api/v1/admin/backups/restores` | [Restore the database from a backup](admin-backups.md#restore-the-database-from-a-backup) | `backups:restore` |
| `POST` | `/api/v1/admin/backups/verifications` | [Test-restore a dump without touching the database](admin-backups.md#test-restore-a-dump-without-touching-the-database) | `backups:restore` |
| `POST` | `/api/v1/admin/backups/destinations` | [Add an off-host destination](admin-backups.md#add-an-off-host-destination) | `backups:manage` |
| `PUT` | `/api/v1/admin/backups/destinations/{destinationID}` | [Change an off-host destination](admin-backups.md#change-an-off-host-destination) | `backups:manage` |
| `DELETE` | `/api/v1/admin/backups/destinations/{destinationID}` | [Remove an off-host destination](admin-backups.md#remove-an-off-host-destination) | `backups:manage` |
| `PUT` | `/api/v1/admin/backups/settings` | [Change the backup schedule and retention](admin-backups.md#change-the-backup-schedule-and-retention) | `backups:manage` |

### [Admin: system](admin-system.md)

| Method | Path | Summary | Access |
|---|---|---|---|
| `GET` | `/api/v1/admin/system` | [The Core server, its processes, database and versions](admin-system.md#the-core-server-its-processes-database-and-versions) | `system:read` |
| `GET` | `/api/v1/admin/system/metrics` | [The Core server's load over time](admin-system.md#the-core-servers-load-over-time) | `system:read` |
| `GET` | `/api/v1/admin/system/app-metrics` | [The application's own metrics, from Prometheus](admin-system.md#the-applications-own-metrics-from-prometheus) | `system:read` |

## Errors

Every error uses the same envelope ([ADR-0010](../../architecture/architecture-decisions/0010-api-envelope-and-error-model.md)). `code` is stable and listed in [error-codes.md](../error-codes.md); `message` is for people and must not be parsed; `details` lists invalid fields on `422 validation_failed`.

```json
{
  "error": {
    "code": "not_found",
    "message": "resource not found",
    "request_id": "0193a4c2-6f1e-7c2b-9d55-3f0a8b7e1c42"
  }
}
```
