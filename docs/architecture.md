# Architektur

LLMP2 ist ein Proxy für OpenAI-kompatible Chat-Provider (Upstreams), geschrieben in Go,
mit internen Modulen und vier Lit-Element-SPAs (`/`, `/developer`, `/admin`, `/usage`),
die sich eine Session teilen.

## Übersicht

```mermaid
flowchart LR
    subgraph SPAs["SPAs (Lit Element, gemeinsame Design-System-Komponenten)"]
        LOGIN["/ (Login)"]
        DEV["/developer"]
        ADMIN["/admin"]
        USAGE["/usage"]
    end

    subgraph CORE["Go-Anwendung (ein Binary, interne Module mit eigenem Store)"]
        subgraph GW["API-Gateway / HTTP-Layer"]
            FE["SPA-Hosting"]
            API["Admin-/Session-API"]
            CHAT["Chat-Proxy API\n/v1/chat/completions, /v1/models"]
        end
        AUTH["Modul authentication\n(user, role, authority,\napi-keys, providers: local, ldap)"]
        PROXY["Modul chat-proxy\n(virtual models, load balancing,\nthrottling, health, retries)"]
        STATS["Modul usage-stats\n(records, on-demand aggregates,\ncosts, audit)"]
    end

    UP["Upstreams (OpenAI-kompatible APIs)"]
    BUS["In-Memory-Event-Bus"]

    SPAs --> FE --> API
    CLIENT["API-Clients (SDKs, curl)"] --> CHAT
    API --> AUTH
    API -- "audit.logged" --> BUS
    CHAT --> AUTH
    CHAT --> PROXY --> UP
    PROXY -- "usage.requested" --> BUS --> STATS
```

## Grundsätzliche Entscheidungen

- **Ein Binary, interne Module:** authentication, chat-proxy und usage-stats sind eigene
  Go-Packages mit eigenen Datenbanken und Schema-Migrationen. Sie lesen keine fremden
  Tabellen. Authorization und Key-Checks erfolgen synchron über Service-Interfaces;
  Usage-, Audit- und Lifecycle-Nachrichten verwenden den Event-Bus.
- **Event-Bus:** Verbindlich ist derzeit die In-Memory-Implementierung im selben Prozess.
  Die Nutzung ist Fire-and-Forget; ein voller Channel verwirft Usage-Events, ohne die
  Proxy-Antwort zu ändern. NATS ist kein verbindliches Ziel mehr.
- **Modulgrenze = Store-Grenze:** Fachtabellen bleiben beim jeweiligen Modul. Übergaben
  erfolgen über definierte Go-Typen, Service-Aufrufe oder Events.
- **Auslieferung:** ein Go-Binary liefert API und Web-Assets aus. Die SPAs bestehen aus
  direkten Browser-ES-Modulen mit Import-Maps und vendored Lit; es gibt keinen Vite- oder
  npm-Build.

## Persistenz: Event-Logging mit mutable Projektionen

Der Ist-Zustand ist **nicht** eine vollständige Event-Sourcing-Implementierung. Auth und
Proxy hängen Domain-Events an SQLite-Event-Stores an und pflegen gleichzeitig mutable
Tabellen für Lese- und Schreibzugriffe. Diese Tabellen sind die zur Laufzeit verwendeten
Projektionen; sie werden nicht bei jedem Start automatisch aus den Events rekonstruiert.

- **Datenbanken:** unter `LLMP2_DATA_DIR` liegen `auth.db`, `auth_events.db`, `proxy.db`,
  `proxy_events.db` und `stats.db`. `usage.jsonl` ist zusätzlich ein pseudonymer
  Usage-Export.
- **Event-Schema:** `events(id, aggregate_type, aggregate_id, event_type, version, payload,
  occurred_at)` mit eindeutiger Aggregat-Version. Der Store bietet Append, Load, All und
  Anonymisierung.
- **Auth-Events:** unter anderem `UserCreated`, `UserChanged`, `AuthoritiesChanged`,
  `UserRolesChanged`, `UserDeleted`, `RoleCreated`, `RoleChanged`, `RoleRemoved` sowie
  Key- und Session-Events. Rollen- und User-Änderungen verwenden die tatsächlich
  wechselnden Event-Typen.
