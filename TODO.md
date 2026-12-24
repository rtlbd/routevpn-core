# TODO — RouteVPN Core

এই তালিকা কোড, `docs/roadmap/known-limitations.md`,
`docs/dashboard/ux-assessment.md` আর
`docs/architecture/repository-assessment.md` দেখে বানানো (ডিসেম্বর ২০২৬)।

- `[x]` = কাজ শেষ, কোড আর টেস্ট আছে।
- `[ ]` = বাকি বা নতুন ফিচার।
- অগ্রাধিকার:
  - **P1**: এখনই দরকার;
  - **P2**: পরের ধাপে;
  - **P3**: পরে বা প্রয়োজন হলে।

কোনো কাজ শেষ হলে টিক দিন। কাজটা `docs/` এর কোনো limitation বা
proposal হলে সেখানেও আপডেট করুন।

---

## ১. যা আছে (Implemented)

### Platform ও infrastructure
- [x] Modular monolith: `api`, `worker`, `nodegw`, `migrate`, `admin` (ADR-0001)
- [x] Environment আর `_FILE` secret দিয়ে config, যাচাইসহ (ADR-0005)
- [x] PostgreSQL job queue: retry, backoff, lease, dead-letter (ADR-0003)
- [x] Health, readiness আর আলাদা ops listener (ADR-0008)
- [x] Response envelope আর error code catalogue (ADR-0010)
- [x] Idempotency-Key store (ADR-0015)
- [x] Least-privilege database role (ADR-0022)
- [x] Data retention, প্রতি table-এর জন্য আলাদা নিয়ম (ADR-0023)
- [x] Structured log, redaction সহ; log-এ query string বা password যায় না (CI এটা পরীক্ষা করে)

### Identity ও নিরাপত্তা
- [x] রেজিস্ট্রেশন, লগইন, ইমেইল ভেরিফিকেশন, পাসওয়ার্ড রিসেট
- [x] Enumeration-safe flow (ADR-0012)
- [x] ১৫ মিনিটের access JWT (EdDSA); rotating refresh token, reuse detection সহ
- [x] প্রতি request-এ session যাচাই (ADR-0011)
- [x] TOTP 2FA আর recovery code; স্টাফের জন্য 2FA বাধ্যতামূলক
- [x] ইমেইলে সাইন-ইন কোড (ADR-0031)
- [x] নিরাপত্তা নোটিস ইমেইল: নতুন ডিভাইস, পাসওয়ার্ড বদল, 2FA বদল, token reuse
- [x] RBAC: পারমিশন catalogue, রোল, privilege-escalation guard
- [x] Hash-chained append-only audit log, প্রতিদিন চেইন যাচাই (ADR-0013)
- [x] Web: refresh token HttpOnly cookie-তে, কড়া CSP (ADR-0029)

### Plan, subscription, device
- [x] Plan আর plan price
- [x] Customer আর reseller-এর দাম, নির্দিষ্ট গ্রাহকের জন্য আলাদা দাম
- [x] Subscription: grant, extend, suspend, reactivate, cancel, ইতিহাস
- [x] Entitlement snapshot, মেয়াদ শেষ হওয়া, revocation outbox (ADR-0016)
- [x] মেয়াদ শেষের ৭ দিন আর ১ দিন আগে রিমাইন্ডার ইমেইল
- [x] Device: client নিজে key বানায়, private key সার্ভারে আসে না (ADR-0007)
- [x] Device: Core key বানিয়ে এনক্রিপ্ট করে রাখে, QR/.conf যেকোনো সময় আবার দেখা যায় (ADR-0034)

### VPN control plane
- [x] Node inventory, enrolment token, node PKI, mTLS gateway (ADR-0017)
- [x] Heartbeat, health state machine, maintenance আর drain
- [x] এক কমান্ডে node setup, স্বয়ংক্রিয় /16, connection probe (ADR-0030)
- [x] Agent gRPC protocol: `RegisterNode`, `RenewCertificate`, `Heartbeat`, `Connect` stream (ADR-0018)
- [x] Agent command mailbox (ADR-0019)
- [x] Peer provisioning, generation, reconciliation
- [x] IPAM: IPv4 + IPv6 (`fd00::/8`) pool, probe address
- [x] Node scheduler: region, tier, capacity, health
- [x] এক node-এ একাধিক engine, dual-stack, node tier (ADR-0025)
- [x] Disconnect হলেও peer থাকে, idle peer sweep (ADR-0028)
- [x] Handshake থেকে VPN session
- [x] Usage হিসাব (reset-safe, ADR-0021) আর bandwidth limit enforcement

