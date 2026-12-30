# User Stories

Epics: **AUTH** (authentication), **PROXY** (chat-proxy), **STATS** (usage-stats),
**FE** (Frontends/SPAs), **OPS** (Betrieb/Infrastruktur).

Statusbedeutung: **umgesetzt** beschreibt den aktuellen Code; **offen** ist nicht als
geleistet zu verstehen; **gestrichen** ist keine verbindliche Anforderung mehr.

## Epic AUTH – Authentication

### AUTH-1: Lokaler Login (umgesetzt)
Als User möchte ich mich mit E-Mail/Passwort auf `/` einloggen, damit ich Zugriff auf die
mir zustehenden Apps erhalte.
- Akzeptanz: Falsche Credentials → Fehlermeldung; Erfolg → HttpOnly-Session-Cookie und
  rechtabhängige Navigation.
- Die Session verwendet ein opakes Zufalls-Token; nur sein SHA-256-Hash liegt in SQLite.
  Es gibt bewusst keine JWT/PASETO-Signatur und kein Session-Signatur-Secret.
  `LLMP2_SESSION_SECRET` ist deprecated und wirkungslos.

### AUTH-2: Logout & Session-Anzeige (umgesetzt)
Als User möchte ich mich ausloggen und meine Session sehen.
- Akzeptanz: Logout löscht die Session serverseitig; der Header zeigt User und Navigation.
  Abgelaufene Sessions werden beim Start, Speichern und Zugriff bereinigt.

### AUTH-3: Eigenes Profil einsehen (umgesetzt)
Als User möchte ich mein Profil und meine effektiven Berechtigungen (Authorities) einsehen.
- Akzeptanz: `GET /api/me` liefert ID, E-Mail und effektive Authorities einschließlich der
  Authorities zugewiesener Rollen.

### AUTH-4: Rollen & Authorities verwalten (umgesetzt)
Als Admin möchte ich User anlegen, Rollen definieren und Authorities zuweisen.
- Akzeptanz: Rollen haben einen eindeutigen Namen und funktionale Authorities (Wildcards
  erlaubt). Ressourcen-Freigaben sind separat im Proxy gespeichert. Änderungen invalidieren
  den Key-Cache; die Chat-Prüfung lädt Owner und Grants außerdem aktuell.
- `admin:*` bleibt Full-Admin. `user:manage` erlaubt nur User-Verwaltung und Rollen-Zuweisung;
  weitere Admin-Bereiche verwenden ihre eigenen scoped Read-/Manage-Authorities.
- Domain-Events unterscheiden `RoleCreated`/`RoleChanged`, `UserRolesChanged`,
  `AuthoritiesChanged` und `UserChanged` entsprechend der tatsächlichen Änderung.

### AUTH-5: Authorities sichtbar machen (teilweise umgesetzt)
Als User möchte ich meine Berechtigungen nachvollziehen können.
- Umgesetzt: Profil-/Login-Anzeige der effektiven Authorities und rechtabhängige Navigation.
- Eine dynamische Capability-Registry, in der Module zur Laufzeit beliebige Ressourcen-Typen
  registrieren, ist nicht vorhanden; die HTTP-Rechte-Matrix ist statisch im Code definiert.

### AUTH-6: API-Key erstellen (umgesetzt)
Als User möchte ich API-Keys mit einem Subset meiner Modell-Rechte erstellen.
- Akzeptanz: Key wird genau einmal im Klartext angezeigt; gespeichert wird nur der Hash;
  Pfad `sk-llmp2-<prefix>-...`; Pflicht: Name; optional Expiry, Modell-Whitelist, RPM und TPM.
- Default der Developer-UI: alle aktuell verfügbaren Owner-Modelle. Eine explizite Teilmenge
  wird gegen den aktuellen Owner-Katalog validiert. `key:manage` ist erforderlich.
- **Gestrichen:** IP-Scopes sind keine Anforderung mehr.

