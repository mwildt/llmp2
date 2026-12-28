# llmp2

OpenAI-kompatibler Chat-Proxy mit Authentifizierung, API-Keys und Usage-Statistik.
Architektur und User Stories: [docs/architecture.md](docs/architecture.md), [docs/user-stories.md](docs/user-stories.md).

## Quickstart

```bash
export LLMP2_UPSTREAM_BASE_URL="https://api.openai.com/v1"
export LLMP2_UPSTREAM_API_KEY="sk-..."
export LLMP2_UPSTREAM_MODELS="gpt-4o-mini,gpt-4o"
go run ./cmd/llmp2
```

- `http://localhost:8080/` – SPA-Platzhalter (Login)
- Bootstrap-Admin: `admin@localhost` / `admin` (überschreibbar via `LLMP2_ADMIN_EMAIL`/`LLMP2_ADMIN_PASSWORD`)

## API

| Route | Zweck |
|---|---|
| `POST /api/login` | Session-Login (SPA) |
| `POST /api/logout` | Logout |
| `GET /api/me` | Profil + Authorities |
| `GET/POST /api/keys`, `DELETE /api/keys/{id}` | API-Keys verwalten |
| `GET /api/stats?since=RFC3339` | Usage-Rollups (admin: alle, user: eigene) |
| `POST /v1/chat/completions` | OpenAI-kompatibler Chat (Bearer API-Key, SSE-fähig) |
| `GET /v1/models` | für den Key erlaubte Modelle |
| `/healthz`, `/readyz` | Liveness/Readiness |

Beispiel:

```bash
curl http://localhost:8080/v1/chat/completions \
  -H "Authorization: Bearer sk-llmp2-..." \
  -H "Content-Type: application/json" \
  -d '{"model":"gpt-4o-mini","messages":[{"role":"user","content":"hi"}]}'
```

## Konfiguration (Environment)

| Variable | Default | Bedeutung |
|---|---|---|
| `LLMP2_LISTEN_ADDR` | `:8080` | Listen-Adresse |
| `LLMP2_SESSION_SECRET` | dev | Session-Secret (prod setzen!) |
| `LLMP2_DATA_DIR` | `./data` | Datenverzeichnis |
| `LLMP2_ADMIN_EMAIL` / `LLMP2_ADMIN_PASSWORD` | `admin@localhost`/`admin` | Bootstrap-Admin |
| `LLMP2_UPSTREAM_BASE_URL` | OpenAI | Upstream-Base-URL |
| `LLMP2_UPSTREAM_API_KEY` | – | Upstream-API-Key |
| `LLMP2_UPSTREAM_MODELS` | `gpt-4o-mini` | kommagetrennte Modellliste |

## Entwicklung

```bash
go build ./...
go test ./...
go vet ./...
```

Module: `internal/auth` (Users, Rollen, Keys, Sessions), `internal/proxy`
(Upstream-Forwarding, SSE), `internal/stats` (Batch-Consumer, Rollups),
`internal/core` (Config, Event-Bus), `internal/httpapi` (HTTP-Layer, SPA-Hosting).
