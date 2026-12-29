# LLMP2 – User Stories

Epics: **AUTH** (authentication), **PROXY** (chat-proxy), **STATS** (usage-stats),
**FE** (Frontends/SPAs), **OPS** (Betrieb/Infrastruktur).

## Epic AUTH – Authentication

### AUTH-1: Lokaler Login
Als User möchte ich mich mit E-Mail/Passwort auf `/` einloggen,
damit ich Zugriff auf die Apps erhalte, die mir zustehen.
- Akzeptanz: Falsche Credentials → Fehlermeldung; Erfolgreich → Session-Cookie (HttpOnly,
  signiert), Redirect auf die Standard-App gemäß Rolle.

### AUTH-2: Logout & Session-Anzeige
Als User möchte ich mich ausloggen und sehen, wo ich angemeldet bin,
damit ich die Kontrolle über meine Session habe.
- Akzeptanz: Logout invalidiert die Session serverseitig; Header zeigt User + Rolle.

### AUTH-3: Eigenes Profil einsehen
Als User möchte ich mein Profil und meine Berechtigungen (Authorities) einsehen,
damit ich weiß, was ich darf.

### AUTH-4: Rollen & Authorities verwalten (Admin)
Als Admin möchte ich User anlegen, Rollen definieren und Authorities zuweisen,
damit ich Zugriffskontrolle zentral steuern kann.
- Akzeptanz: Rollen sind Sets aus Authorities (Wildcards erlaubt); Änderungen wirken
  ohne Neuanmeldung spätestens nach Cache-Invalidierung (Event).

### AUTH-5: Authorities sichtbar machen
Als User möchte ich im Login-/Profil-Bereich die verfügbaren Module und deren
Ressourcen-Typen sehen, damit die Berechtigungen nachvollziehbar sind.
- Akzeptanz: Module registrieren Ressourcen-Typen in der Capability-Registry.

### AUTH-6: API-Key erstellen (Developer)
Als User möchte ich API-Keys erstellen, die (ein Subset) meiner Rechte tragen,
damit ich den Chat-Proxy aus Anwendungen nutzen kann.
- Aktenanz: Key wird genau einmal im Klartext angezeigt; gespeichert wird nur der Hash;
  Pfad `sk-llmp2-<prefix>-...`; Pflicht: Name, optional Expiry, Modell-Whitelist, IP-Scopes.

### AUTH-7: API-Key verwalten & widerrufen
Als User möchte ich meine Keys auflisten, umbenennen und widerrufen,
damit ich verlorene Keys sofort unschädlich machen kann.
- Akzeptanz: Revocation wirkt spätestens nach ~5s auch im Proxy (Event-Invalidierung).

### AUTH-8: LDAP-Provider
Als Admin möchte ich LDAP als Identity-Provider konfigurieren,
damit meine User sich mit Bestands-Credentials anmelden.
- Akzeptanz: Bind-Authentifizierung nur beim Login; Rollen-Mapping konfigurierbar.
- Umgesetzt: `LLMP2_AUTH_PROVIDER=ldap` mit Bind-Flow (Service-Bind → User-Suche →
  Require-Group-Gate → User-Bind), TLS/StartTLS, Just-in-Time-Provisioning und
  selektivem Rollen-/Authority-Sync aus Group-Memberships. Details und
  Entscheidungen: `docs/plan-ldap-provider.md`.

### AUTH-9: YAML-Provider (Bootstrap)
Als Betreiber möchte ich einen initialen Admin per YAML-Datei bootstrapen,
damit ein leerer Server nutzbar wird.
- Akzeptanz: Nur aktiv, wenn konfiguriert; nach Bootstrap deaktivierbar.

## Epic PROXY – Chat-Proxy

### PROXY-1: OpenAI-kompatible API
Als API-Client möchte ich `/v1/chat/completions` und `/v1/models` mit einem LLMP2-Key
im `Authorization: Bearer`-Header aufrufen,
damit bestehende OpenAI-SDKs unverändert funktionieren.
- Aktenanz: Response-Format kompatibel zu OpenAI; ungültiger Key → 401;
  fehlende Modell-Berechtigung → 403.

### PROXY-2: Streaming (SSE)
Als API-Client möchte ich gestreamte Antworten (SSE, `stream: true`) erhalten,
damit lange Antworten sofort sichtbar werden.
- Akzeptanz: Chunks werden durchgereicht; Client-Abbruch bricht auch den
  Upstream-Request ab.

### PROXY-3: Provider verwalten (Admin)
Als Admin möchte ich Provider anlegen (Name, Kürzel, Base-URL, Auth-Key),
damit ich OpenAI-kompatible Anbieter anbinden kann.
- Akzeptanz: Der Name ist eindeutig (409 bei Duplikat); das Kürzel ist ein Slug
  (Pflicht, Basis für Standard-Modellnamen); der Auth-Key wird nie zurückgegeben
  (nur `api_key_set`) und liegt nie in Event-Payloads; Hot-Reload ohne Neustart.