### AUTH-7: API-Keys auflisten & widerrufen (umgesetzt)
Als User möchte ich meine Keys auflisten und verlorene Keys sofort unschädlich machen.
- Akzeptanz: Revocation invalidiert den Key-Cache sofort im Prozess und wird als
  `apikey.revoked` mit Actor und Key-ID auditiert.
- Key-Manager verwalten eigene Keys; `admin:*` darf alle Keys listen und fremde Keys
  widerrufen. Fremd-Zugriff ohne diesen Bypass wird mit 403 abgelehnt.
- **Gestrichen:** Key-Rename ist nicht mehr Bestandteil der Story; AUTH-7 bleibt List/Revoke.

### AUTH-8: LDAP-Provider (umgesetzt)
Als Admin möchte ich LDAP als Identity-Provider konfigurieren.
- Akzeptanz: Bind-Authentifizierung nur beim Login; TLS/StartTLS; Just-in-Time-Provisioning;
  Require-Group-Gate; konfigurierbares, selektives Rollen-/Authority-Mapping.
- Leere Benutzer-Passwörter werden abgelehnt. URL, Bind-DN, Bind-Passwort und Base-DN sind
  Pflicht; ein leeres Service-`BindPassword` verhindert den Provider-Start.
- Details: `docs/plan-ldap-provider.md`.

### AUTH-9: YAML-Provider (offen, optional)
Als Betreiber möchte ich optional einen initialen Admin per YAML-Datei bootstrapen.
- Derzeit nicht implementiert und kein aktueller Provider. Implementiert sind `local`, `ldap`
  und der Env-Bootstrap-Admin über `LLMP2_ADMIN_EMAIL`/`LLMP2_ADMIN_PASSWORD`.
- Falls später verfolgt: nur bei Konfiguration aktiv und nach Bootstrap deaktivierbar.

## Epic PROXY – Chat-Proxy

### PROXY-1: OpenAI-kompatible API (umgesetzt)
Als API-Client möchte ich `/v1/chat/completions` und `/v1/models` mit einem LLMP2-Key
im `Authorization: Bearer`-Header aufrufen.
- Akzeptanz: OpenAI-kompatible Response; ungültiger Key → 401; fehlende Modell-Berechtigung
  → 403. `/v1/models` berücksichtigt den aktuellen Owner, die Grants und die Key-Whitelist.

### PROXY-2: Streaming (SSE, umgesetzt)
Als API-Client möchte ich gestreamte Antworten erhalten.
- Akzeptanz: Upstream-Bytes werden unverändert durchgereicht; Client-Abbruch propagiert über
  den Request-Context. Ein inkrementeller Parser liest vollständige `data:`-Events zusätzlich
  mit, damit finale Usage-Daten auch bei über Chunk-Grenzen verteiltem JSON erfasst werden.

### PROXY-3: Provider verwalten (umgesetzt)
Als Berechtigter möchte ich Provider mit Name, Kürzel, Base-URL und Auth-Key verwalten.
- Akzeptanz: eindeutiger Name; Slug als Basis für Standard-Modellnamen; Auth-Key wird nie
  zurückgegeben (`api_key_set`) und nicht in Event-Payloads geschrieben; Hot-Reload.
- Lese- und Verwaltungsverhalten sind über `provider:read`/`provider:manage` getrennt.

### PROXY-4: Modelle onboarden (umgesetzt)
Als Berechtigter möchte ich pro Provider Modelle unter einem öffentlichen Namen anbieten.
- Akzeptanz: Upstream-Name und öffentlicher Name (Default `kürzel/upstream-name`); öffentlicher
  Name eindeutig. `model:read`/`model:manage` steuern Lese- und Verwaltungszugriff.

