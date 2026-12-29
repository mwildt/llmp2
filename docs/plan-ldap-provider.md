# LDAP-Provider

> **Umsetzungsstand:** implementiert (Provider-Interface, LDAP-Config und Validierung,
> Bind-Flow/TLS, JIT-Provisioning, selektiver Sync und Tests). `LLMP2_LDAP_REQUIRE_GROUP`
> ist semikolon-getrennt, weil DNs Kommas enthalten. `LLMP2_LDAP_GROUP_BASE_DN` ist optional
> und defaultet auf `LDAP_BASE_DN`. Lokale Accounts authentifizieren auch bei aktivem LDAP
> lokal. Leere Login-Passwörter werden vor jedem Bind abgelehnt; ein leeres
> Service-Bind-Passwort (`BindPassword`) verhindert bereits das Erzeugen des Providers.

Ziel: LDAP als konfigurierbarer Identity-Provider gemäß **AUTH-8**. User melden sich mit
ihren Bestands-Credentials an; optional werden nur Mitglieder konfigurierter Gruppen
zugelassen. Rollen und funktionale Authorities können aus LDAP-Group-Memberships synchronisiert
werden.

## 1. Aktuelle Ausgangslage

- `auth.Service` besitzt einen lokalen Provider und optional einen externen
  `IdentityProvider`. Lokale Accounts werden immer lokal gegen bcrypt geprüft; unbekannte
  oder LDAP-verwaltete Logins werden an den externen Provider delegiert.
- Sessions sind opake Zufalls-Tokens mit 24 Stunden Gültigkeit. Nur ihr SHA-256-Hash liegt in
  SQLite. Nach dem Login erfolgt kein LDAP-Bind pro Request.
- API-Keys und Events referenzieren die lokale User-ID.
- Rollen enthalten Name und Authorities. Die modellbezogenen Ressourcen-Grants liegen
  getrennt im Proxy-Modul; LDAP mappt auf lokale Rollen beziehungsweise Authorities, nicht
  auf das entfernte `group:<name>`-Modell.
- Konfiguration kommt aus `LLMP2_*`-Env-Variablen (`internal/core/config`).
- Login-Endpunkt: `POST /api/login` → `s.auth.Authenticate` (httpapi).

## 2. Provider-Interface

```go
type IdentityProvider interface {
    Authenticate(ctx context.Context, login, password string) (User, error)
}
```

- `Service.Authenticate` wählt lokal oder extern anhand des vorhandenen Accounts und seines
  `Provider`-Felds.
- Der lokale Provider heißt in der Persistenz `local`; LDAP-User haben `Provider == "ldap"`.
- `POST /api/login` und der Session-Mechanismus sind provider-unabhängig.
- Auswahl per `LLMP2_AUTH_PROVIDER=local|ldap`, Default `local`. Andere Werte verhindern den
  Start. YAML ist keine implementierte Provider-Option.

## 3. LDAP-Provider (`internal/auth/ldap.go`)

Verwendete Dependency: `github.com/go-ldap/ldap/v3`.

### Konfiguration (Env)

