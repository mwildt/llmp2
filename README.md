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

## Container (Scratch)

```bash
make image
docker volume create llmp2-data
docker run --rm \
  --publish 127.0.0.1:8080:8080 \
  --volume llmp2-data:/data \
  --env LLMP2_SESSION_SECRET=replace-with-a-long-random-secret \
  llmp2:latest
```

Das Image basiert auf `scratch` und enthält das statische Binary, die Web-Assets und
ein System-CA-Bundle. Es läuft als UID/GID `65532`; `/data` muss als Volume beschreibbar
gemountet werden. Im Image gelten `LLMP2_DATA_DIR=/data` und `LLMP2_WEB_DIR=/web`.

Eine eigene Root-CA im PEM-Format wird zusätzlich zu den System-CAs für ausgehendes
HTTPS zu Model-Providern sowie für LDAPS und StartTLS verwendet:

```bash
docker run --rm \
  --publish 127.0.0.1:8080:8080 \
  --volume llmp2-data:/data \
  --volume "$PWD/root-ca.pem:/certs/root-ca.pem:ro" \
  --env LLMP2_SESSION_SECRET=replace-with-a-long-random-secret \
  --env LLMP2_ROOT_CA_FILE=/certs/root-ca.pem \
  llmp2:latest
```

`LLMP2_LDAP_CA_FILE` kann weiterhin eine zusätzliche CA ausschließlich für LDAP
konfigurieren; beide CA-Dateien werden dann kombiniert.

### Container-Releases

Jeder gepushte Git-Tag löst [Publish container](.github/workflows/publish-container.yml)
aus. Der Workflow veröffentlicht denselben Tag als `ghcr.io/mwildt/llmp2:<tag>` und
`<dockerhub-username>/llmp2:<tag>`. Für GHCR wird das automatische `GITHUB_TOKEN` mit
`packages: write` verwendet. Für Docker Hub müssen die Actions-Secrets
`DOCKERHUB_USERNAME` und `DOCKERHUB_TOKEN` hinterlegt sein.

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
| `LLMP2_DATA_DIR` | `./data` | Datenverzeichnis (`/data` im Container) |
| `LLMP2_ROOT_CA_FILE` | System-CA | Zusätzliche Root-CA (PEM) für ausgehendes HTTPS und LDAP-TLS |
| `LLMP2_ADMIN_EMAIL` / `LLMP2_ADMIN_PASSWORD` | `admin@localhost`/`admin` | Bootstrap-Admin |
| `LLMP2_AUTH_PROVIDER` | `local` | Identity-Provider: `local` oder `ldap` |
| `LLMP2_LDAP_URL` | – | LDAP-URL (`ldaps://…` oder `ldap://` + StartTLS) |
| `LLMP2_LDAP_BIND_DN` / `LLMP2_LDAP_BIND_PASSWORD` | – | Service-Account für User-/Gruppensuche |
| `LLMP2_LDAP_BASE_DN` | – | Basis-DN für die User-Suche |
| `LLMP2_LDAP_GROUP_BASE_DN` | = `BASE_DN` | Optionaler Basis-DN für die Gruppensuche (Modus `member`) |
| `LLMP2_LDAP_USER_FILTER` | `(uid={0})` | User-Suchfilter; `{0}` = Login-Name (AD: `(sAMAccountName={0})`) |
| `LLMP2_LDAP_REQUIRE_GROUP` | – | Semikolon-getrennte Gruppen-DNs; nur Mitglieder dürfen sich einloggen |
| `LLMP2_LDAP_GROUP_MODE` | `memberOf` | Gruppenauflösung: `memberOf` oder `member` (Gruppensuche) |
| `LLMP2_LDAP_ROLE_MAPPINGS` | – | `<gruppen-dn>=<rolle>`-Paare, `;`-getrennt (Split am letzten `=`); unbekannte Rollen werden mit Warn-Log übersprungen |
| `LLMP2_LDAP_AUTHORITY_MAPPINGS` | – | `<gruppen-dn>=<authority>`-Paare, `;`-getrennt, z.B. `admin:*` |
| `LLMP2_LDAP_CA_FILE` | – | Zusätzliche CA nur für LDAP; kombinierbar mit `LLMP2_ROOT_CA_FILE` |
| `LLMP2_LDAP_START_TLS` | `false` | StartTLS am `ldap://`-Port |
| `LLMP2_LDAP_TLS_SKIP_VERIFY` | `false` | Zertifikatsprüfung aus (nur Dev!) |
| `LLMP2_UPSTREAM_BASE_URL` | – | Optionaler Env-Seed: Provider-Base-URL (leer = kein Seed) |
| `LLMP2_UPSTREAM_API_KEY` | – | Optionaler Env-Seed: Auth-Key |
| `LLMP2_UPSTREAM_MODELS` | – | Optionaler Env-Seed: kommagetrennte Upstream-Modellliste |
| `LLMP2_WEB_DIR` | `./web` | Web-Root mit `apps/`, `vendor/`, `packages/` (`/web` im Container, kein Build-Schritt) |

### LDAP-Login (AUTH-8)

Mit `LLMP2_AUTH_PROVIDER=ldap` authentifizieren sich unbekannte und extern
verwaltete Logins gegen ein LDAP-Verzeichnis (Bind nur beim Login, Session
danach lokal, kein Bind pro Request). Lokale Accounts (z.B. Bootstrap-Admin)
bleiben lokal anmeldbar; LDAP-User authentifizieren nie lokal.

- **Login-Feld:** je nach `LLMP2_LDAP_USER_FILTER` uid (Default) oder E-Mail;
  die E-Mail des Users wird aus dem `mail`-Attribut übernommen.
- **Just-in-Time-Provisioning:** LDAP-User werden beim ersten erfolgreichen
  Login lokal angelegt (`Provider`/`ExternalID` am User).
- **Gruppen-Gate:** `LLMP2_LDAP_REQUIRE_GROUP` lässt nur Mitglieder der
  konfigurierten Gruppen einloggen.
- **Selektiver Sync bei jedem Login:** nur Rollen/Authorities **mit** Mapping
  werden LDAP-seitig verwaltet (Mitgliedschaft → vergeben, Austritt → entzogen).
  Lokal vergebene Rollen/Authorities **ohne** Mapping bleiben erhalten.
- Details und abgestimmte Entscheidungen: `docs/plan-ldap-provider.md`.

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
