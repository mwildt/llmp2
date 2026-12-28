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
	ListUsers() []User
	CountUsers() int

	SaveKey(k APIKey) error
	GetKeyByHash(hash string) (APIKey, bool)
	GetKey(id string) (APIKey, bool)
	ListKeysByOwner(ownerID string) []APIKey
	ListKeys() []APIKey

	SaveSession(s Session) error
	GetSession(token string) (Session, bool)
	DeleteSession(token string)
}
