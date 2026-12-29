# Rollenbasierte Modell-Freigabe

Ziel: Modelle (echte wie virtuelle) und ganze Provider lassen sich **Rollen** zuordnen.
Ein User sieht und nutzt nur die Modelle, die seine funktionalen Authorities, die Grants
seiner Rollen und gegebenenfalls die Key-Whitelist gemeinsam erlauben.

## 1. Domänenmodell (implementiert)

### Rolle im Auth-Modul

```text
Role {
  ID           string
  Name         string    // eindeutig, z.B. "Projekt_x", "Entwickler"
  Authorities  []string  // funktionale Rechte, z.B. "model:use", "price:read"
  CreatedAt    time.Time
}
```

- Das Auth-Modul speichert **keine Ressourcen-IDs** für Modelle, Provider oder Router.
  Authorities wie `model:use` oder `model:read` sind funktionale Rechte und keine
  Ressourcen-Zuordnung.
- `EffectiveAuthorities` vereinigt die direkten Authorities des Users mit denen aller
  zugewiesenen Rollen. Rollen-Hierarchien gibt es nicht.
- Domain-Events: `RoleCreated`, `RoleChanged` und `RoleRemoved` am Aggregat `role`.
  Create und Change enthalten Name und Authorities; beim Anlegen wird `RoleCreated`, beim
  Update `RoleChanged` geschrieben.
- User-Rollen werden über `UserRolesChanged` am User-Aggregat protokolliert. Direkte
  Authorities verwenden weiterhin `AuthoritiesChanged`; Änderungen an E-Mail, Provider oder
  ExternalID verwenden `UserChanged`. Der Store schreibt nur Events für tatsächlich
  geänderte Felder.

### Ressourcen-Zuordnung im Proxy-Modul

```text
RoleGrant {
  RoleID     string
  Resources  []ResourceRef
}

ResourceRef {
  Type  string  // "provider" | "model" | "virtual_model"
  ID    string  // provider_id / model_id / virtual_model_id
}
```

- Der Proxy speichert, welche Ressourcen eine Rollen-ID freigibt, aber keine Rollennamen
  oder Nutzer. Auth speichert, welcher User welche Rollen-ID und welche funktionalen
  Authorities hat.
- Der Join passiert über den Model-Catalog-Hook zur Laufzeit.

### Besitz der Daten

- **Auth-Modul:** Rollen (Name + Authorities), User, direkte Authorities und User-Rollen.
- **Proxy-Modul:** Ressourcen-Inventar und RoleGrants (Rollen-ID → Ressourcen).

## 2. Berechnung der nutzbaren Modelle (Effective Models)

```
effectiveModels(user) =
  wenn keine der Authorities model:use, model:* oder admin:* vorhanden ist: leere Menge
  wenn admin:*: alle öffentlichen, aktivierten Modell-/Router-Namen
  sonst: Vereinigung der Ressourcen aus allen RoleGrants der User-Rollen

provider       → alle enabled Modelle dieses Providers (öffentliche Namen)
model          → dieses Modell (öffentlicher Name), falls enabled
virtual_model  → dieser Router (öffentlicher Name), falls enabled
```

- Ein Provider-Grant wirkt automatisch auch auf später onboardete Modelle des Providers.
- `model:*` ist ein funktionaler Wildcard und ersetzt keine Ressourcen-Grants. Nur `admin:*`
  umgeht die Rollen-Grants beim Modell-Katalog.
- Ein Router-Grant gibt nur den öffentlichen Namen des Routers frei, nicht automatisch seine
  Member. Für direkte Member-Aufrufe ist ein Modell- oder Provider-Grant nötig.
- Nutzer ohne passende Rolle sehen keine Modelle; der Bootstrap-Admin mit `admin:*` sieht alle.
- Die alten `AllowedGroups`- und `group:<name>`-Pfade sind entfernt.

### Enforcement und Key-Whitelist

- `/v1/models` und `POST /v1/chat/completions` verwenden dieselbe aktuelle Prüfung.
- Eine leere Key-Whitelist bedeutet alle derzeit für den Owner nutzbaren Modelle. Eine
  nicht-leere Whitelist muss eine Teilmenge davon sein und wird beim Erstellen validiert.
- `CheckKey` schneidet eine gespeicherte Whitelist mit den aktuellen Owner-Modellen. Beim
  Chat prüft `CanUseModel` zusätzlich den aktuell geladenen Owner, seine effektiven
  Authorities und die aktuellen Grants. Ein alter Cache-Eintrag kann entzogene Rechte daher
  nicht weiter verlängern.
- User-, Rollen-, Authority- und RoleGrant-Änderungen invalidieren den Key-Cache zusätzlich.

## 3. Schnittstellen (implementiert)

### Admin-API

| Route | Berechtigung | Zweck |
|---|---|---|
| `GET /api/admin/roles` | `role:read` oder `user:manage` | Rollen für Verwaltung beziehungsweise Zuweisung listen |
| `POST /api/admin/roles`, `PUT/DELETE /api/admin/roles/{id}` | `role:manage` | Rollen mit Name und Authorities anlegen/ändern/löschen |
| `GET /api/admin/roles/{id}/grants` | `role:read` | Ressourcen-Zuordnung lesen |
| `PUT /api/admin/roles/{id}/grants` | `role:manage` | Ressourcen-Zuordnung setzen |
| `GET /api/admin/inventory` | `role:read` | Ressourcen-Inventar des Proxy lesen |
| `PUT /api/admin/users/{id}/roles` | `user:manage` | Rollen eines Users setzen; unbekannte IDs ablehnen |

`admin:*` ist jeweils ein Full-Admin-Bypass. Die HTTP-Schicht schreibt Audit-Einträge für
Änderungen; diese sind von den Domain-Events im Auth-/Proxy-Event-Store zu unterscheiden.

### Interne Verträge

- `auth.Service.SetModelCatalog(fn)` registriert den Catalog-Resolver des Proxy.
- `ConfigService.OnChange` invalidiert bei RoleGrant-Änderungen den Auth-Key-Cache.
- `auth.Service.CanUseModel` bleibt der Enforcement-Punkt für den einzelnen Modellnamen.

## 4. UI (Admin-SPA, implementiert)

1. Tab **„Rollen“** (`role:read`):
   - Rollen mit Name und Authorities anzeigen.
   - Bei `role:manage` Rollen anlegen, Authorities ändern, löschen und Ressourcen als
     Provider-/Modell-/Router-Checkboxen zuordnen.
2. Tab **„Users“** (`user:manage`):
   - Rollen per Multi-Checkbox zuweisen; dafür darf die Rollenliste gelesen werden.
   - Direkte Authorities bleiben ein separates Feld.
3. Read-only-Benutzer sehen keine Verwaltungsformulare ohne die passende Manage-Authority.
4. Hinweistext: Modell-Nutzung erfordert funktionale Authorities und Rollen-Grants;
   `admin:*` ist der Full-Admin-Fall.

## 5. Event-Logging und offene Punkte

Implementiert ist das Anhängen der oben genannten Domain-Events neben den mutable
SQLite-Projektionen. **Nicht implementiert und weiterhin offen (OPS-3)** sind ein
vollständiger Replay der Aggregate, Snapshots, Schema-Versionierung und ein automatischer
Neuaufbau der Projektionen aus dem Event-Store.

Bewusst entschieden:

- Keine Rollen-Vererbung (YAGNI).
- API-Keys werden weiterhin über eine Modell-Whitelist statt über Rollen pro Key beschränkt.
- Der alte Gruppen-Pfad wurde ohne parallele Migration entfernt.
