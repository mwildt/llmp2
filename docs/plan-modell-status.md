# Plan: Modell-Status (stable / unstable / down)

Ziel: Jedes geonboardte Modell (Upstream-Modell) bekommt einen laufend
evaluierten Gesundheitsstatus. Der Status ist Grundlage für spätere
Routing-Entscheidungen (virtuelle Modelle/Router nutzen nur noch
stabile/instabile Mitglieder; `down` wird nicht mehr geroutet).

## 1. Zustandsmodell

Zustände pro Modell (keyed by Modell-ID):

| Status | Bedeutung | Routing (Phase 3) |
|---|---|---|
| `stable` | alles normal | normal |
| `unstable` | vereinzelt Fehler | erlaubt, aber nachrangig |
| `down` | 5 requests in Folge fehlgeschlagen | wird nicht geroutet |

Ein Request gilt als **fehlgeschlagen**, wenn Transportfehler (Timeout,
Verbindungsfehler) oder ein retryable Upstream-Status (429, 5xx) vorliegt
– exakt die Bedingungen, die `dispatch` heute schon als Failover werten.
Client-Abbrüche (`StatusClientClosedRequest`, 499) zählen **nicht** als
Fehler des Modells.

## 2. Zustandsübergänge (Zähler/Fenster, im In-Memory-Tracker)

Der Tracker hält pro Modell einen Ring-Puffer der letzten N=20 Ergebnisse
plus einen Zähler aufeinanderfolgender Fehler:

- `stable → unstable`: Fehlerquote im Fenster ≥ 30 % (bei ≥ 5 gewerteten
  Requests) **oder** 2–4 aufeinanderfolgende Fehler.
- `stable/unstable → down`: 5 aufeinanderfolgende fehlgeschlagene Requests.
- `unstable → stable`: 10 aufeinanderfolgende Erfolge **oder** Fehlerquote
  im Fenster < 10 % (bei ≥ 10 gewerteten Requests).
- `down → unstable` (**Half-Open**): Nach einer Cooldown-Phase (default 30 s)
  wird der nächste Request als Probe zugelassen. Erfolg → `unstable`
  (nie direkt `stable`), Misserfolg → zurück in `down`, Cooldown startet neu.
  Damit kommt ein Modell aus `down` nur durch echte Erfolge wieder hoch.
- Zusätzlich: manueller Admin-Reset (siehe API) setzt explizit auf `stable`
  zurück und leert die Zähler.

Ein Modell ohne jegliche Historie ist `stable` (optimistisch).

## 3. Architektur / Umsetzung

Ereignisgetrieben, passend zur bestehenden Architektur:

1. **`internal/proxy/health.go` – HealthTracker** (neu):
   - Abonniert die existierenden Usage-Events auf dem Bus
     (`usage.recorded`, inkl. `status`, Modell-ID, Provider-ID).
   - Wertet pro Modell Ergebnis aus (`success` = status < 400 bzw. 2xx/4xx
     außer retryable; `failure` = Transportfehler/429/5xx) und fährt die
     Zustandsmaschine aus Abschnitt 2.
   - Zustandswechsel werden als `ModelHealthChanged`-Events (Aggregate
     `model_health`, Entity = Modell-ID, Payload: alter/neuer Status,
     `reason` mit Zähler-Kontext) auf den Bus publiziert – damit auditierbar
     und später replaybar.
   - Cooldown/Half-Open rein zeitbasiert im Speicher; Status-Projektion
     wird zusätzlich in der bestehenden SQLite-DB gespiegelt
     (`health_projection`-Tabelle: model_id, status, updated_at), damit der
     Status einen Restart überlebt (Zähler starten danach frisch → Modell
     bleibt bis zur Neubewertung im gespeicherten Status; `down`-Modelle
     werden durch Half-Open-Proben ohnehin schnell neu bewertet).
2. **Nutzer-Requests sind die Proben.** Kein separater Background-Prober:
   Im Half-Open werden reguläre Requests als Probe gewertet. Optionaler
   späterer Zusatz: Timer-getriebene Synthetik-Probes pro `down`-Modell,
   wenn ein Modell gar kein Traffic bekommt (separates Story).
