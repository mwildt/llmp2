# Plan: Rollenbasierte Modell-Freigabe

Ziel: Modelle (echte wie virtuelle) und ganze Provider lassen sich **Rollen**
zuordnen. Ein User sieht und nutzt nur die Modelle, die über mindestens eine
seiner Rollen freigegeben sind.

## 1. Domänenmodell

### Rolle (neues Aggregate im Auth-Modul)

```
Role {
  ID        string
  Name      string        // eindeutig
  Resources []ResourceRef // zugewiesene Ressourcen
}

ResourceRef {
  Type string  // "provider" | "model" | "virtual_model"
  ID   string  // provider_id / model_id / virtual_model_id
}
```

- Rolle = reine Zuordnungsliste, keine eigenen Rechte-Strings. Funktionale
  Rechte bleiben Authorities (`admin:*`, `key:manage`, `stats:all`, `model:use`).
- Event-Sourcing: `RoleCreated`, `RoleChanged` (Ressourcen geändert), `RoleRemoved`
  als Aggregate `role`. Keine Geheimnisse in Payloads (Rollen enthalten keine).
- User bekommt Rollen: `RoleAssigned`/`RoleRemoved` am User-Aggregat
  (`user.Authorities` bleibt für funktionale Rechte; neue Liste `user.RoleIDs`).

### Besitz der Daten

- **Auth-Modul** besitzt Rollen und User-Rollenzuordnung.
- **Proxy-Modul** besitzt das Ressourcen-Inventar (Provider, Modelle,
  virtuelle Modelle). Dem Auth-Modell sind die IDs opak; es speichert nur
  `(type, id)`-Referenzen.

## 2. Berechnung der nutzbaren Modelle (Effective Models)

Der Proxy kennt das Inventar, das Auth-Modul die Rollen eines Users.
Auflösung im bestehenden Catalog-Hook (keine neue Abhängigkeitsrichtung):

```
effectiveModels(user) =
  für jede Rolle r des Users:
    für jede ResourceRef in r.Resources:
      "provider"       → alle enabled Modelle dieses Providers (öffentl. Namen)
      "model"          → dieses Modell (öffentl. Name), falls enabled
      "virtual_model"  → dieses virtuelle Modell (öffentl. Name), falls enabled
  vereinigung, gefiltert auf model:use-Authority des Users
```

- Ein Provider-Grant wirkt automatisch auch auf **später geonboardete** Modelle
  des Providers (Ressource ist der Provider, nicht der Modell-Snapshot).
- Router-Grant gibt nur den öffentlichen Namen des Routers frei, nicht
  automatisch seine Member (Member sind über den Router nutzbar, erscheinen
  aber nicht einzeln in `/v1/models`). Wer ein Member direkt nutzen will,
  braucht ein Modell- oder Provider-Grant.
- Enforced an denselben Stellen wie bisher: `/v1/models` (Key-Katalog) und
  `POST /v1/chat/completions` (`CanUseModel` auf dem Key-Whitelist-Kontext).
  API-Keys bleiben Subsets der nutzbaren Modelle des Owners – daran ändert
  sich nichts.

### Ablösung der Gruppen

- `AllowedGroups` an Modellen/virtuellen Modellen und `group:<x>`-Authorities
  werden durch Rollen **abgelöst** (einfacher Wechsel, Dev-Stadium: keine
  Datenmigration; Felder fallen weg bzw. werden ignoriert).
- Nutzer ohne Rollen (aber mit `model:use`) sehen keine Modelle mehr.
  Der Bootstrap-Admin erhält implizit alles (sein `admin:*` bypass bleibt).

## 3. Schnittstellen

### Admin-API (neu)

| Route | Zweck |
|---|---|
| `GET/POST /api/admin/roles` | Rollen listen/anlegen (Name, Resources) |
| `PUT/DELETE /api/admin/roles/{id}` | Ressourcen ändern / Rolle löschen |
| `GET /api/admin/roles/inventory` | Ressourcen-Inventar des Proxy (type, id, name) für die UI |
| `PUT /api/admin/users/{id}/roles` | Rollen eines Users setzen |

Audit-Events für alle Änderungen. Nach Rollen-/User-Rollen-Änderungen wird der
Key-Cache invalidiert (bereits vorhanden: `OnKeyRevoked`-Mechanismus wird
generalisiert zu „InvalidateKeyCache").

### Interne Verträge

- `auth.Service.SetModelCatalog(fn)` bleibt der Enforce-Punkt; das fn holt
  Rollen des Users aus dem Auth-Store und das Inventar aus dem Proxy-Config.
- `proxy.ConfigService` bekommt `Inventory() []Resource` und fällt zurück auf
  `ModelsForGroups` → neue Methode `ResolveUserModels(roleRefs []ResourceRef)`.

## 4. UI (Admin-SPA)

1. Neuer Tab **„Rollen"**:
   - Rolle anlegen (Name), Ressourcen zuordnen als Baum/Checkboxen:
     Provider (→ darunter alle Modelle), einzelne Modelle, virtuelle Modelle.
   - Rollen-Übersicht mit Ressourcen (aufgelöst zu Anzeigenamen).
2. Tab **Users**: stattAuthorities-Textfeld für Rollen ein selects
   (Multi-Checkbox der Rollen). Authorities-Feld bleibt für funktionale Rechte.
3. Hinweistext: „Modelle sind nur über Rollen nutzbar."

## 5. Umsetzung (Commits)

1. `feat(auth)`: Rollen-Aggregate + User-Rollenzuordnung (Event-Store,
   SQLite-Projektion, Service-Methoden, Cache-Invalidierung) + Tests
2. `feat(proxy)`: Inventar + `ResolveUserModels`, Katalog-Hook auf Rollen
   umstellen, Gruppen-Pfad entfernen + Tests
3. `feat(httpapi)`: Rollen-/User-Rollen-Endpoints, Audit + E2E-Test
   (User mit Rolle A sieht nur A-Modelle; Provider-Grant deckt neue Modelle ab;
   Router-Grant; User ohne Rolle → keine Modelle)
4. `feat(fe)`: Admin-SPA Tabs „Rollen" + User-Rollen-Zuweisung
5. `docs`: User Stories (AUTH-4a „Rollen mit Ressourcen", PROXY-4c „Rollen als
   Freigabe-Mechanismus"), Architektur-Doku, README

## 6. Offene Punkte (Entscheidungen)

- Soll es ein „Rollen erben Rollen"-Konzept geben? (Vorschlag: nein, YAGNI)
- Sollen API-Keys zusätzlich pro Key auf Rollen beschnitten werden können?
  (heute: Whitelist, das bleibt)
- Gruppe-Migration: hart entfernen oder eine Übergangsversion parallel?
  (Vorschlag: hart entfernen, Dev-Stadium)
