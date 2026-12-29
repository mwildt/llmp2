package auth

// Store is the persistence contract of the authentication module. The MVP ships
// an in-memory implementation; a SQLite/Postgres store can be added behind the
// same interface without touching service code.
type Store interface {
	CreateUser(u User) error
	UpdateUser(u User) error
	DeleteUser(id string) error
	GetUser(id string) (User, bool)
	GetUserByEmail(email string) (User, bool)
	GetUserByExternalID(provider, externalID string) (User, bool)
	ListUsers() []User
	CountUsers() int

	SaveKey(k APIKey) error
	GetKeyByHash(hash string) (APIKey, bool)
	GetKey(id string) (APIKey, bool)
	ListKeysByOwner(ownerID string) []APIKey
	ListKeys() []APIKey

	SaveRole(r Role) error
	DeleteRole(id string) error
	GetRole(id string) (Role, bool)
	GetRoleByName(name string) (Role, bool)
	ListRoles() []Role

	SaveSession(s Session) error
	GetSession(token string) (Session, bool)
	DeleteSession(token string)
}
