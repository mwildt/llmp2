# LLMP2

OpenAI-kompatibler Chat-Proxy mit Authentifizierung, API-Keys und Usage-Statistik.
Architektur und User Stories: [docs/architecture.md](docs/architecture.md), [docs/user-stories.md](docs/user-stories.md).

## Quickstart

```bash
go run ./cmd/llmp2
```

Beim ersten Start wird **kein Provider angelegt** – Provider und Modelle werden
über die Admin-App (`/admin`) bzw. die entsprechend berechtigte Admin-API verwaltet.
Optional kann ein Env-Seed gesetzt werden (`LLMP2_UPSTREAM_BASE_URL`/`_API_KEY`/`_MODELS`).

- SPAs: `http://localhost:8080/` (Login), `/developer`, `/admin`, `/usage` – reine Browser-ES-Module, kein npm/Build nötig (Lit ist unter `web/vendor/` vendored, Auflösung via Import-Map)
- Bootstrap-Admin: `admin@localhost` / `admin` (überschreibbar via `LLMP2_ADMIN_EMAIL`/`LLMP2_ADMIN_PASSWORD`)
- Kein Default-Provider: Provider (Name, Kürzel, Base-URL, Auth-Key) und Modelle werden per Admin-API/-App angelegt; der Env-Seed ist optional

## Container (Scratch)

```bash
make image
docker volume create llmp2-data
docker run --rm \
  --publish 127.0.0.1:8080:8080 \
  --volume llmp2-data:/data \
  llmp2:latest
```

Das Image basiert auf `scratch` und enthält das statische Binary, die Web-Assets und
ein System-CA-Bundle. Es läuft als UID/GID `65532`; `/data` muss als Volume beschreibbar
gemountet werden. Im Image gelten `LLMP2_DATA_DIR=/data` und `LLMP2_WEB_DIR=/web`.
Sessions benötigen kein zusätzliches Secret: Der Browser erhält ein opakes Zufalls-Token,
gespeichert wird nur dessen SHA-256-Hash in SQLite.

Eine eigene Root-CA im PEM-Format wird zusätzlich zu den System-CAs für ausgehendes
HTTPS zu Model-Providern sowie für LDAPS und StartTLS verwendet:

```bash
docker run --rm \
  --publish 127.0.0.1:8080:8080 \
  --volume llmp2-data:/data \
  --volume "$PWD/root-ca.pem:/certs/root-ca.pem:ro" \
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
| `GET/POST /api/keys`, `DELETE /api/keys/{id}` | Eigene API-Keys auflisten, erstellen und widerrufen; `admin:*` darf alle Keys sehen und fremde Keys widerrufen |
| `GET /api/models` | Aktuell für den angemeldeten Owner nutzbare Modelle für die Key-Erstellung (`key:manage`) |
| `GET /api/stats?since=RFC3339&bucket=hour\|day\|week\|month&dim=model\|user\|provider` | Usage on demand aggregiert; `stats:all` für alle User, sonst nur eigene Daten |
| `GET/POST /api/admin/users`, `DELETE /api/admin/users/{id}`, `PUT /api/admin/users/{id}/authorities` | User-Verwaltung inkl. DSGVO-Löschung (`user:manage`) |
| `GET/POST /api/admin/providers`, `PUT/DELETE /api/admin/providers/{id}` | Provider-Verwaltung (Name unique, Kürzel, Base-URL, Auth-Key) |
| `GET/POST /api/admin/providers/{id}/models`, `PUT/DELETE /api/admin/models/{id}` | Modell-Onboarding (öffentlicher Name default `kürzel/upstream-name`) |
| `GET/POST /api/admin/roles`, `PUT/DELETE /api/admin/roles/{id}`, `GET/PUT /api/admin/roles/{id}/grants`, `GET /api/admin/inventory`, `PUT /api/admin/users/{id}/roles` | Rollen mit Name und Authorities, separate Ressourcen-Freigaben (provider/modell/router) und Rollen-Zuweisung |
| `GET /api/admin/prices`, `PUT /api/admin/prices/{model}` | Preis/Token je Modell; persistent in `stats.db` |
| `GET/POST /api/admin/virtual-models`, `PUT/DELETE /api/admin/virtual-models/{id}` | Router: virtuelle Modelle mit Round-Robin oder Sticky Sessions + Failover (max. 3 Kandidaten) |
| `GET /api/admin/health`, `POST /api/admin/models/{id}/health/reset` | Modell-Health (stable/unstable/down) inkl. manuellem Reset |
| `GET /api/admin/audit?limit=` | Persistierter Audit-Trail; `limit` begrenzt nur die Anzeige |
| `POST /v1/chat/completions` | OpenAI-kompatibler Chat (Bearer API-Key, SSE-fähig) |
| `GET /v1/models` | Für den Key aktuell erlaubte Modelle |
| `/healthz`, `/readyz` | Liveness/Readiness |

Beispiel:

```bash
curl http://localhost:8080/v1/chat/completions \
  -H "Authorization: Bearer sk-llmp2-..." \
  -H "Content-Type: application/json" \
  -d '{"model":"gpt-4o-mini","messages":[{"role":"user","content":"hi"}]}'