### PROXY-4: Modelle onboarden (Admin)
Als Admin möchte ich pro Provider Modelle onboarden, damit sie unter einem
öffentlichen Namen nutzbar werden.
- Akzeptanz: Ein Modell hat einen Upstream-Namen (an den Provider gesendet) und einen
  öffentlichen Namen (default: `kürzel/upstream-name`, überschreibbar, eindeutig).

### AUTH-ROLES: Rollenbasierte Modell-Freigabe (Admin)
Als Admin möchte ich Rollen (nur Name, z.B. „Projekt_x“) anlegen und ihnen Provider,
Modelle oder Router freigeben, und Nutzern Rollen zuweisen, damit Nutzer nur die
Modell ihrer Rollen sehen und nutzen können.
- Akzeptanz: Rollen leben im Auth-Modul ohne jede Modell-/Provider-Referenz; die
  Grants (provider | model | virtual_model) liegen im Proxy-Modul, keyed by opaker
  Rollen-ID (`/api/admin/roles`, `/api/admin/roles/{id}/grants`, `/api/admin/inventory`);
  Rollen-Zuweisung per `PUT /api/admin/users/{id}/roles` (unbekannte Rollen-IDs werden
  abgelehnt); Nutzer ohne passende Rolle sehen keine Modelle in `/v1/models` und
  bekommen 403 beim Chat; eine Key-Whitelist bleibt zusätzlich (per Request geprüft);
  Rollen-/Grant-Änderungen invalidieren den Key-Cache sofort.

### PROXY-4b: Virtuelle Modelle (Router) anlegen (Admin)
Als Admin möchte ich virtuelle Modelle (Router) anlegen, die mehrere geonboardte
Modelle unter einem öffentlichen Namen bündeln, damit ich Last verteilen und
Ausfälle abfangen kann.
- Akzeptanz: Round-Robin-Verteilung über die Mitglieder; bei Ausfall des
  gewählten Mitglieds (Transportfehler, 429, 5xx) Failover auf das nächste
  Modell, max. 3 Versuche; der öffentliche Name ist eindeutig (ggü. Modellen);
  Freigabe über Rollen wie bei Modellen; Nutzung erscheint mit dem tatsächlich
  verwendeten Modell/Provider in der Statistik.

### PROXY-5: Load Balancing & Failover
Als Admin möchte ich, dass bei Upstream-Fehlern automatisch der nächste Kandidat
ausprobiert wird, damit Ausfälle transparent abgefangen werden.
- Akzeptanz: 5xx/Timeout/429 → Retry/Fallback gemäß Strategie; bei Streaming nur
  vor dem ersten Token; Health-Status je Upstream sichtbar.

### PROXY-6: Throttling
Als Admin möchte ich Rate-Limits (RPM/TPM) pro Key und pro Upstream setzen,
damit einzelne Nutzer keinen Upstream blockieren.
- Akzeptanz: Limit-Überschreitung → 429 mit Retry-After.

### PROXY-7: Modell-Whitelist pro Key erzwingen
Als Key-Besitzer akzeptiere ich, dass mein Key nur die freigegebenen Modelle nutzen
kann, damit Rechte-Subsets durchgesetzt werden.

### PROXY-8: Usage-Event pro Request
Als Betreiber möchte ich, dass pro Request ein Usage-Event (Key, User, Modell,
Tokens, Latenz, Status) emittiert wird, damit Statistik ohne Blockierung des
Datenwegs entsteht.
- Akzeptanz: Event-Verlust ändert das Antwortverhalten nicht.

## Epic STATS – Usage Stats

### STATS-1: Eigene Usage sehen
Als User möchte ich Token-Verbrauch, Kosten und Performance meiner Keys einsehen,
damit ich meinen Verbrauch kontrollieren kann.
- Akzeptanz: Nur eigene Keys sichtbar; Default-Zeitraum z.B. letzte 7 Tage.

### STATS-2: Globale Usage sehen (Admin)
Als Admin möchte ich die Usage aller User/Keys sehen, gruppiert nach Modell,
Key, User und virtueller Gruppe, damit ich Kapazität und Kosten steuern kann.

### STATS-3: Zeitaggregation
Als Nutzer der Monitoring-App möchte ich zwischen Stunde/Tag/Woche/Monat als
Aggregationsebene wechseln, damit Trends sichtbar werden.
- Akzeptanz: Rollups vorberechnet; Abfragen < 500ms für gängige Zeitfenster.

### STATS-4: Kosten-Tracking
Als Admin möchte ich pro Modell eine Preis/Token-Tabelle pflegen,
damit Kosten pro Request, Key und User ausgewiesen werden.

### STATS-5: Performance-Monitoring
Als Admin möchte ich Latenz-Verteilungen und Fehlerquoten je Upstream/virtueller
Gruppe sehen, damit ich die Strategien tunen kann.

## Epic FE – Frontends (Lit-Element-SPAs)

### FE-1: Login-App (`/`)
Als Besucher möchte ich auf `/` Login/Logout und eine Navigation zu den für mich
sichtbaren Apps (`/developer`, `/admin`, `/usage`), damit ich mich zurechtfinde.
- Akzeptanz: Apps, für die ich keine Berechtigung habe, werden nicht angezeigt/verlinkt.