| Variable | Zweck |
|---|---|
| `LLMP2_LDAP_URL` | **Pflicht:** `ldaps://host:636` (bevorzugt) oder `ldap://host:389` + StartTLS |
| `LLMP2_LDAP_BIND_DN` | **Pflicht:** Service-Account für User-/Gruppensuche |
| `LLMP2_LDAP_BIND_PASSWORD` | **Pflicht, nicht leer:** Passwort des Service-Accounts |
| `LLMP2_LDAP_BASE_DN` | **Pflicht:** z.B. `ou=users,dc=example,dc=com` |
| `LLMP2_LDAP_GROUP_BASE_DN` | Optional für `GROUP_MODE=member`; Default = `BASE_DN` |
| `LLMP2_LDAP_USER_FILTER` | Default `(uid={0})`; `{0}` ist Pflicht und wird escaped. AD: `(sAMAccountName={0})` |
| `LLMP2_LDAP_REQUIRE_GROUP` | Semikolon-getrennte Gruppen-DNs; nur Mitglieder dürfen sich einloggen |
| `LLMP2_LDAP_GROUP_MODE` | `memberOf` (Default) oder `member` (Gruppensuche über `member=<user-dn>`) |
| `LLMP2_LDAP_ROLE_MAPPINGS` | Semikolon-getrennte Paare `<gruppen-dn>=<rollenname>` |
| `LLMP2_LDAP_AUTHORITY_MAPPINGS` | Semikolon-getrennte Paare `<gruppen-dn>=<authority>`, z.B. `admin:*`; Default leer |
| `LLMP2_LDAP_CA_FILE` | Zusätzliche CA für LDAP; mit `LLMP2_ROOT_CA_FILE` kombinierbar |
| `LLMP2_LDAP_START_TLS` | StartTLS am `ldap://`-Port |
| `LLMP2_LDAP_TLS_SKIP_VERIFY` | Zertifikatsprüfung aus (nur Dev, Warn-Log beim Start) |

`NewLDAPProvider` validiert URL, Bind-DN, Bind-Passwort, Base-DN, User-Filter und Group-Mode.
Damit schlägt eine fehlende Service-Konfiguration beim Start fehl, statt später einen
anonymen oder ungültigen Bind zu versuchen. Mapping-Paare werden am letzten `=` geteilt,
da DNs selbst `=` enthalten.

### Bind-Flow (pro Login, kein Bind pro Request)

1. Leere Login-Namen oder Passwörter werden mit `ErrInvalidCredentials` abgelehnt.
2. Connect mit TLS (ldaps) beziehungsweise StartTLS und Zertifikatsprüfung.
3. **Service-Bind** mit `BIND_DN`/`BIND_PASSWORD`.
4. User über `USER_FILTER` suchen; der Filterwert wird mit `ldap.EscapeFilter` escaped.
5. Direkte Gruppen-Memberships auflösen (`memberOf` oder Gruppensuche über `member`).
6. **Gruppen-Gate:** Bei konfigurierten `REQUIRE_GROUP`-DNs ohne Membership ablehnen.
7. **User-Bind** mit User-DN + eingegebenem Passwort.
8. E-Mail aus `mail` übernehmen (Fallback: Login-Name), User lokal provisionieren und
   gemappte Rollen/Authorities synchronisieren.
9. Lokale opake Session ausstellen.

### TLS

- `ldaps://` ist der bevorzugte Modus; StartTLS ist optional.
- Geprüft wird gegen System-CA plus konfigurierte Root-CAs. `LLMP2_ROOT_CA_FILE` und
  `LLMP2_LDAP_CA_FILE` können kombiniert werden.
- `TLS_SKIP_VERIFY` nur explizit für Dev-Umgebungen, mit Warn-Log.
- Bind-Passwörter werden nicht geloggt.

## 4. Persistenz: Just-in-Time-Provisioning

LDAP-User werden beim ersten erfolgreichen Login als lokaler User in SQLite angelegt und bei
jedem Login synchronisiert.

```text
User {
  ...
  Provider   string  // "local" | "ldap"
  ExternalID string  // LDAP-DN des Users bei Provider "ldap"
}
```

- `PasswordHash` bleibt bei LDAP-Usern leer; der lokale Provider lehnt diese Accounts ab.
- Matching erfolgt zuerst über `Provider`/`ExternalID` (DN). Als Fallback wird die E-Mail
  verwendet, etwa nach einer DN-Änderung. Eine Kollision mit einem lokalen Account wird
  abgelehnt.
- Die Synchronisation ist selektiv: Nur gemappte Rollen/Authorities werden LDAP-seitig
  verwaltet; lokale Zuweisungen ohne Mapping bleiben erhalten.
