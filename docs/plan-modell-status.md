# Modell-Status

Ziel: Jedes onboardete Modell (Upstream-Modell) bekommt einen laufend evaluierten
Gesundheitsstatus. Der Status steuert die Routing-Reihenfolge: stabile Modelle werden
bevorzugt, instabile nachrangig verwendet und `down`-Modelle nicht geroutet – außer für
eine ausdrücklich zugelassene Half-Open-Probe.

## 1. Zustandsmodell

Zustände pro Modell (keyed by Modell-ID):

| Status | Bedeutung | Routing |
|---|---|---|
| `stable` | alles normal | normal, vor `unstable` |
| `unstable` | vereinzelt Fehler | erlaubt, aber nach `stable` |
| `down` | konfigurierte Zahl aufeinanderfolgender Fehler erreicht (Default 5) | nicht routen; nach Cooldown genau eine Probe |

Ein Request gilt als **fehlgeschlagen**, wenn ein Transportfehler (Timeout,
Verbindungsfehler) oder ein retryable Upstream-Status (429, 5xx) vorliegt – exakt die
Bedingungen, die `dispatch` als Failover wertet. Nicht-retryable Upstream-Responses
(einschließlich 4xx außer 429) zählen nicht als Health-Fehler. Ein Client-Abbruch nach einer
Upstream-Antwort wird nicht nachträglich als Health-Fehler gebucht.

## 2. Zustandsübergänge (Zähler/Fenster, im In-Memory-Tracker)

Der Tracker hält pro Modell einen Ring-Puffer der letzten N=20 Ergebnisse (konfigurierbar)
plus Zähler aufeinanderfolgender Fehler und Erfolge:

- `stable → unstable`: 2 aufeinanderfolgende Fehler **oder** Fehlerquote ≥ 30 % bei
  mindestens 5 gewerteten Requests.
- `stable/unstable → down`: standardmäßig 5 aufeinanderfolgende fehlgeschlagene Requests.
- `unstable → stable`: 10 aufeinanderfolgende Erfolge **oder** Fehlerquote < 10 % bei
  mindestens 10 gewerteten Requests.
- `down → unstable` (**Half-Open**): Nach einer Cooldown-Phase (Default 30 s) lässt
  `AcquireRoute` genau eine konkrete Probe zu. Weitere parallele Requests werden abgelehnt,
  solange `probeInFlight` gesetzt ist. Erfolg → `unstable` (nie direkt `stable`), Misserfolg
  → weiter `down` und neuer Cooldown.
- Lokaler Abbruch vor einem Upstream-Ergebnis: `CancelProbe` gibt die Probe frei, damit sie
  nicht dauerhaft blockiert bleibt.
- Manueller Admin-Reset: setzt den Status auf `stable` und leert stets Fenster,
  Consecutive-Zähler, Cooldown und Probe-Zustand – auch wenn das Modell bereits `stable`
  war. Ein Health-Transition-Event wird nur bei einem tatsächlichen Statuswechsel erzeugt;
  der HTTP-Reset erzeugt immer ein Audit-Event.

Ein Modell ohne Historie ist `stable` (optimistisch).

## 3. Architektur / Ist-Umsetzung

1. **`internal/proxy/health.go` – HealthTracker:**
   - Wertet die ihm direkt von `dispatch` gemeldeten Upstream-Ergebnisse aus. Es besteht
     **kein Abo auf Usage-Events** und keine asynchrone Health-Ableitung aus Statistikdaten.
   - Verwaltet Fenster, Consecutive-Zähler, Cooldown und Half-Open-Probe-Zustand pro Modell.
2. **Transition-Events und Projektion:**
   - Jeder tatsächliche Zustandswechsel publiziert `model.health_changed` auf dem
     In-Memory-Bus und hängt ein `ModelHealthChanged`-Event an den Proxy-Event-Store an.
   - Das Event enthält vollständig `ModelID`, `From`, `To`, `Reason` und `At`.
   - `health_projection` speichert `model_id`, `status` und `updated_at`. Beim Start wird der
     Status mit `Seed` geladen; Fenster und Consecutive-Zähler starten frisch. Die Projection
     stellt nicht den historischen Reason-/Last-Change-Anzeigewert wieder her.
3. **Nutzer-Requests sind die Proben:** Im Half-Open verwendet `dispatch` einen regulären
   Request als Probe. Synthetische oder Timer-getriebene Probes sind nicht implementiert und
   als Anforderung gestrichen (HEALTH-4).
