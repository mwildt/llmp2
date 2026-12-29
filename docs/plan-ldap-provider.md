# Plan: LDAP-Provider (Bind-Auth, TLS, Gruppen-Gate, Rollen-Mapping)

> **Umsetzungsstand:** implementiert (Provider-Interface, LDAP-Config,
> Bind-Flow/TLS, JIT-Provisioning, selektiver Sync, Tests). Abweichungen vom
> Plan: `LLMP2_LDAP_REQUIRE_GROUP` ist semikolon-getrennt (DNs enthalten
> Kommas); optional `LLMP2_LDAP_GROUP_BASE_DN` ergänzt (Default = `BASE_DN`);
> leere Passwörter werden vor jedem Bind abgelehnt (unauthenticated bind);
> lokale Accounts authentifizieren auch bei aktivem LDAP-Provider lokal.

Ziel: LDAP als konfigurierbarer Identity-Provider gemäß **AUTH-8** und
`architecture.md` (Modul authentication). User melden sich mit ihren
Bestands-Credentials an; zugelassen werden nur Mitglieder einer konfigurierten
Gruppe; Rollen werden automatisch aus LDAP-Group-Memberships vergeben.

## 1. Ausgangslage (Ist-Zustand)

- `Service.Authenticate` (`internal/auth/service.go`) prüft E-Mail/Passwort
  gegen einen bcrypt-Hash in der SQLite-DB — genau ein Provider (`local-db`),
  hart verdrahtet, kein Strategy-Interface.
- Sessions sind lokal (24h, DB-gepersistiert), API-Keys und Events
  referenzieren die **lokale User-ID**.
- Rollen-basierte Modell-Freigabe ist bereits umgesetzt:
  `ResolveRoleModels(u.RoleIDs)` (`internal/proxy/service.go`), Rollen-Verwaltung
  über `SetUserRoles` inkl. Key-Cache-Invalidierung. Der alte `group:<name>`-Pfad
  (`UserGroups`, `internal/auth/models.go`) ist legacy und wird laut
  `plan-rollenbasierte-modellfreigabe.md` abgelöst — LDAP mappt daher auf
  **Rollen**, nicht auf `group:`-Authorities.
- Konfiguration kommt aus Env-Vars (`LLMP2_*`, `internal/core/config`).
- Login-Endpunkt: `POST /api/login` → `s.auth.Authenticate` (httpapi).

## 2. Provider-Interface (Strategy)

```go
type IdentityProvider interface {
    Authenticate(ctx context.Context, email, password string) (User, error)
}
```

- `Service` erhält ein Provider-Feld; `Authenticate` delegiert daran.
- Der bisherige bcrypt-Pfad wird zum `local-db`-Provider (Default, Verhalten
  bleibt unverändert), LDAP wird der zweite Provider.
- `POST /api/login` und der Session-Mechanismus bleiben unverändert.
- Auswahl des Providers per Config (`LLMP2_AUTH_PROVIDER=local|ldap`,
  Default `local`).

## 3. LDAP-Provider (neu: `internal/auth/ldap.go`)

Neue Dependency: `github.com/go-ldap/ldap/v3`.

### Konfiguration (Env)

| Variable | Zweck |
|---|---|
| `LLMP2_LDAP_URL` | `ldaps://host:636` (bevorzugt) oder `ldap://host:389` + StartTLS |
| `LLMP2_LDAP_BIND_DN` / `LLMP2_LDAP_BIND_PASSWORD` | Service-Account für User-/Gruppensuche |
| `LLMP2_LDAP_BASE_DN` | z.B. `ou=users,dc=example,dc=com` |
| `LLMP2_LDAP_USER_FILTER` | Default `(uid={0})`; `{0}` = Login-Name (escaped). AD: `(sAMAccountName={0})` |
| `LLMP2_LDAP_REQUIRE_GROUP` | Gruppen-DN (Liste möglich); nur Mitglieder dürfen sich einloggen |
| `LLMP2_LDAP_GROUP_MODE` | `memberOf` (Default) oder `member` (Gruppensuche über `member=<user-dn>`) |
| `LLMP2_LDAP_ROLE_MAPPINGS` | Paare `<gruppen-dn>=<rollenname>`, separiert durch `;` |
| `LLMP2_LDAP_AUTHORITY_MAPPINGS` | Paare `<gruppen-dn>=<authority>`, z.B. auf `admin:*`; default leer |
| `LLMP2_LDAP_CA_FILE` | Eigene CA für die Server-Zertifikatsprüfung (Default: System-CA) |
| `LLMP2_LDAP_START_TLS` | StartTLS am 389er-Port |
| `LLMP2_LDAP_TLS_SKIP_VERIFY` | Zertifikatsprüfung aus (nur Dev!) |