3. **Admin-API:**
   - `GET /api/admin/health` → Liste aller Modelle mit Status, Zählern
     (Fenster-Quote, consecutive failures), letztem Wechsel + Grund.
   - `POST /api/admin/models/{id}/health/reset` → manueller Reset auf
     `stable` (Audit-Event `model.health_reset`).
4. **Admin-SPA:** Status-Badge (stable = grün, unstable = gelb, down = rot)
   in der Modell-Tabelle und in den Router-Mitgliedern; Button „Reset“.

## 4. Phase 3 – Routing berücksichtigt den Status (später)

- `dispatch` sortiert Kandidaten: `stable` vor `unstable`; `down` wird
  übersprungen (außer Half-Open-Probe).
- Sind alle Mitglieder eines Routers `down` → `503` mit klarer Fehlermeldung
  (`model_unavailable`).
- Das Failover-Verhalten (max. 3 Versuche) bleibt unverändert; der Status
  ist eine *Vorfilterung und Priorisierung*, kein Ersatz für Failover.

## 5. User Stories

### HEALTH-1: Health-Tracker (Proxy-Modul)
Als Betreiber möchte ich, dass jeder Request das Ergebnis des Modells in
einem Tracker bewertet, damit der Status laufend aktuell ist.
- Akzeptanz: Zustandsmaschine wie in Abschnitt 2 (Schwellen: 5 consecutive
  → down, ≥30 % im 20er-Fenster → unstable, 10 Erfolge → stable,
  Half-Open nach 30 s Cooldown); 499/Client-Cancel zählen nicht; pro Wechsel
  wird ein `ModelHealthChanged`-Event publiziert; Einheitlich getestet
  (inkl. Zustandsübergänge down→unstable→stable).

### HEALTH-2: Status-API + Admin-UI
Als Admin möchte ich den Status aller Modelle sehen und zurücksetzen
können, damit ich Ausfälle erkenne und bewusst eingreifen kann.
- Akzeptanz: `GET /api/admin/health` (Status, Quote, consecutive failures,
  letzter Wechsel), `POST /api/admin/models/{id}/health/reset` (Audit);
  Modell-Tabelle und Router-Mitglieder zeigen Badges; nur Admin.

### HEALTH-3: Statusbewusstes Routing
Als Nutzer möchte ich, dass Requests möglichst an gesunde Modelle gehen
und `down`-Modelle übersprungen werden, damit ich weniger Fehler sehe.
- Akzeptanz: `dispatch` priorisiert stable > unstable, überspringt down
  (Half-Open-Probe ausgenommen); alle down → 503 `model_unavailable`;
  Failover (max. 3 Versuche) bleibt; Statistics/Events zeigen weiterhin
  das tatsächlich genutzte Modell.

### HEALTH-4 (optional, später): Synthetische Probes
Als Betreiber möchte ich, dass auch Modelle ohne Traffic aus `down`
zurückkommen, damit der Status nicht einfriert.
- Akzeptanz: Timer pro `down`-Modell (default 60 s) sendet minimale
  Chat-Anfrage; Ergebnis fließt in denselben Tracker.

## 6. Umgebungsvariablen (Defaults, später überschreibbar)

| Var | Default | Bedeutung |
|---|---|---|
| `LLMP2_HEALTH_WINDOW` | 20 | Fenstergröße (Anzahl Requests) |
| `LLMP2_HEALTH_FAILS_DOWN` | 5 | consecutive failures → down |
| `LLMP2_HEALTH_FAIL_RATE` | 0.3 | Quote → unstable |
| `LLMP2_HEALTH_SUCCESSES_STABLE` | 10 | Erfolge → stable |
| `LLMP2_HEALTH_COOLDOWN` | 30s | Half-Open Cooldown nach down |

## 7. Reihenfolge / Umsetzungsstand

1. ✅ HEALTH-1 (Tracker + Events + Tests) – umgesetzt.
2. ✅ HEALTH-2 (API + UI) – umgesetzt.
3. ✅ HEALTH-3 (Routing) – umgesetzt.
4. ⏳ HEALTH-4 (Synthetische Probes) – optional, offen.