- Bei uid-Login wird die E-Mail aus `mail` übernommen.

## 5. Gruppen-Gate sowie Rollen-/Authority-Mapping

- **Zulassung:** `LLMP2_LDAP_REQUIRE_GROUP` limitiert Logins auf Mitglieder mindestens einer
  konfigurierten Gruppe. Das Gate greift vor dem User-Bind und liefert denselben
  Credentials-Fehler wie andere ungültige Logins.
- **Rollen aus Memberships:** `LLMP2_LDAP_ROLE_MAPPINGS` mappt Gruppen-DNs auf lokale
  Rollennamen. Unbekannte Namen werden mit Warn-Log übersprungen und nicht automatisch
  angelegt. DN-Vergleiche erfolgen case-insensitiv.
- **Selektiver Rollen-Sync:** Vorhandene gemappte Rollen werden neu ausgewertet; Rollen ohne
  Mapping bleiben unverändert. Bei Gruppenaustritt wird eine gemappte Rolle beim nächsten
  Login entzogen.
- **Authorities aus Memberships:** `LLMP2_LDAP_AUTHORITY_MAPPINGS` folgt derselben selektiven
  Regel für funktionale Rechte. Nicht gemappte lokale Authorities bleiben erhalten.
- **Modell-Freigabe:** Sie erfolgt weiterhin über die aktuellen RoleGrants im Proxy-Modul.
  LDAP muss dafür keine Proxy-Tabellen kennen.
- **Manuelle Zuweisung:** Admins können Rollen weiterhin über
  `PUT /api/admin/users/{id}/roles` vergeben. Eine manuell vergebene, aber gemappte Rolle wird
  beim nächsten Login entsprechend der LDAP-Membership korrigiert.

Beispiel: Rolle `Projekt_x` hat kein Mapping und bleibt erhalten. Rolle `Entwickler` ist auf
`cn=devs,ou=groups,dc=…` gemappt und wird bei Gruppenaustritt beim nächsten Login entzogen.

## 6. Tests

- LDAP-Zugriffe hinter schmalem Client-Interface (`Bind`, `Search`, `Close`) mit
  In-Memory-Fake; kein echter LDAP-Server nötig.
- Erfolgreicher Login inkl. JIT-Provisioning; falsches und leeres Passwort; User nicht in
  `REQUIRE_GROUP`; Rollen- und Authority-Mapping inklusive Entzug und Erhalt nicht gemappter
  lokaler Zuweisungen; unbekannte Rollennamen; beide `GROUP_MODE`-Varianten; TLS-Fehler;
  Provider-Mismatch und Kollision mit lokalem Account; Filter-Escaping.
- Config-Tests: fehlendes Service-`BindPassword` wird von `NewLDAPProvider` mit
  `auth: ldap bind password required` abgelehnt; gültige Fixtures enthalten ein Passwort.

## 7. Abgestimmte Entscheidungen

- **Sync-Semantik:** selektiv – nur Rollen/Authorities mit Mapping werden bei jedem Login
  LDAP-seitig synchronisiert. Lokale Zuweisungen ohne Mapping bleiben unangetastet.
- **Admin-Rechte:** eigenes `LLMP2_LDAP_AUTHORITY_MAPPINGS` (Default leer), beispielsweise auf
  `admin:*` oder eine scoped Authority.
- **Unbekannte Rollennamen:** ignorieren + Warn-Log, kein Auto-Anlegen.
- **Gruppenauflösung:** `memberOf` (Default) oder `member`-Suche; keine Nested Groups.
- **Login-Attribut:** Default `(uid={0})`; Beispiele für OpenLDAP (`uid`) und Active Directory
  (`sAMAccountName`). E-Mail kommt aus `mail`.
- **Service-Bind:** URL, Bind-DN, Bind-Passwort und Base-DN sind Pflicht; leeres Bind-Passwort
  ist ein Startfehler.
