# Plan: Rollenbasierte Modell-Freigabe

Ziel: Modelle (echte wie virtuelle) und ganze Provider lassen sich **Rollen**
zuordnen. Ein User sieht und nutzt nur die Modelle, die über mindestens eine
seiner Rollen freigegeben sind.

## 1. Domänenmodell

### Rolle (neues Aggregate im Auth-Modul)

```
Role {
  ID   string
  Name string  // eindeutig, z.B. "Projekt_x", "Entwickler"
}
```

- **Das Auth-Modul kennt keine Modelle, Provider oder virtuellen Modelle.**
  Eine Rolle ist nur ein benanntes Set-Mitgliedschafts-Objekt.
- Event-Sourcing: `RoleCreated`, `RoleChanged` (Umbenennung), `RoleRemoved`
  als Aggregate `role`. Keine Geheimnisse in Payloads.
- User bekommt Rollen: `UserRolesChanged` am User-Aggregat
  (`user.Authorities` bleibt für funktionale Rechte; neue Liste `user.RoleIDs`).

### Ressourcen-Zuordnung (Aggregate im Proxy-Modul)

```
RoleGrant {
  RoleID   string        // opake Rollen-ID aus dem Auth-Modul
  Resources []ResourceRef
}

ResourceRef {
  Type string  // "provider" | "model" | "virtual_model"
  ID   string  // provider_id / model_id / virtual_model_id
}
```

- Der Proxy speichert, **welche Ressourcen eine Rollen-ID freigibt** – er
  kennt weder Rollennamen noch Nutzer. Das Auth-Modul speichert, **welcher
  User welche Rollen-ID hat** – es kennt keine Ressourcen. Der Join passiert
  zur Laufzeit im Catalog-Hook (User-Objekt enthält RoleIDs).

### Besitz der Daten

- **Auth-Modul**: Rollen (Name) + User-Rollenzuordnung.
- **Proxy-Modul**: Ressourcen-Inventar + RoleGrants (Rollen-ID → Ressourcen).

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
| `GET/POST /api/admin/roles` | Rollen listen/anlegen (nur Name) |
| `PUT/DELETE /api/admin/roles/{id}` | Rolle umbenennen / löschen |
| `GET /api/admin/roles/{id}/grants`, `PUT` | Ressourcen-Zuordnung der Rolle (Proxy) |
| `GET /api/admin/inventory` | Ressourcen-Inventar des Proxy für die UI |
| `PUT /api/admin/users/{id}/roles` | Rollen eines Users setzen |

Audit-Events für alle Änderungen. Nach Rollen-/User-Rollen-Änderungen wird der
Key-Cache invalidiert (bereits vorhanden: `OnKeyRevoked`-Mechanismus wird
generalisiert zu „InvalidateKeyCache").

### Interne Verträge

- `auth.Service.SetModelCatalog(fn)` bleibt der Enforce-Punkt; das fn erhält
  den User (mit RoleIDs) und löst im Proxy-Config auf:
  `ResolveRoleModels(user.RoleIDs)`.
- Entschieden: keine Rollen-Hierarchie; keine Gruppen-Migration (Gruppen-Pfad
  wird hart entfernt); Key-Whitelist bleibt die Feinsteuerung pro Key – bei
  jedem Request wird geprüft, ob das Modell (noch) erlaubt ist.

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