### ব্যবসা
- [x] Invoice, append-only money ledger (ADR-0020)
- [x] Payment provider interface, server-side confirmation, test double
- [x] ম্যানুয়াল পেমেন্ট, approve, refund
- [x] Reseller prepaid wallet, wholesale দাম, invite করা গ্রাহক, ledger reconcile
- [x] Scratch card (১২ ডিজিট), card manager, PDF/CSV export, reset (ADR-0031, ADR-0032)
- [x] ইমেইল notification, in-app inbox

### Dashboard (`web/`)
- [x] একটা SPA, তিনটা area: `/app`, `/reseller`, `/admin`
- [x] বাংলা ও ইংরেজি; light, dark আর system theme; মোবাইল layout
- [x] OpenAPI থেকে typed API client; CI-তে drift check
- [x] Customer: overview আর usage chart, devices (config, QR), servers, plans, billing, notifications, account
- [x] Reseller: wallet, customers, cards
- [x] Admin: overview, users, roles, plans, pricing, subscriptions, nodes (setup, pool, probe), peers, payments, cards, resellers, audit
- [x] পারমিশন অনুযায়ী navigation
- [x] Public landing page

### Ops ও CI
- [x] Docker Compose: base, production, HA overlay (একই হোস্টে) (ADR-0027)
- [x] Nginx edge: TLS, CSP, rate limit
- [x] Prometheus alert, promtool unit test সহ; Grafana dashboard
- [x] Encrypted backup, PITR (ADR-0026), off-site S3 copy, restore drill
- [x] CI:
  - lint, golangci-lint, gitleaks, govulncheck;
  - test (race + integration), migrations, build;
  - docker (Trivy), e2e (Go + Playwright), web;
  - agent-e2e, backups, dast
- [x] Release workflow: image build, scan, push, attest; digest দিয়ে deploy (ADR-0024)
- [x] Load test harness (k6 + Go)
- [x] Claude Code setup: `CLAUDE.md`, skills, agents, rules

---

## ২. Dashboard উন্নতি (backend লাগবে না)

বিস্তারিত: `docs/dashboard/ux-assessment.md`।

- [x] **P1** মোবাইল drawer-কে Radix Dialog দিয়ে বানানো: focus trap, Escape, dialog role, বন্ধ হলে focus menu বোতামে ফেরে
- [x] **P1** Shell-এর `aria-label` ("Menu", "Close", "Loading") অনুবাদ করা
- [x] **P1** Desktop table row keyboard দিয়ে খোলা যায় এমন করা (row focusable, Enter/Space দিয়ে খোলে)
- [x] **P1** `DataTable`-এ:
  - loading skeleton;
  - `error` + `onRetry` prop, সব list পেজে লাগানো;
  - যেসব list পুরো লোড হয় সেখানে sorting (Nodes, Plans; ফোনে sort select)
- [x] **P1** Admin-এ **Sessions পেজ** (`/admin/sessions`, API `GET /admin/vpn-sessions`, permission `peers:read`)
- [x] **P2** Roles list-এ sorting (DataTable); `UsageChart`-এ skeleton আর `error`/`onRetry`
- [x] **P1** Card e2e (`web/e2e/cards.spec.ts`) CI-তে চালু: আগে admin-এর তথ্য না পেয়ে skip হতো; এখন আলাদা দুজন web admin পায় (একজন batch বানায়, অন্যজন approve করে) আর নিজের plan নিজে বানায়
- [x] **P1** বাগ: card manager-এর "Awaiting approval" filter `422` দিত (handler-এ `pending` বাদ পড়েছিল); ঠিক করা হয়েছে, integration test সহ
- [x] **P2** Admin list-এর filter URL search param-এ রাখা (`validateSearch`, `lib/search.ts`): Users, Nodes, Peers, Sessions, Subscriptions, Payments, Audit; Nodes-এ "Show decommissioned"
- [x] **P2** Overview-তে "Needs attention": অসুস্থ node আর review-এ থাকা payment, filter-করা list-এ link; duplicate node table বাদ
- [ ] **P2** "Needs attention"-এ failed peer: আগে `GET /admin/peers?status=failed` (index আর কত দিনের failed দেখাবে সেই সিদ্ধান্ত লাগবে)
- [x] **P2** `regionName` কে `lib/format.ts`-এ সরানো, টেস্ট সহ
- [x] **P3** বড় পেজ panel অনুযায়ী ভাগ করা: `cards/manager/`, `admin/user/`, `app/account/`
- [x] **P3** `NodeLoad` meter-এ শুধু রঙ নয়, আইকন আর "High load" লেখাতেও warning

