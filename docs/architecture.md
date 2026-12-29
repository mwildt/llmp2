# LLMP2 – Architektur

LLMP2 ist ein Proxy für OpenAI-kompatible Chat-Provider (Upstreams), geschrieben in Go,
mit unabhängigen, eventgekoppelten Modulen und vier unabhängigen Lit-Element-SPAs
(`/, /developer, /admin, /usage`), die sich eine Session teilen.

## Übersicht

```mermaid
flowchart LR
    subgraph SPAs["SPAs (Lit Element, gemeinsame Atomic-Design-Komponenten)"]
        LOGIN["/ (Login)"]
        DEV["/developer"]
        ADMIN["/admin"]
        USAGE["/usage"]
    end

    subgraph CORE["Go-Anwendung (ein Binary, interne Module mit eigenem Store)"]
        subgraph GW["API-Gateway / HTTP-Layer"]
            FE["SPA-Hosting + Session"]
            CHAT["Chat-Proxy API\n/chat/completions, /v1/..."]
        end
        AUTH["Modul authentication\n(user, role, authority,\napi-keys, providers: local-db, ldap, yaml)"]
        PROXY["Modul chat-proxy\n(virtual providers, load balancing,\nthrottling, priorisierung, retries)"]
        STATS["Modul usage-stats\n(rollups, token, kosten, performance)"]
    end

    UP["Upstreams (OpenAI-kompatible APIs)"]
    BUS["Event-Bus (NATS / In-Memory)"]

    SPAs --> FE
    CLIENT["API-Clients (SDKs, curl)"] --> CHAT
    CHAT --> AUTH
    CHAT --> PROXY --> UP
    PROXY -- "usage-event" --> BUS --> STATS
    AUTH -- "audit-event" --> BUS
    FE --> AUTH
```

## Grundsätzliche Entscheidungen

- **Ein Binary, interne Module:** Jedes Modul (authentication, chat-proxy, usage-stats)
  ist ein eigenes Go-Package mit **eigenem Datenstore** (eigene Schema-Migrationen, keine
  fremden Tabellen lesen). Kommunikation zwischen Modulen:
  - **synchron** über definierte Service-Interfaces (im selben Prozess) für
    Authorizations und Key-Checks – **keine** synchrone Logik über Events.
  - **asynchron über den Event-Bus** für Usage-, Audit- und Lifecycle-Events.
  Die Module bleiben damit später ohne Interface-Änderung in eigene Prozesse/Services
  abspaltbar (Interface-Aufrufe → gRPC, Events bleiben Events).

- **Event-Bus:** Start intern als In-Memory-Implementierung, Produktiveinsatz NATS.
  Nutzung ausschließlich für Fire-and-Forget (Usage-Events, Audit, Konfig-Invalidierung).

- **Modulgrenze = Store-Grenze:** `authentication` kennt keine Proxy-Tabellen und
  umgekehrt. Änderungen werden über Events oder Service-Interfaces propagiert.

## Persistenz: Event Sourcing

Alle Module speichern ihren Zustand als **Event Sourcing**: Jede Zustandsänderung ist
ein unveränderliches Domain-Event, das append-only im Event-Store des Moduls abgelegt
wird; Aggregate werden aus der Ereignisfolge (ggf. mit Snapshots) rekonstruiert.

- **Ein Event-Store pro Modul**, initial auf **SQLite** (Datei pro Modul, z.B.
  `data/auth.db`, `data/stats.db`); das Interface bleibt austauschbar
  (Postgres/Clickhouse später möglich). Basisschema:
  `events(id, aggregate_type, aggregate_id, event_type, version, payload, occurred_at)`
  mit eindeutigem `(aggregate_id, version)`.
- **Aggregate & Event-Typen** (Beispiele):
  - `authentication`: Aggregate `user` (Events `UserCreated`, `AuthoritiesChanged`,
    `UserDeleted`), Aggregate `api_key` (`ApiKeyCreated`, `ApiKeyRevoked`), Aggregate
    `session` (`SessionStarted`, `SessionEnded`).
  - `chat-proxy`: Aggregate `provider` (`ProviderAdded`, `ProviderChanged`,
    `ProviderRemoved`), Aggregate `model` (`ModelOnboarded`, `ModelChanged`,
    `ModelRemoved`).
  - `usage-stats`: consume-only; Usage-Events werden als Fakten übernommen und zu
    Rollups verdichtet (Rohdaten mit Retention).
- **Projektionen:** Für Lese-Pfade (Key-Lookup, Rollups, Listen) werden Projektionen
  (normale Tabellen) aus Events aufgebaut; sie sind wegwerfbar und bei Bedarf aus dem
  Event-Store neu aufbaubar.