### Bind-Flow (pro Login, kein Bind pro Request)

1. Connect mit TLS (ldaps) bzw. StartTLS, Zertifikat gegen CA prüfen.
2. **Service-Bind** mit `BIND_DN`/`BIND_PASSWORD`.
3. User über `USER_FILTER` suchen → User-DN; Gruppen-Memberships auflösen
   gemäß `GROUP_MODE` (`memberOf`-Attribut oder Gruppensuche über
   `member=<user-dn>`). Nur direkte Memberships, keine Nested Groups.
4. **Gruppen-Gate:** Ist `REQUIRE_GROUP` konfiguriert und der User in keiner
   der Gruppen Mitglied → Login ablehnen (`ErrInvalidCredentials`, damit keine
   User-Existenz preisgegeben wird).
5. **User-Bind** mit User-DN + eingegebenem Passwort → Credentials verifiziert.
6. Rollen- und Authority-Mapping anwenden (Abschnitt 5), User lokal
   provisionieren/synchronisieren (Abschnitt 4).
7. Lokale Session ausstellen (bestehender Mechanismus, 24h).

### TLS

- `ldaps://` (Port 636) ist der bevorzugte Modus; StartTLS optional.
- Server-Zertifikat wird gegen System-CA oder `LLMP2_LDAP_CA_FILE` geprüft.
- `TLS_SKIP_VERIFY` nur explizit für Dev-Umgebungen, mit Warn-Log beim Start.
- Bind-Passwort nur aus Env/Secret, niemals loggen (auch nicht im Fehlerfall).

## 4. Persistenz: Just-in-Time-Provisioning

LDAP-User werden beim ersten erfolgreichen Login **als lokaler User in der
bestehenden SQLite-DB angelegt** und bei jedem Login synchronisiert.

Begründung:

- API-Keys, Sessions und Events hängen an der lokalen `UserID` — ohne lokale
  Persistenz müssten all diese Beziehungen neu designed werden.
- RBAC und Admin-User-Verwaltung brauchen lokal querybare User.
- Entspricht der Doku-Vorgabe: „Session danach lokal, kein Bind pro Request".

Modell-Erweiterung `User` (models.go):

```
User {
  ...
  Provider   string  // "local" | "ldap"
  ExternalID string  // LDAP-DN des Users (bei Provider "ldap")
}
```

- `PasswordHash` bleibt bei LDAP-Usern leer; ein lokaler Passwort-Login für
  diese User wird abgelehnt (Provider-Mismatch → `ErrInvalidCredentials`).
- Matching beim Login: über `ExternalID` (DN), fallback Login-Name/E-Mail.
- **Synchronisation bei jedem Login ist selektiv** (entschieden, Abschnitt 8):
  Nur gemappte Rollen/Authorities werden LDAP-seitig synchronisiert; lokale
  Zuweisungen ohne Mapping bleiben erhalten.
- Bei uid-Login wird die E-Mail des Users aus dem `mail`-Attribut übernommen.

## 5. Gruppen-Gate und Rollen-Mapping

- **Zulassung:** `LLMP2_LDAP_REQUIRE_GROUP` limitiert Logins auf Mitglieder
  genau dieser Gruppe(n). Das Gate greift vor dem User-Bind.
- **Rollen aus Memberships:** `LLMP2_LDAP_ROLE_MAPPINGS` mappt LDAP-Gruppen-DNs
  auf lokale **Rollen-Namen**. Beim Login:
  1. LDAP-Gruppen des Users auflösen (direkte Memberships, keine Nested Groups).
  2. Mapping anwenden → Rolle über `GetRoleByName` finden; unbekannte Namen
     werden ignoriert und im Log gewarnt (Rollen bleiben Admin-Aufgabe).
  3. **Selektiver Sync:** Nur Rollen, die in `ROLE_MAPPINGS` vorkommen, werden
     LDAP-seitig verwaltet. Neuer Rollen-Satz =
     (bisherige Rollen **ohne** die gemappten Rollen-Namen) ∪ (Rollen aus den
     Gruppen, in denen der User aktuell Mitglied ist).
  4. `SetUserRoles` mit der resultierenden Rollen-Liste aufrufen (invalidiert
     den Key-Cache).