```

### Sticky Sessions (Router)

Router verteilen standardmäßig per Round-Robin. Mit der Option `sticky` (Admin-API-Feld
`sticky`, Checkbox in der Admin-App) wird das Einstiegs-Mitglied stattdessen deterministisch
aus der Session abgeleitet – dieselbe Session landet bei jedem Request auf demselben
Mitglied, damit Provider-seitige Prompt-Caches greifen:

- **Session-Key:** Header `X-Session-Id` am Request; fehlt er, gilt die API-Key-ID (dann
  klebt der ganze Key an einem Mitglied).
- **Zustandslos:** Es wird nichts gespeichert – der Startindex wird pro Request als
  `FNV-1a(router-id + ":" + session-key) % member-anzahl` neu berechnet und überlebt so
  auch Restarts und mehrere Proxy-Instanzen.
- **Failover bleibt:** Ist das gepinnte Mitglied nicht verfügbar, läuft `dispatch` wie
  gehabt zu den nächsten Mitgliedern weiter (Transportfehler, 429, 5xx, max. 3 Versuche).
- **Hints:** Der Header dient nur dem Routing, nie der Authentifizierung. Clients müssen
  ihn bei jedem Request einer Conversation mitschicken; System-Prompt und Tool-Definitionen
  müssen stabil bleiben, damit der Provider-Cache überhaupt trifft. Beim Ändern der
  Mitgliederliste wird neu gemischt (einmalige Cache-Misses).

```bash
curl http://localhost:8080/v1/chat/completions \
  -H "Authorization: Bearer sk-llmp2-..." \
  -H "X-Session-Id: conversation-42" \
  -H "Content-Type: application/json" \
  -d '{"model":"team-router","messages":[{"role":"user","content":"hi"}]}'
