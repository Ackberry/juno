# Disposable Digital Identity

Working name TBD. This repository folder is `juno`.

A personal learning project: a privacy layer for unfamiliar checkouts. For each merchant, the app issues an email alias and a merchant-locked virtual card, with spend limits, freeze/revoke, and a dashboard plus a Chrome extension for checkout.

**This is a personal project, not a company product.** There is no LLC and no real card issuing program. Cards are issued in the **Lithic sandbox** (same API as production) so the architecture can be production-grade without moving real money. Status: **design phase**. Implementation has not started.

See [ARCHITECTURE.md](./ARCHITECTURE.md) for the system design, sequence diagrams, data model, ADRs, security model, and open questions.

## Features

- Per-merchant **identity** (active / frozen / revoked) that owns the alias and the card.
- Unique email alias per identity, forwarded to a real inbox, with reject-on-revoke and event logging for leak detection.
- Lithic sandbox virtual cards: merchant-locked, spend-limited, freezable. Many cards per identity, one active. **No PAN or CVV stored.**
- Authorization path: Lithic Authorization Rules as the baseline, plus a fail-closed Auth Stream Access responder for custom checks.
- Dashboard to manage identities, transactions (mirrored from Lithic), and an activity feed.
- Chrome Manifest V3 extension that shows card details in a Lithic-hosted Embedded Card UI iframe (PAN never touches the extension or our servers). Autofill is a stretch goal.

## Tech stack

| Layer | Choice |
| --- | --- |
| API | Go modular monolith (`identities`, `cards`, `email`, `events`/webhooks) |
| Database | PostgreSQL (one database) |
| ASA responder | Cloudflare Worker, TypeScript (reads rules from Workers KV, must not sleep) |
| Email | Cloudflare Email Routing on `mail.ackberry.dev` + Email Worker + Workers KV |
| Dashboard | Next.js / TypeScript (hosting TBD: Railway or Cloudflare Pages) |
| Auth (dashboard / API) | Cloudflare Access; origin verifies `Cf-Access-Jwt-Assertion` |
| Extension | Chrome Manifest V3 |
| Cards | Lithic sandbox + Embedded Card UI |
| Deploy | Railway Hobby for Go API + Postgres; Cloudflare Workers for ASA and email |
| Logs | Go `log/slog` JSON, correlation IDs across Worker → outbox → events → dashboard |
| Later | Sentry, then metrics from the `events` table (Worker latency, decline rate, timeouts), uptime ping |
| Secrets | Runtime env (Railway variables in practice); local `.env` gitignored; `gitleaks` pre-commit |

The author is a Go developer using this project to get stronger at TypeScript (Workers, dashboard, extension).

## Proposed repo layout

```
/api              Go modular monolith
/workers/asa      Cloudflare Worker — Lithic ASA
/workers/email    Cloudflare Email Worker
/web              Next.js dashboard
/extension        Chrome MV3 extension
/migrations       PostgreSQL migrations
```

This repository currently holds the design docs, `.gitignore`, and `.env.example` only.

## Local development (outline)

Implementation is not started. When it is:

1. Copy `.env.example` to `.env` and fill in **Lithic sandbox** keys only. Never put production Lithic credentials in this project.
2. Run PostgreSQL locally (or a Railway dev database) and set `DATABASE_URL`.
3. Apply migrations from `/migrations`.
4. Run the Go API from `/api`.
5. Use `wrangler dev` (or equivalent) for `/workers/asa` and `/workers/email`, pointed at a dev KV namespace.
6. Dashboard and extension come later; Access can be bypassed or stubbed for local API work, but the ASA route should still be HMAC-checked.
7. Confirm `gitleaks` is installed as a pre-commit hook before adding any real keys to `.env`.

`.env` is gitignored. `.env.example` lists variable names only.

## Status

Design phase. Next step after this documentation is creating the GitHub repo workflow and starting the Go module + Worker skeletons against the Lithic sandbox.