### AUTH-ROLES: Rollenbasierte Modell-Freigabe (umgesetzt)
Als Admin möchte ich Rollen mit Name und Authorities anlegen, ihnen Provider, Modelle oder
Router freigeben und Nutzern zuweisen.
- Akzeptanz: Auth speichert keine Ressourcen-IDs; Grants (`provider | model | virtual_model`)
  liegen keyed by opaker Rollen-ID im Proxy. Nutzer ohne passende Grants sehen keine Modelle;
  `admin:*` ist der Full-Admin-Fall. `model:*` ersetzt keine Ressourcen-Grants.
- Key-Whitelist bleibt zusätzlich erhalten und wird bei jeder Chat-Nutzung gegen den aktuellen
  Owner und dessen Grants geprüft. Rollen-/Grant-Änderungen invalidieren den Key-Cache.
- Details: `docs/plan-rollenbasierte-modellfreigabe.md`.

### PROXY-4b: Virtuelle Modelle (Router, umgesetzt)
Als Admin möchte ich mehrere Modelle unter einem öffentlichen Router-Namen bündeln.
- Akzeptanz: Round-Robin; Failover bei Transportfehler, 429 und 5xx über maximal drei
  Kandidaten; öffentlicher Name eindeutig gegenüber Modellen und Routern – beim Anlegen und
  Update in beide Richtungen. Freigabe über Rollen-Grants.
- Akzeptanz Sticky Sessions (Option `sticky` am Router): Der Einstiegskandidat wird
  deterministisch aus dem Session-Key gehasht (`X-Session-Id`-Header, Fallback API-Key-ID),
  ohne persistierten Zustand; gleiche Session trifft wiederholt dasselbe Mitglied
  (Provider-Prompt-Caches), Failover auf die nächsten Kandidaten bleibt bestehen.
- Usage zeigt das tatsächlich verwendete Modell und den Provider; eine Router-Dimension in
  Stats ist offen (STATS-2).

### PROXY-5: Load Balancing & Failover (umgesetzt)
Als Admin möchte ich, dass bei Upstream-Fehlern automatisch der nächste Kandidat versucht wird.
- Akzeptanz: 5xx/Timeout/429 → Retry/Fallback; Health-Status je Modell sichtbar;
  `stable` vor `unstable`, `down` nur als einzelne Half-Open-Probe nach Cooldown.

### PROXY-6: Throttling (umgesetzt)
Als Admin möchte ich Rate-Limits (RPM/TPM) pro Key und RPM pro Provider setzen.
- Akzeptanz: gleitendes Ein-Minuten-Fenster im Memory; Limit-Überschreitung → 429 mit
  `Retry-After`; `0` bedeutet unbegrenzt. Die Developer-UI kann Key-RPM/TPM setzen.

### PROXY-7: Modell-Whitelist pro Key erzwingen (umgesetzt)
Als Key-Besitzer akzeptiere ich, dass mein Key nur ein freigegebenes Modell-Subset nutzen kann.
- Akzeptanz: Whitelist wird beim Erstellen validiert, beim Key-Check mit aktuellen
  Owner-Modellen geschnitten und bei `CanUseModel` erneut gegen aktuelle Authorities/Grants
  geprüft. Entzogene Owner-Rechte gelten auch für gecachte Key-Kontexte.

### PROXY-8: Usage-Event pro Request (umgesetzt)
Als Betreiber möchte ich pro Request ein Usage-Event ohne Blockierung des Datenwegs.
- Akzeptanz: Event enthält Key-ID, pseudonyme User-ID, tatsächliches Modell/Provider/Upstream,
  Tokens, Latenz, Status, Stream-Flag und Timestamp, aber keine E-Mail. Event-Verlust bei
  vollem Channel ändert das Antwortverhalten nicht. SSE-Usage wird mit erfasst.

### PROXY-9: Embeddings (offen, optional)
`/v1/embeddings` ist eine mögliche spätere Erweiterung. Der Endpunkt ist derzeit nicht
implementiert und nicht Teil der aktuellen OpenAI-kompatiblen API.