- **Versionierung/Snapshots:** Aggregate rechnen Events in `version`-Ordnung; ab einer
  Schwelle werden Snapshots geschrieben. Domain-Events erhalten eine Schema-Version,
  damit alte Events nach Upgrades weiter replaybar bleiben.

### Löschbarkeit sensitiver Daten (nicht verhandelbar)

Append-only-Streams und DSGVO/„Recht auf Vergessen" widersprechen sich – daher
gelten harte Regeln:

1. **Geheimnisse niemals in den Event-Stream:** Passwort-Hashes, Session-Tokens und
   API-Key-Hashes dürfen nicht als Event-Payload persistiert werden. Sie liegen in
   separaten, **mutable State-Tabellen** des Auth-Moduls (`credentials`,
   `sessions`, `key_lookup`), auf denen `DELETE` physisch ausgeführt wird.
   Session-Ende und Key-Revocation sind Events (für Audit/Stats), die Datensätze
   selbst werden aber in der State-Tabelle gelöscht.
2. **Anonymisierung statt Löschung im Stream:** Enthält ein Event personenbezogene
   Daten (z.B. E-Mail, Name), wird beim Löschen eines Users (`UserDeleted`) der
   Stream nicht entfernt, sondern die Events werden **anonymisiert**: personenbezogene
   Felder werden durch Platzhalter ersetzt (`redacted@gdpr.local`), IDs bleiben als
   Pseudonyme erhalten, damit Statistik und Audit intakt bleiben. Alternative
   Erweiterung: Crypto-Shredding (personenbezogene Felder verschlüsselt, Key beim
   Löschen vernichten).
3. **Usage-Daten pseudonym:** Usage-Events referenzieren User nur per pseudonymer ID;
   bei User-Löschung werden die Mappings mitgelöscht und nur Aggregate ohne Klartext
   behalten.
4. **Retentions-Regeln** je Event-Typ (z.B. Sessions-Metadaten 90 Tage, Usage-Rohdaten
   30 Tage, danach nur Rollups).

## Modul authentication

Zuständig für: User, Rollen, Authorities, API-Keys, Sessions.

- **Rollen:**
  - `admin`: verwalten (Users, Rollen, Authorities, Upstreams, virtuelle Gruppen, Keys aller User)
  - `user`: eigenes Profil, eigene Rechte, eigene Keys, eigene Usage sehen
- **Authority-Modell:** Module registrieren ihre **Ressourcen-Typen** beim Auth-Modul
  (Capability-Registry, z.B. chat-proxy → `model:*`, `provider:*`). Die Entscheidung
  selbst trifft ausschließlich das Auth-Modul (RBAC mit Wildcards/Scopes). Module sind
  **keine** Authority-Provider im Sinne einer Rückfrage – das vermeidet zirkuläre
  Abhängigkeiten.
- **API-Keys:** nur als Hash gespeichert (argon2/sha-256), identifizierbar über Präfix
  (`sk-llmp2-<prefix>-...`); pro Key: Owner, Subset der eigenen Rechte (Model-Whitelist),
  Expiry, Revoke, optional IP-Scopes. Erstellung nur für sich selbst (oder als Admin
  für andere).
- **Identity-Provider** (Strategy-Interface, konfigurierbar via `LLMP2_AUTH_PROVIDER`):
  1. `local-db` (Default; lokale Accounts authentifizieren immer lokal)
  2. `ldap` (umgesetzt: Bind-Authentifizierung nur beim Login, Session danach
     lokal, kein Bind pro Request; Just-in-Time-Provisioning, Require-Group-Gate,
     selektiver Rollen-/Authority-Sync aus Group-Memberships – Details:
     `docs/plan-ldap-provider.md`)
  3. `yaml` (nur Bootstrap/Dev, z.B. Initial-Admin; geplant)
- **Session:** HttpOnly-Cookie mit signiertem Token (z.B. PASETO/JWT), von der
  HTTP-Layer geprüft, für alle vier SPAs gültig (gleiche Domain, gemeinsamer
  Cookie-Scope).

## Modul chat-proxy

OpenAI-kompatible API nach außen (`/v1/chat/completions`, `/v1/models`, `/v1/embeddings`).

- **Provider:** OpenAI-kompatible Upstreams mit eindeutigem Namen, Kürzel (Slug),
  Base-URL und Auth-Key (Geheimnis, nie in Events).
- **Modelle:** werden pro Provider geonboardet: Upstream-Modellname + öffentlicher
  Name (default `kürzel/upstream-name`, überschreibbar).