- **Lokale Zuweisung bleibt möglich:** Admins vergeben Rollen weiterhin manuell
  (`PUT /api/admin/users/{id}/roles`). Existiert für eine Rolle **kein**
  LDAP-Mapping, wird sie beim Sync nicht angetastet und nicht automatisch
  entfernt. Umgekehrt gilt: Eine manuell vergebene Rolle, die **doch** gemappt
  ist, wird beim nächsten Login entzogen, wenn der User nicht in der Gruppe ist.
- **Authorities aus Memberships:** `LLMP2_LDAP_AUTHORITY_MAPPINGS` mappt
  Gruppen-DNs zusätzlich auf funktionale Rechte (z.B. `admin:*`); default leer.
  Gleiche selektive Sync-Regel: Nur gemappte Authorities werden LDAP-seitig
  verwaltet, alle anderen (z.B. manuell vergebene) bleiben erhalten.
- Modell-Freigabe funktioniert danach über die **bestehenden RoleGrants**
  (`ResolveRoleModels`) — keine Anpassung im Proxy-Modul nötig.

Beispiel: Rolle `Projekt_x` wird lokal zugewiesen und hat kein Mapping →
bleibt bei jedem Login erhalten. Rolle `Entwickler` ist auf
`cn=devs,ou=groups,dc=…` gemappt → wird bei Gruppenaustritt beim nächsten
Login automatisch entzogen.

## 6. Tests

- LDAP-Zugriffe hinter schmalem Client-Interface kapseln (`Search`, `Bind`,
  `Close`) → Unit-Tests mit In-Memory-Fake, kein echter LDAP-Server nötig.
- Testfälle: erfolgreicher Login inkl. JIT-Provisioning; falsches Passwort;
  User nicht in `REQUIRE_GROUP`; Rollen-Mapping beim Login, Entzug bei
  Gruppenaustritt und **Erhalt lokal vergebener Rollen ohne Mapping**
  (selektiver Sync); Authority-Mapping analog; unbekannte Rollennamen
  (Warn-Log, kein Abbruch); beide `GROUP_MODE`-Varianten; TLS-Fehler;
  Provider-Mismatch (LDAP-User vs. local-db-Login); Filter-Escaping
  (`{0}`-Substitution).

## 7. Umsetzung (Commits)

1. `feat(auth)`: Provider-Interface einziehen, `local-db` als Default
   refaktorieren (Verhalten bleibt gleich) + Tests
2. `feat(config)`: LDAP-Config in `core/config` (Env, Validierung)
3. `feat(auth)`: LDAP-Client mit TLS/StartTLS + Bind-Flow + Tests
4. `feat(auth)`: JIT-Provisioning + `User`-Erweiterung (`Provider`,
   `ExternalID`) + SQLite-Migration + Tests
5. `feat(auth)`: Require-Group-Gate + Rollen-/Authority-Mapping
   (selektiver Sync) + Tests
6. `docs`: `architecture.md` ergänzen, AUTH-8 in `user-stories.md` abhaken,
   README (Env-Variablen, Beispiele OpenLDAP/Active Directory)

## 8. Entscheidungen (mit Betreiber abgestimmt)

- **Sync-Semantik:** selektiv — nur Rollen/Authorities **mit** LDAP-Mapping
  werden bei jedem Login LDAP-seitig synchronisiert (Mitgliedschaft → vergeben,
  Austritt → entzogen). Lokal vergebene Rollen/Authorities **ohne** Mapping
  bleiben unangetastet; Admins können weiterhin manuell im Admin-UI zuweisen.
- **Admin-Rechte:** eigenes `LLMP2_LDAP_AUTHORITY_MAPPINGS` (default leer),
  mappt Gruppen-DNs auf funktionale Rechte wie `admin:*`.
- **Unbekannte Rollennamen:** ignorieren + Warn-Log, kein Auto-Anlegen.
- **Gruppenauflösung:** konfigurierbar (`LLMP2_LDAP_GROUP_MODE`), Default
  `memberOf`, Alternative `member`-Suche.
- **Nested Groups:** nein (YAGNI).
- **Login-Attribut:** Default `(uid={0})`; Doku mit Beispielen für OpenLDAP
  (`uid`) und Active Directory (`sAMAccountName`). E-Mail des Users kommt aus
  dem `mail`-Attribut.
