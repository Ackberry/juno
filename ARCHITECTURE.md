# Architecture

Personal learning project: a disposable digital identity layer for unfamiliar checkouts. Each merchant gets an email alias and a merchant-locked Lithic virtual card, managed from a dashboard and a browser extension.

This is **not** a production financial product. There is no LLC, no real card program, and no compliance posture. The card issuer is the **Lithic sandbox**. The sandbox uses the same API surface as production, which is why the design is written as if it were production-grade: the goal is to learn, and to have an interview-worthy system to talk through.

Project name is TBD. The working folder and this repo are called `juno`.

## Overview

A **modular monolith** in Go owns identities, cards, email aliases, and the event log, backed by a single PostgreSQL database. The one path that cannot tolerate a cold start or a slow request is split out: Lithic **Auth Stream Access (ASA)** is answered by a Cloudflare Worker that must decide in well under Lithic's 6 second timeout (Lithic recommends responding in under 3 seconds). A no-response or unreachable endpoint is a decline (`CUSTOMER_ASA_TIMEOUT`). The design is **fail-closed**.

Email aliases live on `mail.ackberry.dev` via Cloudflare Email Routing. A catch-all Email Worker reads alias status from Workers KV (the Go service writes KV on every alias change) and either forwards or rejects the message.

The dashboard sits behind **Cloudflare Access**. The Go origin is only reachable through Cloudflare. The ASA route is excluded from Access and authenticated with Lithic's HMAC signatures instead.

The Chrome Manifest V3 extension never sees a PAN. The backend mints a short-lived Lithic Embedded Card UI session for the card bound to the current site's identity; the extension renders Lithic's hosted iframe.

```mermaid
flowchart TB
  subgraph Clients
    Ext[Chrome MV3 extension]
    Dash[Next.js dashboard]
  end

  subgraph Cloudflare
    Access[Cloudflare Access]
    Routing[Email Routing<br/>mail.ackberry.dev]
    EmailW[Email Worker]
    ASAW[ASA Worker]
    KV[(Workers KV<br/>alias status + card rules)]
  end

  subgraph Railway["Railway Hobby"]
    API[Go modular monolith<br/>identities · cards · email · events]
    PG[(PostgreSQL)]
  end

  Lithic[Lithic sandbox]
  Inbox[User mailbox]

  Dash --> Access --> API
  Ext -->|"mint embed session"| Access
  Access --> API
  Ext -->|"Lithic-hosted iframe"| Lithic
  API --> PG
  API -->|"write on alias / card change"| KV
  Lithic -->|"ASA request, HMAC"| ASAW
  ASAW -->|"read rules"| KV
  ASAW -->|"decision &lt; 3s target"| Lithic
  ASAW -->|"async record"| API
  Lithic -->|"webhooks"| API
  Routing --> EmailW
  EmailW --> KV
  EmailW -->|"forward or reject"| Inbox
  EmailW -->|"events"| API
```

