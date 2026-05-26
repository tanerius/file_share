# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What this is

A self-hosted admin panel for generating tokenized download links to files that already exist on the server's disk. Files are never uploaded or copied — a link is just a token row pointing at an absolute path. See `README.md` for user-facing docs, configuration env vars, and the hardening checklist.

## Commands

```bash
# Build (CGO must stay disabled — the SQLite driver is pure Go)
CGO_ENABLED=0 go build -o file_share .

# Run natively (ADMIN_USER and ADMIN_PASSWORD are mandatory or main() exits)
ADMIN_USER=admin ADMIN_PASSWORD=change-me ./file_share

# Docker
docker compose up -d --build

go vet ./...
gofmt -l .          # list unformatted files
```

There are no tests in this repo. Requires Go 1.26+.

## Architecture

Effectively the whole program is `main.go` (~400 lines) plus two embedded HTML templates in `templates/` (`//go:embed templates/*.html`). Key design points that span the file:

- **Two HTTP servers, two ports, one process.** `main()` starts the admin mux (`ADMIN_ADDR`, default `:8080`) in a goroutine and the public download mux (`PUBLIC_ADDR`, default `:8081`) on the main goroutine. They share the same `*App` but expose disjoint route sets so admin and public traffic can be firewalled independently. The admin surface is meant to be bound to localhost/VPN; the public surface (`GET /d/{token}`) is the only thing the internet should reach.

- **Generated links must always use the public base URL, never the admin host.** `publicBaseURLFor()` returns `PUBLIC_BASE_URL` if set, otherwise derives `http://<admin-request-host>:<public-port>`. Preserve this when touching link rendering — leaking the admin host in a shared link defeats the firewalling model.

- **Auth.** In-memory `SessionStore` (map of session ID → expiry, 8h sliding TTL, mutex-guarded) — sessions do **not** survive restart. Credentials are compared with `constantTimeEqual` (SHA-256 + `subtle.ConstantTimeCompare`). Admin routes are wrapped with `app.requireAuth`. Session cookie is `fs_session`, `HttpOnly`, `SameSite=Lax`.

- **Persistence.** Single SQLite file (`DB_PATH`) via `modernc.org/sqlite` (pure Go, no CGO). One `links` table, schema created idempotently in `initSchema`. Tokens are 24 random bytes, base64url; session IDs are 32 random bytes (`randomToken`).

- **Download path.** `handleDownload` 404s on unknown/disabled token or missing file, increments `download_count`, sets `Content-Disposition: attachment`, and serves via `http.ServeContent` (which gives Range-request / resumable support for free). The "missing" badge in the admin UI comes from `os.Stat` in `listLinks` setting `Link.Exists`.

- **Mutations are POST-then-redirect** (`/links/new`, `/links/{id}/toggle`, `/links/{id}/delete`), passing user feedback back through `?flash=` / `?err=` query params rendered by the template.

## Conventions

- Keep everything in `main.go` unless there's a strong reason to split — the single-file layout is intentional for a small auditable binary.
- New config is read from env vars via `envOr(key, default)` in `main()`; document any new var in `README.md`'s config table, `.env.example`, and `docker-compose.yml`.
- Build must remain `CGO_ENABLED=0` (Dockerfile relies on it for the static alpine binary).