4. **Admin-API:**
   - `GET /api/admin/health` mit `health:read` → Status, Fenster-Quote, Samples,
     Consecutive-Zähler, Cooldown, letzter Wechsel und Grund soweit im Tracker vorhanden.
   - `POST /api/admin/models/{id}/health/reset` mit `health:manage` → Reset und Audit-Event
     `model.health_reset`.
5. **Admin-SPA:** Status-Badges in der Modell-Tabelle und bei Router-Mitgliedern; der
   Reset-Button wird nur bei `health:manage` angezeigt. `admin:*` darf weiterhin alles.

## 4. Statusbewusstes Routing (implementiert)

- `dispatch` sortiert Kandidaten: `stable` vor `unstable`, `down` nachrangig und nur nach
  Cooldown als einzelne Half-Open-Probe nutzbar.
- Sind alle Kandidaten `down` und kann keine Probe gestartet werden, antwortet der
  All-down-Pfad mit `503 model_unavailable`.
- Failover bei Transportfehlern, 429 und 5xx bleibt bestehen; maximal drei Kandidaten werden
  pro Dispatch betrachtet. Health ist Vorfilterung und Priorisierung, kein Ersatz für Failover.
- Usage-Events zeigen weiterhin das tatsächlich genutzte Modell und den Provider.

## 5. User Stories

### HEALTH-1: Health-Tracker (umgesetzt)
Als Betreiber möchte ich, dass jedes Upstream-Ergebnis den Modell-Status aktualisiert.
- Akzeptanz: Zustandsmaschine wie in Abschnitt 2; direkte Rückmeldung aus `dispatch`;
  vollständige Transition-Events; Tests für Zustandsübergänge, Reset und genau eine
  Half-Open-Probe.

### HEALTH-2: Status-API + Admin-UI (umgesetzt)
Als entsprechend Berechtigter möchte ich den Status aller Modelle sehen und zurücksetzen.
- Akzeptanz: `GET /api/admin/health` (`health:read`), Reset (`health:manage`) mit Audit;
  Badges in Modell-Tabelle und Router-Mitgliedern; Reset leert stets den gesamten
  Tracker-Zustand.

### HEALTH-3: Statusbewusstes Routing (umgesetzt)
Als Nutzer möchte ich, dass Requests möglichst an gesunde Modelle gehen und `down`-Modelle
übersprungen werden.
- Akzeptanz: `stable` vor `unstable`, `down` nur als einzelne Half-Open-Probe; Failover und
  Usage-Zuordnung zum tatsächlich verwendeten Modell bleiben erhalten.

### HEALTH-4: Synthetische Probes (gestrichen)
Timer-getriebene Chat-Anfragen für Modelle ohne Traffic sind keine Anforderung mehr.
Recovery erfolgt ausschließlich durch echte Requests nach der Cooldown-Phase.

## 6. Umgebungsvariablen (implementiert)

| Variable | Default | Bedeutung |
|---|---|---|
| `LLMP2_HEALTH_WINDOW` | `20` | Fenstergröße in Requests |
| `LLMP2_HEALTH_FAILS_DOWN` | `5` | Consecutive Failures bis `down` |
| `LLMP2_HEALTH_FAIL_RATE` | `0.3` | Fehlerquote für `unstable`; gültig > 0 und ≤ 1 |
| `LLMP2_HEALTH_SUCCESSES_STABLE` | `10` | Consecutive Successes bis `stable` |
| `LLMP2_HEALTH_COOLDOWN` | `30s` | Half-Open-Cooldown als Go-Duration |

Numerische Werte müssen positiv sein; die Fail-Rate zusätzlich höchstens `1`. Ungültige
Werte fallen auf den Default zurück. Die festen Nebenbedingungen „mindestens 5 Samples“ für
die Unstable-Quote sowie „< 10 % bei mindestens 10 Samples“ für Stable bleiben Code-Defaults
und haben keine eigenen Env-Variablen.

## 7. Umsetzungsstand

1. ✅ HEALTH-1 (Tracker, direkte Dispatch-Rückmeldung, Events, Projektion und Tests).
2. ✅ HEALTH-2 (scoped API, UI, vollständiger Reset und Audit).
3. ✅ HEALTH-3 (statusbewusstes Routing und Half-Open).
4. ❌ HEALTH-4 (synthetische Probes) – Anforderung gestrichen, nicht offen.
