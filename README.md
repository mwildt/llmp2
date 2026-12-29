# llmp2

OpenAI-kompatibler Chat-Proxy mit Authentifizierung, API-Keys und Usage-Statistik.
Architektur und User Stories: [docs/architecture.md](docs/architecture.md), [docs/user-stories.md](docs/user-stories.md).

## Quickstart

```bash
go run ./cmd/llmp2
```

Beim ersten Start wird **kein Provider angelegt** – Provider und Modelle werden
über die Admin-App (`/admin`) bzw. die Admin-API verwaltet. Optional kann ein
Env-Seed gesetzt werden (`LLMP2_UPSTREAM_BASE_URL`/`_API_KEY`/`_MODELS`).

- SPAs: `http://localhost:8080/` (Login), `/developer`, `/admin`, `/usage` – reine Browser-ES-Module, kein npm/Build nötig (Lit ist unter `web/vendor/` im Repo vendored, Auflösung via Import-Map)
- Bootstrap-Admin: `admin@localhost` / `admin` (überschreibbar via `LLMP2_ADMIN_EMAIL`/`LLMP2_ADMIN_PASSWORD`)
- Kein Default-Provider: Provider (Name, Kürzel, Base-URL, Auth-Key) und Modelle werden per Admin-API/-App angelegt; der Env-Seed ist optional

## API

| Route | Zweck |
|---|---|
| `POST /api/login` | Session-Login (SPA) |
| `POST /api/logout` | Logout |
| `GET /api/me` | Profil + Authorities |
| `GET/POST /api/keys`, `DELETE /api/keys/{id}` | API-Keys verwalten |
| `GET /api/stats?since=RFC3339&bucket=hour\|day\|week\|month` | Usage-Rollups mit Kosten (admin: alle, user: eigene) |
| `GET/POST /api/admin/users`, `PUT .../authorities`, `DELETE /{id}` | User-Verwaltung inkl. GDPR-Löschung |
| `GET/POST/PUT/DELETE /api/admin/providers` | Provider-Verwaltung (Name unique, Kürzel, Base-URL, Auth-Key) |
| `GET/POST /api/admin/providers/{id}/models`, `PUT/DELETE /api/admin/models/{id}` | Modell-Onboarding (öffentlicher Name default `kürzel/upstream-name`) |
| `GET/POST/PUT/DELETE /api/admin/roles`, `GET/PUT /api/admin/roles/{id}/grants`, `GET /api/admin/inventory`, `PUT /api/admin/users/{id}/roles` | Rollen (nur Name) + Ressourcen-Freigabe (provider/modell/router) je Rolle; Rollen-Zuweisung je User |
| `GET/PUT /api/admin/prices/{model}` | Preis/Token je Modell (Kosten-Tracking) |
| `GET/POST/PUT/DELETE /api/admin/virtual-models` | Router: virtuelle Modelle mit Round-Robin + Failover (max. 3 Versuche) |
| `GET /api/admin/health`, `POST /api/admin/models/{id}/health/reset` | Modell-Health (stable/unstable/down) inkl. manuellem Reset |
| `GET /api/admin/audit?limit=` | Audit-Trail |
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
| `LLMP2_UPSTREAM_BASE_URL` | – | Optionaler Env-Seed: Provider-Base-URL (leer = kein Seed) |
| `LLMP2_UPSTREAM_API_KEY` | – | Optionaler Env-Seed: Auth-Key |
| `LLMP2_UPSTREAM_MODELS` | – | Optionaler Env-Seed: kommagetrennte Upstream-Modellliste |
| `LLMP2_WEB_DIR` | `./web` | Web-Root mit `apps/`, `vendor/`, `packages/` (kein Build-Schritt) |

## Entwicklung

```bash
go build ./...
go test ./...
go vet ./...
```

Module: `internal/auth` (Users, Rollen, Keys, Sessions – event-sourced, GDPR-Löschung),
`internal/proxy` (Upstream-Config, virtuelle Gruppen, Failover, Throttling, SSE),
`internal/stats` (Batch-Consumer, Rollups, Kosten, Audit),
`internal/core` (Config, Event-Bus, Event-Store auf SQLite),
`internal/httpapi` (HTTP-Layer, SPA-Hosting).