### FE-2: Developer-App (`/developer`)
Als User möchte ich auf `/developer` Keys erstellen, Modell-Zuweisungen vornehmen
(default: alle mir erlaubten), verfügbare Modelle listen und einen Chat-Test ausführen,
damit ich ohne externe Tools arbeiten kann.
- Akzeptanz: Chat-Test nutzt denselben Code-Pfad wie die öffentliche API (SSE im Browser).

### FE-3: Admin-App (`/admin`)
Als Admin möchte ich auf `/admin` Upstreams, virtuelle Gruppen, Users und Rollen
verwalten, damit ich den Betrieb zentral steuern kann.

### FE-4: Monitoring-App (`/usage`)
Als User/Admin möchte ich auf `/usage` Diagramme (Token, Kosten, Latenz) mit Filtern
sehen, deren Datenumfang meiner Rolle entspricht.

### FE-5: Geteilte Session über Apps
Als User möchte ich zwischen den Apps wechseln, ohne mich neu einzuloggen,
damit die Apps wie ein Produkt wirken.
- Akzeptanz: Eine Session-Cookie für alle Pfade; 401 → Redirect auf `/`.

### FE-6: Gemeinsames Design-System
Als Entwickler möchte ich ein gemeinsames Atomic-Design-Package (tokens, atoms,
molecules, organisms) nutzen, damit alle Apps konsistent aussehen und Styling
zentral wartbar ist.

## Epic OPS – Betrieb

### OPS-1: Konfiguration & Secrets
Als Betreiber möchte ich Upstream-Keys und Provider-Konfiguration über
Umgebung/Konfig-Dateien verwalten, damit keine Secrets im Code liegen.

### OPS-2: Health & Readiness
Als Betreiber möchte ich `/healthz` und `/readyz` Endpunkte, damit der Service
orchestrierbar ist.

### OPS-3: Persistenz (Event Sourcing)
Als Betreiber möchte ich, dass jedes Modul seine Zustandsänderungen als Domain-Events
in einem eigenen Event-Store (initial SQLite) speichert (Aggregate + Event-Typen,
Append-only, Replay/Snapshots, Projektionen für Lese-Pfade),
damit die Historie nachvollziehbar und der Store später austauschbar ist.

### OPS-5: Tatsächliche Löschung sensitiver Daten
Als Betroffener/Admin möchte ich, dass Passwörter, Session-Tokens und API-Key-Hashes
beim Löschen physisch aus den State-Tabellen entfernt werden und personenbezogene
Felder in Events anonymisiert werden, damit DSGVO-Anforderungen erfüllt sind.
- Akzeptanz: Geheimnisse erscheinen nie in Event-Payloads; `UserDeleted` pseudonymisiert
  die betroffenen Events; Sessions/Keys werden aus den Lookup-Tabellen gelöscht.

### OPS-4: Audit-Trail
Als Admin möchte ich sicherheitsrelevante Events (Login, Key-Erstellung/Revocation,
Rollenänderungen) als Audit-Events aufgezeichnet sehen.

## Modell-Health (stable / unstable / down)

### HEALTH-1: Health-Tracker (umgesetzt)
Als Betreiber möchte ich, dass jeder Request-Outcome den Modell-Status
aktualisiert, damit Ausfälle erkannt werden.
- Akzeptanz: 2 Fehler in Folge oder ≥ 30 % Fehlerquote im 20er-Fenster →
  unstable; 5 Fehler in Folge → down; half-open Probe nach 30 s Cooldown
  (Erfolg → unstable, nie direkt stable); unstable → stable nach 10 Erfolgen
  in Folge; 499/Client-Cancel zählen nicht; Übergänge als `model.health_changed`
  auf dem Bus, im Event-Store und in `health_projection` (SQLite) persistiert.

### HEALTH-2: Status-API + Admin-UI (umgesetzt)
Als Admin möchte ich den Status aller Modelle sehen und zurücksetzen können.
- Akzeptanz: `GET /api/admin/health` (Status, Quote, Zähler, letzter Wechsel),
  `POST /api/admin/models/{id}/health/reset` (Audit-Event); Badges in der
  Modell-Tabelle und je Router-Mitglied in der Admin-SPA.

### HEALTH-3: Statusbewusstes Routing (umgesetzt)
Als Nutzer möchte ich, dass möglichst gesunde Modelle bedienen und `down`-
Modelle übersprungen werden.
- Akzeptanz: Dispatch priorisiert stable vor unstable, überspringt down
  (Half-Open-Probe ausgenommen); alle Kandidaten down → 503
  `model_unavailable`; Failover (max. 3 Versuche) bleibt.

### HEALTH-4: Synthetische Probes (optional, offen)
Als Betreiber möchte ich, dass auch Modelle ohne Traffic aus `down`
zurückkommen, damit der Status nicht einfriert.
- Akzeptanz: Timer pro `down`-Modell (default 60 s) sendet minimale
  Chat-Anfrage; Ergebnis fließt in denselben Tracker.