- **Proxy-Events:** unter anderem Provider-, Modell-, Router-, RoleGrant- und
  `ModelHealthChanged`-Events. Health-Events enthalten vollständig `From`, `To`, `Reason`
  und `At`.
- **Offen (OPS-3):** automatischer Replay, Snapshots, Schema-Versionierung der Domain-Events
  und ein vollständiger Neuaufbau aller Projektionen. Die vorhandenen Store-Primitiven
  bedeuten nicht, dass diese Funktionen bereits in den Services genutzt werden.

### Löschbarkeit sensitiver Daten

1. **Geheimnisse niemals in Event-Payloads:** Passwort-Hashes, Session-Tokens und
   API-Key-Hashes werden nicht als Event-Payload persistiert. Credentials, Sessions und
   Key-Lookup-Daten liegen in mutable Auth-Tabellen und werden beim Löschen physisch
   entfernt.
2. **Anonymisierung im Event-Stream:** Beim Löschen eines Users werden personenbezogene
   Felder seiner Auth-Events, insbesondere E-Mail-Adressen, durch Platzhalter ersetzt.
   Pseudonyme IDs bleiben erhalten. Das ist eine gezielte Anonymisierung, kein unveränderlicher
   Append-only-Stream im strengen Sinn.
3. **Usage-Daten pseudonym:** Usage-Events und Stats-Records enthalten `UserID`, aber keine
   E-Mail-Adresse. Die Admin-User-Löschung entfernt zugehörige Usage-Daten aus SQLite,
   Memory und JSONL und anonymisiert Audit-Akteure. Ein persistenter `erased_users`-Tombstone
   verwirft verspätete Events für diese User-ID; für Tombstones gibt es derzeit keine eigene
   zeitbasierte Löschregel.
4. **Retention:** Usage-Rohdaten standardmäßig 30 Tage, Audit- und Domain-Events 90 Tage.
   Usage/Audit werden beim Start und stündlich bereinigt, Domain-Events beim Setzen der
   Retention und nach dem Anhängen. Der Wert `0` deaktiviert die jeweilige Retention.
   Abgelaufene Sessions werden beim Start und beim Speichern gelöscht.

## Modul authentication

Zuständig für User, Rollen, Authorities, API-Keys und Sessions.

### Rollen und Authorities

- Eine Rolle hat eine eindeutige ID, einen eindeutigen Namen und funktionale `Authorities`.
- Die Ressourcen-Freigabe ist getrennt: `RoleGrant` im Proxy-Modul verweist über die opake
  Rollen-ID auf `provider`, `model` oder `virtual_model`.
- `EffectiveAuthorities` vereinigt direkte User-Authorities mit den Authorities aller
  zugewiesenen Rollen. Rollen-Hierarchien gibt es nicht.
- Die mitgelieferten Authority-Sets `admin` und `user` enthalten für `admin` unter anderem
  `admin:*` und weitere administrative Rechte, für `user` die Rechte `model:use`, `key:manage`
  und `stats:own`.
- `admin:*` ist ein Full-Admin-Bypass. `user:manage` berechtigt nur zur User-Verwaltung
  einschließlich Rollen-Zuweisung; für die Zuweisung darf diese Authority auch die
  Rollenliste lesen. `user:manage` ist kein Bypass für Provider, Keys oder andere Bereiche.

| Bereich | Lesen | Verwalten |
|---|---|---|
| Users und User-Rollen | `user:manage` | `user:manage` |
| Eigene API-Keys und Owner-Modelle | `key:manage` | `key:manage` |
| Provider | `provider:read` | `provider:manage` |
| Modelle | `model:read` | `model:manage` |
| Router | `router:read` | `router:manage` |
| Rollen, Grants, Inventar | `role:read` | `role:manage` |
| Preise | `price:read` | `price:manage` |
| Health | `health:read` | `health:manage` |
| Audit | `audit:read` | – |
| Globale Usage | `stats:all` | – |