## Epic STATS – Usage Stats

### STATS-1: Eigene Usage sehen (umgesetzt)
Als User möchte ich Token-Verbrauch, Kosten und Performance meiner Nutzung einsehen.
- Akzeptanz: `/api/stats` filtert ohne `stats:all` auf die eigene pseudonyme User-ID;
  Default-Zeitraum ist 7 Tage. Eine Aufschlüsselung pro Key ist offen (STATS-2/STATS-4).

### STATS-2: Globale Usage sehen (teilweise umgesetzt, Dimensionen offen)
Als Admin möchte ich die Usage aller User sehen, um Kapazität und Kosten zu steuern.
- Umgesetzt: `stats:all` hebt den User-Filter auf; Gruppierung nach `model`, `user` und
  `provider` sowie Zeitbucket.
- **Offen:** Gruppierung nach Key und virtueller Gruppe/Router. Die User-Dimension verwendet
  pseudonyme IDs statt E-Mail-Adressen.

### STATS-3: Zeitaggregation (umgesetzt on demand, Performance offen)
Als Nutzer der Monitoring-App möchte ich zwischen Stunde/Tag/Woche/Monat wechseln.
- Umgesetzt: Die Rohdaten werden bei jeder Abfrage on demand in den gewählten Bucket
  aggregiert.
- **Offen:** vorberechnete/materialisierte Rollups und das frühere Ziel „Abfragen < 500 ms“.
  Beides ist kein aktueller Ist-Zustand und kein garantiert erfülltes Akzeptanzkriterium.

### STATS-4: Kosten-Tracking (teilweise umgesetzt)
Als Admin möchte ich eine persistente Preis/Token-Tabelle je Modell pflegen.
- Umgesetzt: Preise liegen in `stats.db`, werden beim Start geladen und per PUT aktualisiert.
  Für jeden Usage-Record wird anhand seines eigenen Modells und der aktuell hinterlegten
  Prompt-/Completion-Preise ein Kostenbetrag berechnet; die Beträge werden in den Aggregaten
  summiert. Records und Kosten überleben einen Restart.
- **Offen:** Gruppierung/Kosten pro Key und Router sowie eine eigene Request-Kosten-API und
  eine Preis-Historie. Die Berechnung verwendet nicht ein einziges Gruppenmodell für alle
  Records, sondern den Modellpreis jedes einzelnen Records.

### STATS-5: Basis-Performance-Kennzahlen (umgesetzt, Umfang beschränkt)
Als Admin möchte ich die tatsächlich vorhandenen Latenz- und Fehlerkennzahlen sehen.
- Akzeptanz: durchschnittliche Latenz in ms und Anzahl der Responses mit Status ≥ 400 pro
  Aggregat.
- **Gestrichen:** Latenz-Verteilungen, Fehlerquoten und Upstream-/Router-Monitoring aus der
  ursprünglichen Story sind keine verbindlichen Anforderungen mehr.

## Epic FE – Frontends (Lit-Element-SPAs)

### FE-1: Login-App (`/`, umgesetzt)
Als Besucher möchte ich Login/Logout und eine Navigation zu den für mich sichtbaren Apps.
- Akzeptanz: Apps ohne passende Berechtigung werden nicht verlinkt. `model:use`, `key:manage`
  und `stats:own` allein zeigen keinen Admin-Link; scoped Admin-Rechte oder `admin:*` schon.

### FE-2: Developer-App (`/developer`, umgesetzt)
Als User möchte ich Keys erstellen, Modell-Zuweisungen vornehmen, verfügbare Modelle listen
und einen Chat-Test ausführen.
- Akzeptanz: Default alle mir erlaubten Modelle; optional explizite Teilmenge, Expiry, RPM und
  TPM mit Validierung. `GET /api/models` liefert den aktuellen Owner-Katalog (`key:manage`).
  Chat-Test nutzt dieselbe öffentliche API einschließlich SSE.