```

## Rechte und Rollen

`admin:*` ist ein Full-Admin-Bypass. Alle anderen Authorities sind scoped und ersetzen
einander nicht implizit: Lese- und Verwaltungsrechte werden getrennt geprüft.

| Authority | Berechtigung |
|---|---|
| `user:manage` | Users verwalten und Rollen zuweisen; darf für die Zuweisung auch die Rollenliste lesen |
| `key:manage` | Eigene Keys und verfügbare Owner-Modelle verwalten; kein allgemeiner Admin-Zugriff |
| `provider:read` / `provider:manage` | Provider lesen / anlegen, ändern, löschen und validieren |
| `model:read` / `model:manage` | Modelle lesen / onboarden, ändern und löschen |
| `model:use` | Chat-Nutzung freigegebener Modelle; allein kein Admin-Zugriff |
| `router:read` / `router:manage` | Router lesen / verwalten |
| `role:read` / `role:manage` | Rollen, Grants und Inventar lesen / Rollen und Grants verwalten |
| `price:read` / `price:manage` | Preise lesen / setzen |
| `health:read` / `health:manage` | Health lesen / zurücksetzen |
| `audit:read` | Audit-Trail lesen |
| `stats:all` | Usage aller User sehen; ohne diese Authority sieht eine Session nur ihre eigenen Daten |

Eine Rolle enthält einen eindeutigen Namen und funktionale Authorities. Die Freigabe von
Providern, Modellen und Routern ist davon getrennt und wird als `RoleGrant` im Proxy-Modul
gespeichert. Bei normalen Nutzern ergeben sich wirksame Modelle aus `model:use` oder
`model:*`, den aktuellen Rollen-Grants des Owners und der Key-Whitelist; `model:*` ersetzt
dabei keine Ressourcen-Grants. `admin:*` umgeht die Grants. Authority- und Grant-Änderungen
invalidieren den Key-Cache; bei jeder Chat-Nutzung werden Owner, Authorities, Grants und
Whitelist erneut gegen den aktuellen Stand geprüft.

Die Admin-SPA blendet Navigations- und Verwaltungsaktionen entsprechend diesen Rechten ein
beziehungsweise aus. Die Backend-Prüfung bleibt maßgeblich.

## Konfiguration (Environment)

| Variable | Default | Bedeutung |
|---|---|---|
| `LLMP2_LISTEN_ADDR` | `:8080` | Listen-Adresse |
| `LLMP2_DATA_DIR` | `./data` | Datenverzeichnis (`/data` im Container) |
| `LLMP2_ROOT_CA_FILE` | System-CA | Zusätzliche Root-CA (PEM) für ausgehendes HTTPS und LDAP-TLS |
| `LLMP2_ADMIN_EMAIL` / `LLMP2_ADMIN_PASSWORD` | `admin@localhost`/`admin` | Bootstrap-Admin |
| `LLMP2_AUTH_PROVIDER` | `local` | Identity-Provider: `local` oder `ldap` |
| `LLMP2_LDAP_URL` | – | LDAP-URL (`ldaps://…` oder `ldap://` + StartTLS); bei LDAP Pflicht |
| `LLMP2_LDAP_BIND_DN` / `LLMP2_LDAP_BIND_PASSWORD` | – | Service-Account für User-/Gruppensuche; bei LDAP sind beide Werte Pflicht, das Passwort nicht leer |
| `LLMP2_LDAP_BASE_DN` | – | Basis-DN für die User-Suche; bei LDAP Pflicht |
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
| `LLMP2_USAGE_RETENTION` | `720h` (30 Tage) | Retention für Usage-Rohdaten in SQLite, Memory und JSONL; `0` deaktiviert |
| `LLMP2_AUDIT_RETENTION` | `2160h` (90 Tage) | Retention für Audit-Einträge; `0` deaktiviert |
| `LLMP2_EVENT_RETENTION` | `2160h` (90 Tage) | Retention für Auth-/Proxy-Domain-Events; `0` deaktiviert |
| `LLMP2_HEALTH_WINDOW` | `20` | Health-Fenster in Requests |
| `LLMP2_HEALTH_FAILS_DOWN` | `5` | Aufeinanderfolgende Fehler bis `down` |
| `LLMP2_HEALTH_FAIL_RATE` | `0.3` | Fehlerquote für `unstable` |
| `LLMP2_HEALTH_SUCCESSES_STABLE` | `10` | Aufeinanderfolgende Erfolge bis `stable` |
| `LLMP2_HEALTH_COOLDOWN` | `30s` | Half-Open-Cooldown |

