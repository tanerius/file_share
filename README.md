# file_share

A small self-hosted admin panel for generating tokenized download links to files that already live on the server. You sign in, point at a file path, and get back a URL that anyone can use until you disable or delete it.

Built as a single Go binary with embedded HTML templates and a pure-Go SQLite store (no CGO). Ships with a Dockerfile and a `docker compose` stack.

## Design

Two HTTP listeners run in the same process on **separate ports**, so admin and public traffic can be firewalled independently:

| Surface | Default port | Routes | Who should reach it |
|---|---|---|---|
| Admin panel | `8080` | `/login`, `/logout`, `/`, `/links/*` | You only — bind to `127.0.0.1` or put behind VPN |
| Public downloads | `8081` | `/d/{token}` | Anyone with a link |

Generated links always use the **public** base URL, not the admin host, so you can safely hand them out without leaking the admin endpoint.

## Features

- Username/password admin login (session cookies, constant-time credential check)
- List active links, the file each one points to, status, and download counter
- One-click **disable** (link returns 404 until re-enabled) or **delete**
- Files stay where they are on disk — no upload, no copy
- Range-request support (resumable downloads work, large files stream)
- "Missing" indicator if a file behind a link has been moved or deleted
- Single statically-linked binary; SQLite DB in one file

## Quick start (Docker)

```bash
cp .env.example .env
$EDITOR .env                   # set ADMIN_PASSWORD
docker compose up -d --build
```

Open <http://localhost:8080>, sign in, and you're ready.

Drop files you want to share into `./shared/` on the host. In the admin UI, reference them by their **container** path — for a host file at `./shared/report.pdf`, enter `/shared/report.pdf`.

The DB persists at `./data/file_share.db` and survives container rebuilds.

## Quick start (native, no Docker)

Requires Go 1.26+.

```bash
go build -o file_share .
ADMIN_USER=admin ADMIN_PASSWORD=change-me ./file_share
```

Admin panel: <http://localhost:8080>. Public downloads: <http://localhost:8081>.

When run natively, paths in the admin UI are host paths (e.g. `/home/me/docs/report.pdf`).

## Configuration

All settings come from environment variables.

| Variable | Required | Default | Purpose |
|---|---|---|---|
| `ADMIN_USER` | yes | — | Admin username |
| `ADMIN_PASSWORD` | yes | — | Admin password (plaintext env var; hashed in memory before comparison) |
| `ADMIN_ADDR` | no | `:8080` | Bind address for the admin panel. Use `127.0.0.1:8080` to lock it to localhost. |
| `PUBLIC_ADDR` | no | `:8081` | Bind address for the public download endpoint |
| `PUBLIC_PORT` | no | port from `PUBLIC_ADDR` | Externally-visible port used in generated links when `PUBLIC_BASE_URL` is unset. Set this when the public endpoint is published on a different host port than it listens on internally (e.g. Docker port mapping). |
| `PUBLIC_BASE_URL` | no | auto | Base used in displayed links (e.g. `https://files.example.com`). If unset, the UI derives `http://<admin-host>:<PUBLIC_PORT>` from the request. Set this when fronting with a domain or reverse proxy. |
| `DB_PATH` | no | `./file_share.db` | SQLite database file path |
| `BROWSE_ROOT` | no | `.` (process CWD) | Root directory the admin "browse" picker is scoped to. The picker refuses to navigate above it. Inside Docker this is set to `/shared`. |

### Docker-only variables

These only apply to `docker-compose.yml`:

| Variable | Default | Purpose |
|---|---|---|
| `ADMIN_HOST_PORT` | `8080` | Host-side port mapped to the container's admin port |
| `PUBLIC_HOST_PORT` | `8081` | Host-side port mapped to the container's public port |

## Usage

1. **Sign in** at the admin URL using the credentials from `.env`.
2. **Add a link** by entering an absolute path to a file, or click **browse the file tree** to pick one from `BROWSE_ROOT`. The path must point to a regular file the process can read.
3. **Copy** the generated download URL and share it. It uses the public port / `PUBLIC_BASE_URL` — never the admin host.
4. **Disable** a link to make it return 404 without losing the row (you can re-enable it later).
5. **Delete** removes the row entirely; the URL is dead and the token cannot be guessed back.

The file itself is never moved, copied, or modified. Deleting a link does **not** delete the file.

## Hardening checklist for public deployments

- Bind `ADMIN_ADDR` to `127.0.0.1` (or only expose the admin port to a VPN / trusted network).
- Front the public port with HTTPS (Caddy, nginx, Traefik). Set `PUBLIC_BASE_URL=https://yourdomain` so generated links use the right scheme and host.
- Use a long random `ADMIN_PASSWORD`; the session cookie is `HttpOnly` and `SameSite=Lax`.
- Mount `./shared` (or whatever your file source is) **read-only** — the compose file already does this.
- The download tokens are 24 random bytes (≈192 bits, URL-safe base64). Treat anyone holding the URL as authorized.

## Project layout

```
.
├── main.go              # All Go code (HTTP, auth, DB, handlers)
├── templates/
│   ├── login.html       # Embedded via //go:embed
│   └── admin.html
├── go.mod / go.sum
├── Dockerfile           # Multi-stage build, alpine runtime
├── docker-compose.yml   # Two-port service with volume mounts
├── .env.example         # Copy to .env
├── data/                # SQLite DB lives here (gitignored)
└── shared/              # Mount point for files to share (gitignored)
```

## Database schema

One table, created automatically on first run:

```sql
CREATE TABLE links (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    token           TEXT NOT NULL UNIQUE,
    file_path       TEXT NOT NULL,
    enabled         INTEGER NOT NULL DEFAULT 1,
    created_at      TEXT NOT NULL,
    download_count  INTEGER NOT NULL DEFAULT 0
);
```

## Troubleshooting

**"File not accessible" when adding a link.** The process needs read access to the path you entered. Inside Docker, paths refer to the container's filesystem — make sure the file is reachable through a mounted volume.

**Generated links point at `http://localhost:8081` but I'm behind a reverse proxy.** Set `PUBLIC_BASE_URL` to the externally-visible URL (e.g. `https://files.example.com`).

**Admin port is reachable from the internet.** Change the compose port mapping to `127.0.0.1:8080:8080`, or set `ADMIN_ADDR=127.0.0.1:8080` for native runs.

**Downloads work but show a "missing" badge.** The file behind that link has been moved or deleted on disk. Delete the link or restore the file.