### FE-3: Admin-App (`/admin`, umgesetzt mit scoped Rechten)
Als Berechtigter möchte ich Upstreams, virtuelle Gruppen, Users und Rollen verwalten.
- Akzeptanz: Tabs und Load-Jobs richten sich nach den scoped Authorities. Read-only-Benutzer
  sehen keine Create-/Update-/Delete-Formulare ohne die jeweilige Manage-Authority;
  `admin:*` darf alles. Das Backend bleibt maßgeblich.

### FE-4: Monitoring-App (`/usage`, umgesetzt im aktuellen Umfang)
Als User/Admin möchte ich Diagramme (Token, Kosten, Latenz) mit Filtern sehen.
- Akzeptanz: Datenumfang entspricht eigenen Daten oder `stats:all`; Dimensionen `model`,
  `user`, `provider`; Buckets Stunde/Tag/Woche/Monat. Key-/Router-Filter sind offen.

### FE-5: Geteilte Session über Apps (umgesetzt)
Als User möchte ich zwischen den Apps wechseln, ohne mich neu einzuloggen.
- Akzeptanz: ein opakes Session-Cookie für alle Pfade; nur Hash in SQLite; 401 → Redirect auf `/`.

### FE-6: Gemeinsames Design-System (umgesetzt)
Als Entwickler möchte ich ein gemeinsames Atomic-Design-Package nutzen.
- Akzeptanz: gemeinsame Komponenten und Authority-Helfer unter `web/packages/design-system`.
  Auslieferung als native Browser-ES-Module mit Import-Maps und vendored Lit, ohne
  Vite/npm-Build. Ein unabhängiger Vite-Build pro App ist keine Anforderung mehr.

## Epic OPS – Betrieb

### OPS-1: Konfiguration & Secrets (umgesetzt)
Als Betreiber möchte ich Upstream-Keys und Provider-Konfiguration über Umgebung verwalten,
damit keine Secrets im Code liegen.
- Akzeptanz: Env-Konfiguration; Provider-Auth-Keys und LDAP-Bind-Passwort werden nicht in
  Events oder API-Responses ausgegeben. Optionale Root-CAs für Upstream-HTTPS und LDAP.

### OPS-2: Health & Readiness (umgesetzt)
Als Betreiber möchte ich `/healthz` und `/readyz` für Orchestrierung.

### OPS-3: Persistenz und Event-Logging (teilweise umgesetzt, Replay offen)
Als Betreiber möchte ich Domain-Events in eigenen SQLite-Stores und mutable Leseprojektionen.
- Umgesetzt: Append/Load/All/Anonymisierung, Event-Retention sowie Auth-/Proxy-Projektionen.
  Stats, Preise und Audit werden persistent geladen; IDs bleiben nach Reopen eindeutig.
- **Offen:** vollständiger Event-Replay, Snapshots, Domain-Event-Schema-Versionen und
  automatischer Neuaufbau aller Projektionen. Die Story darf nicht als komplettes Event
  Sourcing mit diesen Features beschrieben werden.
- **Gestrichen:** NATS als verbindlicher Produktiv-Bus. Der In-Memory-Bus ist das aktuelle
  verbindliche Modell.

### OPS-4: Audit-Trail (umgesetzt)
Als Admin möchte ich sicherheitsrelevante Events persistent nachverfolgen.
- Akzeptanz: Login, Key-Erstellung/Revocation, Rollen- und Admin-Änderungen werden als
  Audit-Einträge in `stats.db` gespeichert und beim Start geladen. `apikey.revoked` enthält
  Actor und Key-ID und ist per HTTP-Test abgesichert.
- `audit:read` steuert den Zugriff. Das Anzeige-`limit` ist getrennt von der Retention;
  Default Audit-Retention 90 Tage, per `LLMP2_AUDIT_RETENTION` konfigurierbar.