`model:use` berechtigt nur zur Chat-Nutzung und ist kein Admin-Recht. `model:*` deckt als
Wildcard die Modell-Aktionen ab. Ohne `stats:all` filtert `/api/stats` auf die angemeldete
User-ID. Die Admin-SPA berücksichtigt dieselben scoped Rechte für Navigation, Tabs und
Verwaltungsaktionen; maßgeblich ist immer die Backend-Prüfung.

### API-Keys und Modell-Autorisierung

- Keys werden nur als Hash gespeichert und über ihr Präfix identifiziert. Pro Key gibt es
  Owner, Name, optionale Model-Whitelist, Expiry, RPM, TPM und Revocation. IP-Scopes und
  Key-Rename sind keine Anforderungen mehr.
- Die Developer-API erstellt Keys für den angemeldeten Owner. `key:manage` ist erforderlich.
- Normale Key-Manager listen und widerrufen eigene Keys. `admin:*` darf zusätzlich alle
  Keys listen und fremde Keys widerrufen.
- Beim Key-Check wird die Whitelist mit den aktuellen Owner-Modellen geschnitten. `CanUseModel`
  lädt den Owner bei der Chat-Nutzung erneut, bestimmt die effektiven Authorities und prüft
  die aktuellen Rollen-Grants sowie die Key-Whitelist. So gelten entzogene Modell- oder
  Authority-Rechte auch für bereits gecachte Key-Kontexte.
- User-, Rollen-, Authority- und RoleGrant-Änderungen invalidieren den Key-Cache. Der Cache
  ersetzt nicht die aktuelle Modellprüfung im Chat-Pfad.

### Identity-Provider und Sessions

- **Identity-Provider:** `local` (Default) und `ldap` sind implementiert. Lokale Accounts
  bleiben auch bei LDAP lokal anmeldbar. LDAP umfasst Bind nur beim Login, TLS/StartTLS,
  Just-in-Time-Provisioning, Require-Group-Gate und selektiven Rollen-/Authority-Sync.
  Ein leeres Service-`BindPassword` wird bereits beim Provider-Start abgelehnt. Details:
  `docs/plan-ldap-provider.md`.
- **YAML:** optional und nicht implementiert. Der Bootstrap-Admin wird derzeit über
  `LLMP2_ADMIN_EMAIL`/`LLMP2_ADMIN_PASSWORD` angelegt.
- **Sessions:** HttpOnly-Cookie mit einem opaken kryptografischen Zufalls-Token, standardmäßig
  24 Stunden gültig. Nur der SHA-256-Hash liegt in SQLite; es gibt kein JWT/PASETO und kein
  Session-Signatur-Secret. `LLMP2_SESSION_SECRET` ist deprecated und wirkungslos. Das Cookie
  gilt für alle vier SPAs.

## Modul chat-proxy

Öffentlich implementiert sind `/v1/chat/completions` und `/v1/models`. `/v1/embeddings` ist
eine optionale, nicht implementierte Erweiterung und kein Bestandteil der aktuellen API.

- **Provider:** OpenAI-kompatible Upstreams mit eindeutigem Namen, Kürzel, Base-URL und
  Auth-Key. Der Auth-Key wird nicht zurückgegeben und nicht in Events geschrieben.
- **Modelle und Router:** Der öffentliche Name ist über Modelle und Router hinweg eindeutig;
  die Prüfung gilt in beide Richtungen beim Anlegen und Ändern. Der Upstream-Modellname wird
  separat am Provider gespeichert. Router bündeln Modelle mit Round-Robin und Failover über
  maximal drei Kandidaten. Optional sticky: Der Einstiegskandidat wird dann zustandslos per
  FNV-1a-Hash aus Router-ID und Session-Key bestimmt (`X-Session-Id`-Header, Fallback
  API-Key-ID), damit wiederholte Requests derselben Session dasselbe Mitglied treffen und
  Provider-seitige Prompt-Caches nutzen können; Failover und Health-Ranking bleiben
  unverändert.
- **Rollenbasierte Freigabe:** Provider-Grants schließen aktuelle und spätere aktivierte
  Modelle des Providers ein. Modell- und Router-Grants beziehen sich auf die jeweilige
  Ressource. Ein Router-Grant gibt nicht automatisch dessen Member für direkte Aufrufe frei.