## ৩. ব্যবসা ও আয়

- [ ] **P1** **আসল payment gateway**: নতুন ADR, `_FILE` secret, sandbox test। বাজার বাংলাদেশ হলে bKash, Nagad বা SSLCommerz।
- [ ] **P1** **Auto-renew** আর recurring payment
- [ ] **P1** **Plan upgrade/downgrade**, proration সহ
- [ ] **P2** Coupon, promo code, discount
- [ ] **P2** Subscription-এর ভবিষ্যৎ start date
- [ ] **P2** Invoice-এর PDF আর আইনি ফরম্যাট; tax
- [ ] **P2** Refund-এর সাথে subscription বন্ধ করার অপশন
- [ ] **P2** Reseller নিজে wallet top-up করবে (gateway হলে)
- [ ] **P2** Reseller নিজের retail দাম সেট করবে
- [ ] **P3** Reseller-এর credit বা postpaid account
- [x] **P2** Web dashboard থেকে লগ-ইন করা customer-এর scratch card redeem (`app/Plans.tsx`)
- [ ] **P3** Web-এ account ছাড়া card activate (এখন শুধু app-এ): সিদ্ধান্ত লাগবে
- [ ] **P3** কার্ড শুধু reseller "sold" মার্ক করার পর ব্যবহারযোগ্য হবে
- [ ] **P3** Reseller batch remove করলে wallet-এ স্বয়ংক্রিয় refund
- [ ] **P3** কার্ড PDF-এ বাংলা font (এখন Latin-1, বাংলা নাম বাদ পড়ে)
- [ ] **P3** কার্ডের সংখ্যা লাখ ছাড়ালে card stats-এর performance মাপা
- [x] **P1** Admin-এর কার্ডে পূর্ণ নিয়ন্ত্রণ (ADR-0041, migration 00042): superadmin/admin যেকোনো কার্ডের পুরো নম্বর দেখতে পারে (একটা করে, কারণসহ, audit ও ঘণ্টায় ২০টা), একটা কার্ড সাসপেন্ড/আবার সক্রিয় (চালু কার্ডের plan ও VPN-ও বন্ধ হয়), superadmin-এর batch অনুমোদন ছাড়াই চালু, কার্ড থেকে account-এ লিংক, Users-এ card account চিহ্নিত, `#42 1234` সার্চ
- [ ] **P2** Balance থাকলে user বা reseller নিজে batch বানাবে: "user" মানে কে, সেটা ঠিক করা বাকি
- [ ] **P3** Reseller নিজে একটা কার্ড সাসপেন্ড করতে পারবে কিনা: সিদ্ধান্ত লাগবে

## ৪. Admin, রিপোর্ট ও ops

- [ ] **P1** **Aggregate statistics endpoint** (API design + ADR); overview-এ সঠিক সংখ্যা
- [ ] **P2** আয়, subscription আর churn রিপোর্ট
- [ ] **P2** Fleet-wide usage রিপোর্ট; per-connection statistics endpoint
- [x] **P2** **Node decommission** (`POST /admin/nodes/{id}/decommission`, migration 00033): peer revoked, certificate আর token বাতিল, node row থাকে; dashboard-এ বোতাম
- [ ] **P3** `sessions.CloseForPeers` helper: `provisioning/retire.go` এখন `sessions.CloseForPeer`-এর SQL নিজে আবার লেখে
- [ ] **P2** Agent রিলিজ রোলআউট: কোন node কোন version চালাচ্ছে, ধাপে ধাপে আপগ্রেড
- [ ] **P2** Edge TLS certificate expiry-র বাইরের probe আর alert
- [ ] **P2** স্বয়ংক্রিয় deployment pipeline
- [ ] **P2** `release.yml` আর `dast.yml` প্রথমবার চালানো
- [ ] **P1** `main` branch protection চালু করা: org-কে GitHub Team plan-এ নেওয়া (বা repo public), তারপর `docs/development/main-branch-ruleset.json` import; দ্বিতীয় একজন reviewer যোগ করা (`docs/development/branch-protection.md`)
- [ ] **P2** Alert threshold production data দিয়ে ঠিক করা
- [ ] **P2** systemd backup timer আসল হোস্টে চালিয়ে দেখা
- [ ] **P3** Workflow আর compose-এ Docker image digest দিয়ে pin করা
- [ ] **P3** `usage_ledger` partition করা (বড় fleet-এর আগে)
- [ ] **P3** একাধিক `nodegw` replica পরীক্ষা
- [ ] **P3** একাধিক হোস্টে HA:
  - STONITH বা fencing;
  - স্বয়ংক্রিয় DB failover;
  - service আর DB-র মধ্যে TLS;
  - একাধিক nginx