- **Rollenbasierte Freigabe:** Rollen sind reine Namen im Auth-Modul (ohne
  Modell-/Provider-Referenz); Nutzer tragen `RoleIDs`. Die Zuordnung Rolle →
  Ressource (provider | model | virtual_model) liegt im Proxy-Modul
  (keyed by opaker Rollen-ID). Der `/v1/models`-Katalog und die Chat-Freigabe
  ergeben sich ausschließlich aus den Grants der Rollen des Users; die
  Key-Whitelist bleibt als Feinsteuerung (per Request geprüft).
  - Throttling (pro Key: RPM/TPM; pro Provider: RPM-Limits)
- **Streaming (SSE):** Pflicht – Streaming-Antworten werden durchgereicht;
  Retries nur vor dem ersten Token (bzw. bei non-streamed Requests);
  Timeouts und Client-Cancellation via `context.Context` sauber propagiert.
- **Failover:** Upstream-Fehler (5xx, Timeout, 429) → nächster Kandidat gemäß
  Strategie; Health-Tracking je Upstream (Circuit-Breaker light).
- **Autorisierung:** synchroner Service-Call an `authentication`
  (Key-Hash → Owner + Modell-Whitelist), Ergebnis kurz cachen (~5s) mit
  Invalidierung über Event bei Key-Revoke.
- **Usage-Event:** pro Request ein Event (Key, User, Modell, virtueller Provider,
  Upstream, Tokens in/out, Latenz, Status) an den Bus – kein direkter DB-Write.

## Modul usage-stats

- Konsumiert Usage-Events, **Buffered Writer** (Batches, Durability via
  Persist-Queue/Embedded Store), keine Write pro Request.
- **Rollups:** stündlich/täglich vorberechnete Aggregationen (Materialized Views
  in eigenem Store), Rohdaten mit Retention (z.B. 30 Tage).
- Abfragen: aggregiert nach Modell / Key / User / virtueller Gruppe, über
  Zeitfenster; Sichtbarkeit abhängig von Rolle (`admin` sieht alles, `user` nur
  eigene Keys).
- **Kosten-Tracking:** Preis/Token-Map je Modell, Kosten pro Request/Key/User.

## Frontends (SPAs)

Vier unabhängige Lit-Element-Apps, jeweils unter eigenem Pfad gehostet
(vom Go-Backend statisch ausgeliefert), gleiche Domain → **geteilte Session-Cookie**.

| Pfad | App | Zweck |
|---|---|---|
| `/` | Login | Login/Logout, Session-Anzeige, Navigation zu den anderen Apps |
| `/developer` | Developer | API-Keys erstellen/verwalten, Modelle zuweisen, Chat-Test, verfügbare Modelle |
| `/admin` | Admin | Upstreams verwalten, virtuelle Gruppen bauen, Users & Rollen |
| `/usage` | Monitoring | Usage nach Rolle (alle oder eigene), gruppiert nach Modell/Key, aggregiert über Zeit |

- Gemeinsames **Design-System-Package** (Atomic Design: tokens → atoms → molecules → organisms) als eigenes Package/Repository-Ordner, von allen vier Apps konsumiert.
- Jede App eigenständig buildbar/deploybar (eigener Vite-Build), Querverweise als normale Links (`/admin` ↔ `/usage` ↔ `/developer`).
- Session-Handling: 401 → Redirect auf `/`; BFF-Pattern nicht nötig, da gleiches Origin.

## Schnittstellen (Verträge)

```mermaid
flowchart TD
    AUTH["authentication"]
    PROXY["chat-proxy"]
    STATS["usage-stats"]

    AUTH -- "Sync: KeyCheck(keyHash)\n→ Owner, Scopes, Model-Whitelist" --> PROXY
    AUTH -- "Sync: Authorize(user, ressource, aktion)" --> PROXY
    PROXY -- "Sync: RegisterResourceTypes()\n(Capability-Registry)" --> AUTH
    PROXY -- "Event: usage.requested" --> STATS
    AUTH -- "Event: user.updated / key.revoked" --> PROXY
    AUTH -- "Event: audit.logged" --> STATS
```

## MVP-Reihenfolge

1. Core: Konfiguration, Service-Registry, Event-Bus-Interface (In-Memory), Event-Store-Basis (SQLite: Schemata, Append, Replay, Projektionen, Lösch-/Anonymisierungs-Regeln)
2. Auth: local-db auf Event-Store + separate State-Tabellen für Credentials/Sessions/Key-Lookup, User/Rollen, Session, API-Keys (Hashing)
3. Chat-Proxy: 1 Upstream (OpenAI), SSE-Streaming, Key-Check, Usage-Events
4. Usage-Stats: Batch-Writer + erste Rollups
5. SPAs: Login → Developer → Admin → Monitoring
6. Erweiterungen: YAML-Provider, virtuelle Gruppen mit Priorisierung, Throttling, Kosten-Tracking
   (LDAP-Provider ist umgesetzt, siehe `docs/plan-ldap-provider.md`)