- **Throttling:** RPM/TPM pro Key und RPM pro Provider.
- **Streaming (SSE):** Upstream-Bytes werden unverändert durchgereicht. Ein inkrementeller
  Parser liest vollständige `data:`-Events zusätzlich mit und übernimmt das finale
  Usage-Objekt; Retries erfolgen nur vor der Response-Übertragung. Timeouts und
  Client-Cancellation verwenden `context.Context`.
- **Failover und Health:** Transportfehler sowie 429/5xx sind retryable. `dispatch` gibt das
  reale Upstream-Ergebnis synchron an den HealthTracker zurück; es gibt kein Health-Abo auf
  Usage-Events. Stable Kandidaten werden vor unstable priorisiert, down Kandidaten werden
  übersprungen.
- **Half-Open:** Nach der Cooldown-Phase wird genau eine konkrete Probe durch
  `AcquireRoute` zugelassen. Lokale Abbrüche vor einem Upstream-Ergebnis geben die Probe über
  `CancelProbe` frei; `Record` beendet sie mit dem realen Ergebnis. Erfolg führt zu `unstable`,
  Misserfolg startet die Cooldown neu. Recovery ist request-getrieben; synthetische Probes
  sind gestrichen.
- **Reset und Persistenz:** Jeder manuelle Reset leert Fenster, Consecutive-Zähler, Cooldown
  und Probe-Zustand, auch bei bereits `stable`. Der HTTP-Pfad schreibt immer ein Audit-Event.
  Statuswechsel erzeugen ein vollständiges Health-Event und aktualisieren `health_projection`.
  Beim Start wird der Status geladen; Zähler starten frisch und die Projection stellt nicht
  die historische Reason-/Last-Change-Anzeige wieder her.
- **Usage-Event:** pro Request mit Key-ID, pseudonymer User-ID, tatsächlich verwendetem
  Modell/Provider/Upstream, Tokens, Latenz, Status, Stream-Flag und Timestamp – ohne E-Mail.
  Router-ID und Key-/Router-Statistikdimensionen sind offen.

Die fünf Health-Schwellwerte sind über `LLMP2_HEALTH_WINDOW`,
`LLMP2_HEALTH_FAILS_DOWN`, `LLMP2_HEALTH_FAIL_RATE`,
`LLMP2_HEALTH_SUCCESSES_STABLE` und `LLMP2_HEALTH_COOLDOWN` konfigurierbar; Defaults und
Zustandsübergänge stehen in `docs/plan-modell-status.md`.

## Modul usage-stats

- Konsumiert `usage.requested` und `audit.logged` über den In-Memory-Bus. Usage-Schreibzugriffe
  sind gepuffert und best effort; ein voller Eingangs-Channel verwirft Events.
- **Persistenz:** Usage-Records, Preise und Audit-Einträge liegen in `stats.db` und werden
  beim Start geladen. `usage.jsonl` wird als pseudonymer Export geführt und bei Löschung oder
  Retention aus dem aktuellen Record-Bestand neu geschrieben. Eine alte `records.email`-Spalte
  wird beim Öffnen entfernt.
- **On-Demand-Aggregation:** Abfragen gruppieren die geladenen Rohdaten nach Stunde, Tag,
  Woche oder Monat und nach `model`, `user` oder `provider`. Es gibt keine vorberechneten
  Rollups und kein garantiertes 500-ms-Ziel. Key-/Router-Gruppierungen sind offen (STATS-2/3).
- **Kennzahlen:** Requests, Prompt-/Completion-/Total-Tokens, durchschnittliche Latenz und
  Anzahl der Responses mit Status ≥ 400. Latenz-Verteilungen, Fehlerquoten und ein
  Router-Monitoring aus STATS-5 sind keine verbindlichen Anforderungen mehr.
- **Kosten:** Preise werden persistent pro Modell gespeichert. Bei der Aggregation wird für
  jeden Record anhand seines eigenen Modells und der aktuell hinterlegten
  Prompt-/Completion-Preise ein Kostenbetrag berechnet; die Beträge werden anschließend summiert. Das verhindert
  die Vermischung verschiedener Modellpreise innerhalb einer Gruppe. Eine Preis-Historie,
  Kosten pro Key und eine eigene Request-Kosten-API sind nicht implementiert.