Retention-Werte verwenden Go-Durations (`30s`, `15m`, `720h`). Ungültige Werte fallen auf
den Default zurück. Health-Zahlen müssen positiv sein; `LLMP2_HEALTH_FAIL_RATE` zusätzlich
höchstens `1`. `LLMP2_SESSION_SECRET` ist deprecated und wirkungslos; die Variable wird
nicht mehr ausgewertet und sollte aus bestehenden Deployment-Empfehlungen entfernt werden.

## Persistenz, Stats und DSGVO

- `auth.db`, `proxy.db` und `stats.db` halten die mutable Leseprojektionen beziehungsweise
  Fachdaten. `auth_events.db` und `proxy_events.db` protokollieren Domain-Events. Ein
  vollständiger Event-Replay mit Snapshots und Schema-Versionen ist noch offen (OPS-3).
- Usage-Rohdaten, Preise und Audit-Einträge werden in `stats.db` gespeichert und beim Start
  wieder geladen. `usage.jsonl` ist ein pseudonymer Export und wird bei Löschung oder
  Retention neu geschrieben; er ist nicht die alleinige Statistikdatenbank.
- Usage-Events und Stats enthalten keine E-Mail-Adresse. Die User-Dimension verwendet die
  pseudonyme User-ID. Kosten werden für jeden Datensatz anhand seines Modells und der
  aktuell hinterlegten Modellpreise berechnet und danach summiert.
- Aggregationen erfolgen on demand nach Zeitbucket und Dimension `model`, `user` oder
  `provider`. Vorberechnete Rollups, ein 500-ms-Performanceziel sowie Key-/Router-Dimensionen
  und Kosten pro Key sind offene Anforderungen, kein aktueller Ist-Zustand.
- Die Löschung über die Admin-User-API entfernt Credentials, Sessions und Keys, anonymisiert
  Auth-Events und Audit-Akteure und löscht Usage-Daten des Users in SQLite, Memory und JSONL.
  Ein `erased_users`-Tombstone verhindert, dass verspätete Events die Daten wieder anlegen;
  Tombstones haben derzeit keine eigene zeitbasierte Löschregel.
- Usage- und Audit-Retention laufen beim Start und stündlich. Domain-Event-Retention wird
  beim Setzen und nach dem Anhängen angewendet. Abgelaufene Sessions werden beim Start und
  beim Speichern entfernt.
- Health-Feedback kommt synchron aus `dispatch`, nicht aus einem Usage-Event-Abo. Nach der
  Cooldown-Phase wird genau eine Half-Open-Probe zugelassen. Ein Reset leert Fenster,
  Zähler, Cooldown und Probe-Zustand auch dann, wenn das Modell bereits `stable` ist.

## LDAP-Login (AUTH-8)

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
- Leere Benutzer-Passwörter und ein leeres Service-`BindPassword` werden abgelehnt;
  letzteres bereits beim Erzeugen des LDAP-Providers.
- Details und abgestimmte Entscheidungen: `docs/plan-ldap-provider.md`.

## Entwicklung

```bash
go build ./...
go test ./...
go vet ./...
node --test web/packages/design-system/test/authorities.test.mjs
```

Module: `internal/auth` (Users, Rollen, Keys, opake DB-Sessions, Event-Logging und
GDPR-Löschung), `internal/proxy` (Upstream-Config, virtuelle Gruppen, Failover,
Throttling, SSE, Health), `internal/stats` (Batch-Consumer, On-Demand-Aggregation,
Kosten, persistenter Audit-Trail), `internal/core` (Config, In-Memory-Event-Bus,
SQLite-Event-Store), `internal/httpapi` (HTTP-Layer, SPA-Hosting).

Offene oder ausdrücklich entfernte Anforderungen sind in
[docs/user-stories.md](docs/user-stories.md) und [docs/architecture.md](docs/architecture.md)
gekennzeichnet. Dazu gehören unter anderem YAML-Auth und Embeddings als optionale
Erweiterungen; NATS, IP-Scopes, Key-Rename und synthetische Health-Probes sind keine
verbindlichen Ziele mehr.