Frontend hosting (Railway vs Cloudflare Pages) is TBD. See [Open questions](#open-questions--todos).

## Sequence: card authorization

Baseline guards run **on Lithic before ASA**: Authorization Rules, merchant-locked cards, and spend limits. ASA is only for custom checks the built-in rules cannot express. The Worker hot path is: verify signature, read rules from KV, decide. Persistence is asynchronous so a database hiccup cannot eat the timeout budget.

Facts below are from [Lithic's Auth Stream Access docs](https://docs.lithic.com/docs/auth-stream-access-asa):

- No response within 6 seconds, or an unreachable responder, is a decline with `CUSTOMER_ASA_TIMEOUT`. Lithic recommends responding in under 3 seconds.
- Lithic retries immediately on network errors and 5xx, so duplicates are possible. Decisions must be **idempotent on the request token**.
- HMAC signature headers (`webhook-id`, `webhook-timestamp`, `webhook-signature`) are **off by default**. Enable them by retrieving the ASA HMAC secret via the API. The secret is rotatable.
- Sandbox includes simulation endpoints. Sandbox **write rate is 1 rps**.

```mermaid
sequenceDiagram
  participant M as Merchant
  participant L as Lithic sandbox
  participant W as ASA Worker
  participant KV as Workers KV
  participant Q as Queue / outbox
  participant API as Go API
  participant DB as Postgres

  M->>L: Authorization request
  L->>L: Authorization Rules + merchant lock + spend limit
  alt Baseline guard declines
    L-->>M: Decline
  else Baseline guard passes
    L->>W: ASA request (signed once HMAC is enabled)
    W->>W: Verify HMAC (webhook-id, timestamp, signature)
    W->>KV: Read cached card rules
    W->>W: Decide allow or decline
    W-->>L: Response (target under 3s, hard limit 6s)
    L-->>M: Approval or decline
    W->>Q: Enqueue decision (async, keyed by request token)
    Q->>API: Consume
    API->>DB: Upsert transaction + append event (idempotent)
  end
  Note over L,W: Unreachable or no response in 6s = CUSTOMER_ASA_TIMEOUT decline
  Note over L,W: 5xx or network error: Lithic retries immediately; Worker is idempotent by request token
```

## Sequence: incoming email

```mermaid
sequenceDiagram
  participant S as Sender
  participant CF as Cloudflare Email Routing
  participant EW as Email Worker
  participant KV as Workers KV
  participant Inbox as User mailbox
  participant API as Go API
  participant DB as Postgres

  S->>CF: Message to alias@mail.ackberry.dev
  CF->>EW: Catch-all delivers to Email Worker
  EW->>KV: Lookup alias status
  alt Alias is active
    EW->>EW: Tag merchant, inspect for leaks
    EW->>Inbox: Forward to configured target
    EW->>API: Log event (correlation ID)
    API->>DB: Append event
  else Frozen, revoked, or unknown
    EW->>CF: Reject
    EW->>API: Log event (probe / possible leak)
    API->>DB: Append event
  end
```

## Data model

The aggregate root is an **identity**: one merchant, one forwarding story, one active card, a freeze/revoke switch, and a risk score. Cards and aliases hang off that identity. Transactions are a projection of Lithic events, not a source of truth we invent. The `events` table is an append-only audit log and the dashboard activity feed.

```mermaid
erDiagram
  identities ||--o{ aliases : has
  identities ||--o{ cards : has
  identities ||--o{ events : "audit / feed"
  identities ||--o{ transactions : "via cards"
  cards ||--o{ transactions : has

  identities {
    uuid id PK
    text merchant_name
    text merchant_domain
    text status
    int risk_score
    timestamptz created_at
    timestamptz updated_at
  }

  aliases {
    uuid id PK
    uuid identity_id FK
    text address UK
    text forward_target
    text status
    timestamptz created_at
  }

  cards {
    uuid id PK
    uuid identity_id FK
    text lithic_card_token UK
    char last4
    int spend_limit_cents
    text state
    boolean is_active
    timestamptz created_at
    timestamptz closed_at
  }

  transactions {
    uuid id PK
    uuid card_id FK
    uuid identity_id FK
    text lithic_event_token UK
    int amount_cents
    text merchant
    text result
    text detailed_result
    timestamptz occurred_at
    timestamptz created_at
  }

  events {
    bigint id PK
    uuid identity_id FK
    text type
    jsonb payload
    text correlation_id
    text lithic_event_token
    timestamptz created_at
  }
```

### Table notes

| Table | Notes |
| --- | --- |
| `identities` | `status` is `active`, `frozen`, or `revoked`. `merchant_domain` is what the extension uses to bind the current site. `risk_score` is a placeholder for later merchant-risk work; it is not a live scoring system in this phase. |
| `aliases` | Unique `address` on `mail.ackberry.dev`. `status` is kept in Postgres and mirrored to Workers KV on every change so the Email Worker can decide without hitting the API. |
| `cards` | Many cards per identity (reissue, rotate, close), **at most one `is_active`**. Store `lithic_card_token`, `last4`, spend limit, and Lithic `state`. **Never store PAN or CVV.** Enforce the one-active-card rule in the same transaction that activates a new card. |
| `transactions` | Mirrored from Lithic events (ASA decisions and later webhooks: captures, refunds, voids). Unique on `lithic_event_token` for idempotency. Persist Lithic `detailed_result` codes, including `CUSTOMER_ASA_TIMEOUT`. |
| `events` | Append-only. No updates, no deletes. This is the audit log and the activity feed. Include a `correlation_id` that travels Worker → queue/outbox → this row → dashboard. Optional `lithic_event_token` when the event originated at Lithic. |

Cache documents in Workers KV (not shown in the ER diagram) are derived from `aliases` and `cards`. They are not a second source of truth; the Go service writes them when those rows change.

---

## ADR 1 — Modular monolith in Go, ASA responder split out

**Decision.** One Go service, internally modular (`identities`, `cards`, `email`, `events`/webhooks), one Postgres. The latency-critical authorization path is a separate Cloudflare Worker.

**Why.** A solo learning project does not need a mesh of services or a second database. Modules keep the domain language visible in the repo. The exception is ASA: Lithic declines if we miss a 6 second window, Railway processes can restart or stall, and a Worker that never sleeps is the conservative place to put that endpoint.

**Alternatives considered.**

- Pure monolith, ASA handled in the Go API: simpler ops, but the fail-closed timeout is then coupled to the API's deploy and runtime behavior.
- Microservices per module: cleaner network boundaries, much more operational work for one person, no benefit until there is real load.
- Everything on Cloudflare Workers: possible, but the transactional data model and long-lived Postgres access fit Go better, and the author is a Go developer.

**Trade-offs.** Module boundaries are enforced by package discipline, not by the network. The Worker/API split introduces a contract (KV schema, enqueue payload, correlation IDs) that must stay in sync. The Worker is TypeScript, which is intentional practice, not an accident.

**Interview talking point.** Start with a modular monolith; extract only the path whose latency and availability requirements the monolith cannot honestly meet. Here that path is a fail-closed authorization webhook with a hard 6 second timeout.

## ADR 2 — Identity-centric data model

**Decision.** The identity (merchant name/domain, status, risk score) is the aggregate root. Aliases, cards, transactions, and events hang off it. Many cards per identity, one active. No PAN/CVV in our database. Transactions are idempotent on the Lithic event token.

**Why.** The product action is "open, freeze, or revoke *this merchant relationship*," not "edit a card" or "edit an inbox rule" in isolation. Grouping email and card under one identity makes freeze/revoke a single, auditable operation and gives the extension a stable key (merchant domain) to bind to.

**Alternatives considered.**

- Card-centric: natural if we were only a card proxy, but then alias lifecycle and merchant freeze become cross-cutting afterthoughts.
- Email-centric: same problem in the other direction.
- Separate "email product" and "card product" schemas: more flexibility, weaker invariant that each merchant has exactly one living identity.

**Trade-offs.** Reissuing a card (close the old one, activate a new Lithic token) is a first-class flow, not a row update, which is more code and a better audit trail. KV mirrors can lag Postgres by a short window; revoke/freeze must treat that window as a failure mode (see below).

**Interview talking point.** Pick an aggregate root that matches the user action. Here the action is managing a merchant identity, so cards and aliases are entities inside that boundary, not peers.

## ADR 3 — Layered authorization, fail-closed ASA

**Decision.** Lithic Authorization Rules + merchant-locked cards + spend limits are the baseline and run on Lithic *before* ASA. Custom checks go through an ASA Worker. The Worker verifies HMAC, reads rules from KV, and responds immediately; it records the decision asynchronously via a queue/outbox. Fail-closed: if we cannot decide in time, Lithic declines. HMAC is enabled (it is off by default) and the secret is rotatable. All ASA handling is idempotent on the request token.

**Why.** Built-in Lithic controls are the cheapest correct layer and shrink the blast radius even if the Worker is wrong or down. ASA exists for checks we want to own (identity frozen in our model, extra risk rules, etc.). Async persistence keeps the hot path off Postgres. Idempotency is required because Lithic retries on 5xx and network errors.

**Alternatives considered.**

- Rules only, no ASA: fewer moving parts, but we cannot enforce our own identity status or custom checks at authorization time.
- ASA only, no Lithic rules: we re-implement merchant lock and spend limits, and a Worker bug becomes a spend bug.
- Go API as the ASA endpoint: one language, worse isolation from deploys and runtime stalls.

**Trade-offs.** Two layers to reason about and to test (sandbox simulations, 1 rps write cap). KV is eventually consistent with Postgres, so a just-frozen identity might still authorize until the KV write lands — mitigate by writing KV in the same application flow as the status change, and by also encoding freeze/revoke in Lithic card state when we can. A queue outage delays the activity feed; it must not delay the ASA response.

**Interview talking point.** Defense in depth for authorizations: let the issuer enforce the mechanical limits, keep custom policy in a tiny hot path, make that path fail-closed and idempotent, and never let persistence share the timeout budget.

## ADR 4 — Email aliases via Cloudflare Email Routing and an Email Worker

**Decision.** Domain `mail.ackberry.dev`, Cloudflare Email Routing, catch-all to an Email Worker. The Worker reads alias status from Workers KV (written by the Go service on alias change), forwards or rejects, tags the merchant, and logs events for leak detection (mail to a revoked alias, unexpected patterns, and similar).

**Why.** It keeps inbound email off our servers, has a low operational cost, and gives us a programmable allow/deny hook in the same KV system the ASA Worker already uses.

**Alternatives considered.**

- Addy.io or another alias provider: less to build, less control over leak-detection logging and merchant tagging.
- Self-hosted MTA: full control, far more ops and abuse surface than this project needs.
- Forward-only Cloudflare routing with no Worker: no status-aware reject, no event log.

**Trade-offs.** Forwarding correctness depends on KV freshness. Worker and Email Routing platform limits are not verified yet (see TODOs). Bounce/reject behavior for revoked aliases needs a careful test so we do not create a directory oracle for attackers.

**Interview talking point.** Treat email aliases as a policy decision at the edge, with the authoritative state in Postgres and a cache at the Worker, and log the rejects — a revoked alias that still receives mail is a leak signal.

## ADR 5 — Dashboard auth with Cloudflare Access; secrets never in the repo

**Decision.** Cloudflare Access in front of the dashboard and API (zero trust). The Go service verifies the `Cf-Access-Jwt-Assertion` JWT. The origin is only reachable via Cloudflare. The ASA route is excluded from Access and protected by Lithic HMAC instead. Platform secrets are injected at runtime (Railway variables in practice). Local `.env` is gitignored and holds sandbox keys only. `gitleaks` runs as a pre-commit hook.

**Why.** This is a personal project with one operator. Access is a strong, low-code control plane for that shape: no password table, no session store, and the origin is not on the public internet. ASA cannot sit behind Access because Lithic must call it directly.

**Alternatives considered.**

- Auth.js / Clerk / a hand-rolled session: more app code, useful later if this became a multi-user product, unnecessary now.
- Mutual TLS or a shared static secret on every route: weaker than Access for the dashboard, and a static secret is a poor fit for a browser app.
- Exposing the Railway origin and relying on app auth alone: one missed bind and the API is on the internet.

**Trade-offs.** Access is a poor preview of consumer multi-tenant auth; that is acceptable while the only user is the operator. JWT verification, audience checks, and clock skew have to be done carefully in Go. Misconfiguring Access so it also wraps `/asa` would make every authorization time out and decline.

**Interview talking point.** Protect human routes with an identity-aware proxy; protect machine callbacks with the vendor's request signatures; keep the origin off the public internet; never commit secrets.

## ADR 6 — Extension shows Lithic Embedded Card UI, never the PAN

**Decision.** Option C: the backend mints a short-lived Lithic Embedded Card UI session for the active card bound to the current site's identity. The extension displays the Lithic-hosted iframe. PAN and CVV never touch the extension or our backend. The Lithic API key never ships to any client. Merchant locking limits blast radius if a number is still copied by the user. Stretch goal: direct autofill with a scoped, short-lived, Access-gated token that is never stored or logged — not in the first version.

**Why.** Displaying a card number is the highest-risk moment in the app. Lithic's embed keeps PAN in their PCI scope. Merchant lock means a leaked number for merchant A should not spend at merchant B.

**Alternatives considered.**

- Backend returns PAN to the extension: our API and the extension both handle PAN, which this project explicitly refuses to do.
- Put a Lithic API key in the extension and fetch card details there: a packaged key is a key that will leak.
- Autofill-first (the stretch design) as v1: better checkout UX, but it moves PAN through extension code and needs a careful scope and logging review before it is even a sandbox experiment.

**Trade-offs.** An iframe is clumsier than native autofill. Some checkout pages will still want a paste. The stretch path is documented so the design does not pretend UX is solved, but it is gated on not becoming a PAN processor.

**Interview talking point.** Reduce PCI and leak scope by never taking possession of the PAN, and assume the user might still copy it — so merchant lock is the remaining control.

## ADR 7 — Railway Hobby for the API and Postgres; Workers for edge paths

**Decision.** Deploy the Go API and PostgreSQL on Railway Hobby. Deploy the ASA responder (and the Email Worker) on Cloudflare Workers in TypeScript; the ASA Worker reads card rules from KV and is not a process that sleeps. Frontend is Next.js/TypeScript; host on Railway or Cloudflare Pages (TBD). Observability is staged: (1) Go `log/slog` JSON structured logs with a correlation ID from Worker → outbox → `events` → dashboard, and store Lithic `detailed_result` codes; (2) Sentry; (3) key metrics (Worker latency, decline rate, timeouts) derived from the `events` table; (4) an uptime ping.

**Why.** Hobby-tier cost matches a personal sandbox project. Workers are the right runtime for a fail-closed, always-on webhook and for Email Routing. Structured logs come first because they are how you debug a distributed path; vendors and metric derived from events come after the event log is trustworthy.

**Alternatives considered.**

- Cloud Run / Fly.io for the API: also reasonable; Railway is the chosen default, not a claim that it is uniquely correct.
- ASA on the same Railway service: rejected in ADR 1.
- Metrics and Sentry from day one, before an event log: easy to have dashboards that do not match reality.

**Trade-offs.** Hobby plans have limits (sleep behavior, quotas, and regions should be confirmed at deploy time — not asserted here). A TypeScript Worker plus a Go API is two toolchains. Frontend hosting is still open, so CORS, Access application domains, and deploy previews are not finalized.

**Interview talking point.** Put always-on, latency-bound callbacks on a platform that does not sleep; keep the transactional system on a normal service and database; grow observability from a correlated event log, not from a pile of vendors.

---

## Security model

What never leaves where:

| Secret or datum | Allowed in | Never in |
| --- | --- | --- |
| Full PAN / CVV | Lithic (including the hosted Embedded Card UI iframe, in the user's browser talking to Lithic) | Go API, Postgres, logs, Workers, KV, the extension, `.env`, git |
| Lithic API key | Railway runtime env, local gitignored `.env` (sandbox keys only) | Clients, extension, frontend bundle, Workers that do not need it, git |
| ASA HMAC secret | ASA Worker secrets, optionally the Go service if it rotates the secret | Clients, logs, git |
| Cloudflare Access / API tokens | Runtime env / Workers secrets | Git, client bundles |
| Card `last4`, Lithic card token, spend limit, state | Postgres, dashboard, extension (non-sensitive metadata) | — |
| User's real mailbox | Postgres, Email Worker (forward target), KV as needed to forward | Public responses, client logs |
| `Cf-Access-Jwt-Assertion` | Verified on the origin, then discarded | Logs (do not print the raw assertion) |

Additional rules:

- Origin is not public; Cloudflare is the only path in, except the ASA URL Lithic calls.
- ASA is HMAC-authenticated, not Access-authenticated.
- `.env` is gitignored. `.env.example` has names only. `gitleaks` is a pre-commit hook.
- Autofill stretch, if ever built, uses a scoped short-lived token, is Access-gated, and is never stored or logged.

## Failure modes

| Failure | What the user / network sees | How we handle it |
| --- | --- | --- |
| ASA Worker down, or no response in 6s | Authorization declines (`CUSTOMER_ASA_TIMEOUT`) | Fail-closed, by Lithic. Uptime of this Worker matters more than the API. Alert on timeout codes in `events` once recording is healthy. |
| ASA Worker returns 5xx or a network error | Lithic retries immediately; merchant may see a short delay then approve or decline | Idempotent on request token so a retried request cannot double-spend or double-log conflicting decisions. |
| HMAC missing or invalid | Decline (treat as unauthenticated) | HMAC is enabled in this design even though Lithic leaves it off by default. Reject unsigned requests. |
| KV miss or stale rules (just frozen/revoked, KV not updated yet) | Possible authorize-after-revoke window, or decline if we fail-closed on missing rules | Write KV in the alias/card mutation path; prefer fail-closed on missing rules; also pause/close the Lithic card when freezing or revoking an identity. |
| Queue / outbox lag or loss | Auth still correct; dashboard activity is late or a row is missing | ASA response does not wait on persistence. Reconcile later from Lithic webhooks / API. Idempotent upserts on `lithic_event_token`. |
| Go API or Postgres down | Dashboard and mutations fail; in-flight ASA can still decide from KV; email can still forward/reject from KV | Degraded but not a blanket spend-open failure. Repair and catch up from Lithic + event retries. |
| Access misconfigured to wrap the ASA route | Every authorization times out and declines | Keep ASA as an explicit Access bypass; test after any Access change. |
| Email Worker down or Routing failure | Mail is delayed or not forwarded; we do not silently spend | Prefer visible failure over a black hole. Limits of Email Workers are still a TODO. |
| Alias revoked in Postgres, still `active` in KV | Mail may forward when it should reject (leak window) | Same KV-write discipline as card rules; log forwards of unexpected aliases as leak-detection events. |
| Lithic sandbox write rate (1 rps) exceeded | Sandbox writes rejected or throttled during dev / tests | Serialize sandbox mutations; do not load-test the sandbox (Lithic also has a sandbox fair-use policy). |
| Secret leaked in a commit or client bundle | Sandbox program at risk | `gitleaks`, gitignore, rotate Lithic keys and HMAC secrets, treat any client-shipped key as an incident even in sandbox. |

## Open questions / TODOs

- Verify **Cloudflare Email Worker** and **Workers free-tier** limits (CPU time, message size, daily requests, KV limits) before relying on the catch-all design.
- Confirm **Lithic sandbox Embedded Card UI** behavior: session minting, iframe origin, and any sandbox-specific restrictions.
- Choose **frontend hosting**: Railway vs Cloudflare Pages (CORS, Access application domains, preview deploys).
- Specify the async record path: Cloudflare Queues vs an ingest endpoint on the Go API with its own transactional outbox.
- Confirm Railway Hobby runtime behavior (sleep, outbound access, Postgres backup) at deploy time.
- Design leak-detection heuristics beyond "mail arrived for a revoked alias," and avoid turning rejects into an alias-enumeration oracle.
- Stretch only: scoped autofill token, and whether that can be done without the extension handling PAN.