- **Sichtbarkeit:** `stats:all` darf über alle User aggregieren, andere Sessions nur über
  ihre eigene User-ID. Die User-Dimension zeigt pseudonyme IDs statt E-Mail-Adressen.
- **Audit:** sicherheitsrelevante HTTP-Ereignisse einschließlich `apikey.revoked` werden
  persistent gespeichert. Das API-`limit` begrenzt nur die Ausgabe, nicht die Retention.

## Frontends (SPAs)

Vier Lit-Element-Apps unter eigenen Pfaden, vom Go-Backend statisch ausgeliefert, gleiche
Domain und geteilte Session:

| Pfad | App | Zweck |
|---|---|---|
| `/` | Login | Login/Logout, Session-Anzeige, rechtabhängige Navigation |
| `/developer` | Developer | Keys erstellen/widerrufen, Modelle, Expiry, RPM/TPM, Chat-Test |
| `/admin` | Admin | Scoped Verwaltung von Upstreams, Modellen, Routern, Users, Rollen, Preisen, Health und Audit |
| `/usage` | Monitoring | On-Demand-Usage nach Modell/User/Provider und Zeitbucket |

- Gemeinsames Design-System unter `web/packages/design-system`, von allen Apps über die
  Import-Map konsumiert. Lit liegt unter `web/vendor/`.
- Keine unabhängigen App-Builds und kein Vite: native ES-Module werden direkt ausgeliefert.
- Session-Handling: 401 → Redirect auf `/`; gleiches Origin, kein BFF nötig.
- Developer-Keys bieten standardmäßig alle aktuell verfügbaren Owner-Modelle sowie optional
  eine explizite Teilmenge, Expiry, RPM und TPM. Die Admin-Navigation erscheint nicht allein
  wegen `model:use`, `key:manage` oder `stats:own`; Read-only-Benutzer erhalten keine
  Verwaltungsformulare für Bereiche, in denen ihnen die Manage-Authority fehlt. Ohne
  `health:read` zeigt die UI keinen Health-Status an, statt fehlende Daten als `stable`
  darzustellen.

## Schnittstellen (Verträge)

```mermaid
flowchart TD
    AUTH["authentication"]
    PROXY["chat-proxy"]
    STATS["usage-stats"]
    BUS["In-Memory-Event-Bus"]
    HTTP["HTTP-Layer"]

    PROXY -- "Sync: CheckKey / CanUseModel" --> AUTH
    AUTH -- "Sync: Model Catalog\n(Rollen-Grants)" --> PROXY
    PROXY -- "usage.requested" --> BUS --> STATS
    PROXY -- "model.health_changed" --> BUS
    HTTP -- "audit.logged" --> BUS --> STATS
    PROXY -- "Grant-Change:\nInvalidateKeyCache" --> AUTH
```

## Umsetzungsstand und offene Erweiterungen

1. Implementiert: Konfiguration, In-Memory-Bus, SQLite-Event-Stores mit Retention und
   Anonymisierung, mutable Auth-/Proxy-Projektionen.
2. Implementiert: lokale und LDAP-Authentifizierung, opake DB-Sessions, Users/Rollen/
   Authorities, API-Keys und scoped HTTP-Autorisierung.
3. Implementiert: Chat-Proxy, SSE inklusive Usage, Router/Failover, Throttling und Health.
4. Implementiert: persistenter Batch-Writer, On-Demand-Aggregationen, Kosten, Preise und Audit.
5. Implementiert: vier SPAs ohne Build-Schritt mit scoped Navigation und Key-Optionen.
6. Offen: OPS-3 Replay/Snapshots/Schema-Versionen, vorberechnete Rollups und Performanceziel,
   Key-/Router-Statistiken, YAML-Provider und Embeddings.
7. Nicht mehr verbindlich: NATS, IP-Scopes, Key-Rename, synthetische Health-Probes,
   erweiterte STATS-5-Monitoring-Verteilungen, Vite-Pflicht und signierte Session-Tokens.