## ৫. Notification

- [ ] **P1** **বাংলা ইমেইল টেমপ্লেট**, HTML আর plain text
- [ ] **P2** Push notification provider (যেমন FCM): মেয়াদ শেষ, bandwidth প্রায় শেষ
- [ ] **P2** Notification preference আর unsubscribe (নিরাপত্তা নোটিস ছাড়া)

## ৬. নিরাপত্তা

- [ ] **P1** বাইরের penetration test বা external review
- [x] **P2** Passkey/WebAuthn: সব অ্যাকাউন্টে, ওয়েবে (ADR-0043); Android অ্যাপে এখনও নেই
- [ ] **P2** Lockout-এ progressive delay বা CAPTCHA
- [x] **P2** `AUTH_TOTP_ENCRYPTION_KEY` rotation কমান্ড: `admin rotate-totp-key` (runbook `docs/operations/key-rotation.md`)
- [ ] **P2** Compose-এ `admin` সার্ভিসে TOTP key secret mount, যাতে rotation কমান্ড container থেকে চলে
- [x] **P2** Scratch card-এ fleet-wide failed-attempt limit (১৫ মিনিটে activate ২৫০, redeem ১০০০), metric আর alert সহ
- [ ] **P3** Card metric-এর জন্য Grafana panel
- [ ] **P2** ইমেইল ঠিকানা বদলানো, নতুন ঠিকানা ভেরিফাই করে
- [x] **P3** Reseller-এর API key (ADR-0052): server, dashboard পাতা আর ৬ ভাষার উদাহরণসহ docs
- [ ] **P3** Card account-এ ইমেইল যোগ করা আর ডিভাইস হারালে recovery
- [ ] **P3** কনটেইনার environment থেকে password সরানো (শুধু secret file)

## ৭. VPN ও network

- [ ] **P1** অফিসিয়াল Amnezia app (Android, iOS, Windows, macOS) দিয়ে পরীক্ষা
- [ ] **P2** প্রতি node-এ **স্থায়ী probe peer**: session reset ছাড়াই নিয়মিত traffic check
- [ ] **P2** আসল node-এ IPv6 egress (NAT66 বা routing), ICMPv6, IPv6 outer transport যাচাই
- [ ] **P2** পুরনো peer-দের জন্য IPv6 back-fill
- [ ] **P3** Live peer স্বয়ংক্রিয়ভাবে অন্য node বা engine-এ সরানো
- [ ] **P3** Connection response-এ একাধিক endpoint বা engine, client বেছে নেবে
- [ ] **P3** Client config pull-এর বদলে push (এখন polling)
- [x] **P3** Connect rate limit প্রতি device-এ (ঘণ্টায় ৬০), আর account-এ ঘণ্টায় ২৪০
- [ ] **P3** Node setup script আসল হোস্টে, আর RHEL ও Arch-এ পরীক্ষা
- [ ] **P3** 3x-ui ছাড়া সরাসরি `awg` engine (fallback, Agent repo-তে)

## ৮. টেস্ট ও কোডের মান

- [x] **P2** `billing`, `sessions`, `usage`, `retention` প্যাকেজে টেস্ট যোগ (একটা বাগ ধরা পড়ে ঠিক হয়েছে: invoice-এর বাংলা বর্ণনা UTF-8-এর মাঝখানে কাটা হতো)
  - `make test-integration`
  - `make cover`
- [x] **P2** `Makefile` আর `go.mod` (`ignore`)-এ `web/node_modules` বাদ
- [x] **P3** `vpn`, `billing`, `usage`, `reseller`, `notifications`, `payments`-এর পুরনো "NOT IMPLEMENTED" মন্তব্য ঠিক করা
- [x] **P3** `docs/security/security-checklist.md` আর `docs/development/testing-strategy.md`-এর "Phase 1" লেখা আপডেট
- [x] **P3** Root `README.md`-এর status অংশ phase table-এ সাজানো
- [ ] **P3** ইমেইল বদলানো আর payment-এর e2e টেস্ট (ফিচার আসার পর); passkey-র e2e আছে (`web/e2e/passkeys.spec.ts`)
