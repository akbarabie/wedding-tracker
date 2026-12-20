# Wedding Tracker

A production-oriented, multi-tenant wedding-planning app that turns scattered spreadsheets and chat threads into a single source of truth for budget, vendors, guests, timeline, documents, and AI-scanned receipts — built as a Next.js + Supabase front end with a Go worker service that reads receipt photos via multiple LLM providers.

## What it does

| Module | What it actually does |
|---|---|
| **Dashboard** | One summary screen: remaining budget (total + per category, with over-budget warnings), checklist progress %, confirmed vs. invited guests, wedding-administration completeness (CPP/CPW), seserahan items, and tasks/payments due in the 7-day window. Six independent data sources are fetched in parallel with `Promise.all`. |
| **Budget** | Custom categories with a planned value per category; committed vs. paid vs. remaining is computed live. Categories are split into "resepsi" (reception) and "di luar resepsi" (outside the reception budget, e.g. rings, seserahan, mahar). |
| **Vendor & venue** | Candidate vendors with name, category, location, contact, survey notes, status (surveyed / contacted / negotiating / deal / rejected), pricing model (per-pax, package, per-unit, with tax and minimum/maximum units), and side-by-side comparison (`/vendor/bandingkan`). Status is locked as "deal" once payments exist, enforced at the DB level. Add-on costs track separately per vendor. |
| **Expenses (pengeluaran)** | Every expense links to a vendor, carries a payment status (DP / installment / settled) and an installment (`payments`) history. Filtering by category/vendor/date range, and CSV export (`GET /api/expenses`) honoring the same filters. |
| **Nota (AI receipts)** | Upload a receipt photo from camera or file (JPG, PNG, WEBP, HEIC, PDF). The file is downsized and stripped of location metadata **client-side** (`heic-to` converts HEIC→JPEG, `pdfjs-dist` renders the first ≤3 PDF pages to image). The Go worker extracts shop name, date, total, and a category guess via AI, saving the result as a **draft** expense the user must review and confirm before it counts. |
| **Timeline & checklist** | Tasks grouped into countdown-based phases (each phase's label and window is computed from the number of days to the wedding day), per-task deadline, done flag, and one-click templates. Tracks overall progress % and surfaces due/overdue tasks. |
| **Guests (tamu)** | Guest list with category (family/friend/colleague + sub-categories), RSVP status (unconfirmed / attending / not attending / unsure), per-status counts, and a catering estimate that distinguishes confirmed ("pasti") vs. probable ("mungkin") vs. maximum ("maksimal") headcount. |
| **Administrasi nikah** | Checklist of wedding-administration documents (CPP / CPW) with per-side and overall progress %, notes, and a built-in template of 21 common KUA documents. |
| **Seserahan** | Track seserahan items with status, per-item totals, and an overall estimate + template starting point. |
| **Auth & multi-tenancy** | Email + password via Supabase Auth with email confirmation, password reset, rate-limit messaging, and Cloudflare Turnstile on every auth form (fail-closed verification). Data isolation is enforced by **Postgres Row-Level Security** policies — not just app code — with a two-member-per-wedding workspace model (owner + invited member). |
| **Go worker service** | Separate service (standard library only) that claims a receipt atomically (`menunggu` → `diproses`), downloads the file from Supabase Storage, detects the file type from **magic bytes** (not extension/Content-Type), and runs it through a **multi-provider LLM chain**. See "Worker design" below. |

## Tech stack

**Frontend / web (`web/`)**
- Next.js 16 (App Router) with **React Server Components, Server Actions, and Route Handlers**
- React 19 + **TypeScript 5**
- **Tailwind CSS v4**
- **Zod v4** for all form/filter input validation before any DB write (17 validation modules)
- Supabase (Postgres + RLS, Auth, Storage) via `@supabase/ssr` and `@supabase/supabase-js`
- Cloudflare **Turnstile** (bot protection on auth forms)
- `heic-to` and `pdfjs-dist` for the client-side receipt image pipeline

**Worker (`worker/`)**
- **Go 1.22**, standard library only (no third-party runtime dependencies)
- `net/http` server with token auth, request logging, panic recovery, and body-size limits (`log/slog` for structured logs)
- Supabase REST + Storage client written from scratch (redirect-guarded, path-validated, response-size-limited)

**AI providers** (receipt OCR): Google **Gemini** (native `generateContent` API, reads PDF/HEIC), **Groq**, and **OpenRouter** (OpenAI-compatible `chat/completions`).

**Database (`supabase/`)**: 20 versioned SQL migrations covering the full schema, RLS policies, and atomic functions (`create_wedding`, `accept_wedding_invitation`, `hapus_vendor`, daily usage quotas) plus a local `config.toml` for the Supabase CLI.

## How to run

### 1. Database (Supabase)

```bash
# from the repo root
npm install            # provides the supabase CLI (devDependency)
supabase start         # boots a local Postgres + Auth + Storage stack
supabase db push       # applies the migrations in supabase/migrations/
```

`supabase/config.toml` already points at the local stack.

### 2. Web app (`web/`)

```bash
cd web
npm install
cp .env.example .env.local   # fill in Supabase URL + publishable key, Turnstile keys, worker URL
npm run dev                  # http://localhost:3000
```

Environment variables are documented in `.env.example` (Supabase URL/publishable key, secret key **only** for server-side use, Turnstile site/secret keys, SMTP password, `WORKER_URL` and `WORKER_TOKEN`). Production build: `npm run build && npm start`, lint with `npm run lint`.

### 3. Go worker (`worker/`)

```bash
cd worker
cp .env.example .env          # Supabase URL + secret key, WORKER_TOKEN, AI provider keys
go run ./cmd/worker           # listens on :8080
```

Health check and auth smoke test:

```bash
curl -i http://localhost:8080/healthz                           # 200, no token
curl -i -X POST http://localhost:8080/worker/check-reminders    # 401, no token
curl -i -X POST -H "Authorization: Bearer $WORKER_TOKEN" \
  http://localhost:8080/worker/check-reminders                  # 501 until handler implemented
```

Tests (race-enabled, coverage):

```bash
cd worker && go test -race -count=1 -cover ./... && go vet ./...
```

Before uploading receipts, verify each AI key/model actually works against a real provider using your own receipt image:

```bash
cd worker && go run ./cmd/llmcek -berkas ~/nota-uji.jpg -tiap-penyedia
```

## Project structure

```
wedding-tracker/
├── web/                     # Next.js 16 front end (App Router)
│   ├── app/
│   │   ├── (auth)/          # signup, login, password reset, email-confirm link
│   │   ├── (app)/           # dashboard, budget, vendor, pengeluaran, nota,
│   │   │                    #   timeline, tamu, administrasi, seserahan, pengaturan
│   │   ├── api/             # receipts/upload, expenses CSV export
│   │   └── auth/            # /auth/konfirmasi route handler
│   ├── lib/                 # per-module query/calculation/validation + supabase clients
│   ├── components/          # shared form fields, progress bars, badges
│   ├── proxy.ts             # middleware: session refresh + route protection (401 for APIs)
│   └── package.json
├── worker/                  # Go service (standard library only)
│   ├── cmd/worker/          # entrypoint: config, server, graceful shutdown
│   ├── cmd/llmcek/          # local CLI to test AI keys/models
│   └── internal/
│       ├── server/          # routes, token auth, logging, panic recovery, size limits
│       ├── konfigurasi/     # env parsing/validation, secret wrapper (no key leakage in logs)
│       ├── supabase/        # hand-rolled REST + Storage client
│       ├── nota/            # atomic claim → download → detect → extract → validate → draft
│       └── llm/             # provider adapters (Gemini/Groq/OpenRouter) + failover chain
├── supabase/
│   ├── config.toml          # local Supabase stack
│   └── migrations/          # 20 SQL migrations: schema, RLS, triggers, atomic functions
├── docs/                    # PRD, notes, assets
└── package.json             # root: supabase CLI devDependency
```

## Worker design (receipt pipeline)

`POST /worker/process-receipt` accepts only `{"receipt_id": "<uuid>"}` — the wedding id and file path are always read server-side from the database, never trusted from the caller.

1. **Atomic claim** — `UPDATE … WHERE status_proses = 'menunggu'` flips the receipt to `diproses`, so double triggers (the Next.js caller and any sweeper) can never process the same receipt twice.
2. **Path check** — must match `<wedding_id>/<file_id>.<ext>` and start with the owning wedding's id, preventing cross-tenant reads/deletes through the service-role key.
3. **Type sniffing** — the file type is detected from **magic bytes** (an AVIF file is deliberately *not* accepted as HEIC).
4. **LLM chain** — providers are tried in order with per-provider capability checks (only Gemini reads PDF/HEIC), **circuit breaking** on 429 (honoring `Retry-After` or exponential backoff from 30s up to 1h), and an in-memory daily quota (`LLM_BATAS_HARIAN`). Each attempt is time-boxed to half the remaining budget so a hung provider can't starve the fallbacks.
5. **Strict validation** — the model's output is untrusted input: `adalah_nota` must be a boolean, the total must be an integer > 0 and < 10 billion, and a "not a receipt" answer that still contains a shop name and total is rejected as inconsistent. Doubt is resolved by asking another provider, never by deleting user data.
6. **Outcome** — a valid receipt becomes a draft expense (with the receipt's date when plausible, else today in WIB); non-receipts are deleted with a user notification; exhausted quota / outages return the receipt to `menunggu` for retry. Processing is not cancelled when the caller disconnects, and logs contain only the receipt id and outcome — never the shop name, amount, or the model's reasoning.

The reminder pathway is scaffolded: the `reminders` table, due-date logic, and the `/worker/check-reminders` endpoint exist, but the handler itself is not yet implemented (it returns 501). Per the PRD, reminders are meant to be triggered by an external cron (e.g. scheduled GitHub Actions) rather than an in-process scheduler, because a free-tier Render instance sleeps when idle.

## Screenshots

<!-- TODO: add screenshots of the dashboard, budget, vendor comparison, and AI receipt flow here -->