### OPS-5: Tatsächliche Löschung sensitiver Daten und Retention (umgesetzt)
Als Betroffener/Admin möchte ich, dass personenbezogene und geheime Daten gelöscht oder
anonymisiert werden.
- Akzeptanz: Credentials, Sessions und API-Key-Lookups werden physisch gelöscht; Auth-Events
  werden beim User-Delete anonymisiert. Usage-Events/Records enthalten keine E-Mail.
- Die Admin-User-API löscht Usage-Daten zusätzlich in SQLite, Memory und JSONL und
  anonymisiert Audit-Akteure. Ein persistenter `erased_users`-Tombstone blockt verspätete
  Events; Tombstones haben derzeit keine eigene zeitbasierte Cleanup-Regel.
- Retention: Usage-Rohdaten 30 Tage, Audit- und Domain-Events 90 Tage (jeweils per Env
  änderbar, `0` deaktiviert). Usage/Audit beim Start und stündlich, Domain-Events beim Setzen
  und Append. Abgelaufene Sessions werden entfernt.

## Modell-Health (stable / unstable / down)

### HEALTH-1: Health-Tracker (umgesetzt)
Als Betreiber möchte ich, dass jedes Upstream-Ergebnis den Modell-Status aktualisiert.
- Akzeptanz: 2 Fehler in Folge oder ≥ 30 % Fehlerquote bei mindestens 5 Samples → `unstable`;
  standardmäßig 5 Fehler in Folge → `down`; `unstable` → `stable` nach 10 Erfolgen oder
  < 10 % Fehlerquote bei mindestens 10 Samples.
- Feedback kommt synchron aus `dispatch`, nicht aus einem Usage-Event-Abo. Nach Cooldown ist
  genau eine Half-Open-Probe erlaubt; Erfolg → `unstable`, Misserfolg → neuer Cooldown.
- Transition-Events enthalten vollständig `From`, `To`, `Reason`, `At`, werden auf dem Bus
  publiziert und im Event-Store persistiert. Die SQLite-Projection hält Status und
  `updated_at`; Zähler starten nach Restart frisch.

### HEALTH-2: Status-API + Admin-UI (umgesetzt)
Als Berechtigter möchte ich den Status aller Modelle sehen und zurücksetzen.
- Akzeptanz: `GET /api/admin/health` (`health:read`), Reset (`health:manage`) mit Audit;
  Badges in Modell-Tabelle und Router-Mitgliedern.
- Jeder Reset leert Fenster, Consecutive-Zähler, Cooldown und Probe-Zustand – auch bei
  bereits `stable`. Ein Health-Event entsteht nur bei tatsächlichem Statuswechsel.

### HEALTH-3: Statusbewusstes Routing (umgesetzt)
Als Nutzer möchte ich, dass gesunde Modelle bevorzugt und `down`-Modelle übersprungen werden.
- Akzeptanz: `stable` vor `unstable`; `down` nur als einzelne Half-Open-Probe; All-down-Pfad
  → 503 `model_unavailable`; Failover über maximal drei Kandidaten bleibt erhalten.

### Health-Konfiguration (umgesetzt)
`LLMP2_HEALTH_WINDOW=20`, `LLMP2_HEALTH_FAILS_DOWN=5`, `LLMP2_HEALTH_FAIL_RATE=0.3`,
`LLMP2_HEALTH_SUCCESSES_STABLE=10` und `LLMP2_HEALTH_COOLDOWN=30s` sind die Defaults.
Ungültige Werte fallen auf Defaults zurück; die Fail-Rate muss > 0 und ≤ 1 sein.

### HEALTH-4: Synthetische Probes (gestrichen)
Timer-getriebene minimale Chat-Anfragen für Modelle ohne Traffic sind keine Anforderung mehr.
Recovery bleibt ausschließlich request-getrieben.
