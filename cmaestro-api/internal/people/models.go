// Package people keeps who may do what: users, groups, the roles given to them,
// personal tokens, and the limits of projects.
//
// Rights are read again for every check, never cached: a removed right stops
// working at once, however many API replicas run.
package people

import (
	"time"

	"github.com/google/uuid"
)

// User is a person. Users are disabled, not deleted, so that logs keep a meaning.
type User struct {
	ID         uuid.UUID  `json:"id" gorm:"primaryKey"`
	Name       string     `json:"name" gorm:"uniqueIndex"`
	Email      string     `json:"email,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	DisabledAt *time.Time `json:"disabled_at,omitempty"`
}

func (User) TableName() string { return "access_users" }

// Group gives its members the roles it has.
type Group struct {
	ID        uuid.UUID `json:"id" gorm:"primaryKey"`
	Name      string    `json:"name" gorm:"uniqueIndex"`
	CreatedAt time.Time `json:"created_at"`
}

func (Group) TableName() string { return "access_groups" }

// Membership puts a user in a group.
type Membership struct {
	GroupID uuid.UUID `gorm:"primaryKey"`
	UserID  uuid.UUID `gorm:"primaryKey;index"`
}

func (Membership) TableName() string { return "access_memberships" }

// Assignment gives a role to a user or a group.
type Assignment struct {
	ID uuid.UUID `gorm:"primaryKey"`
	// Holder is the id of the user or the group.
	Holder uuid.UUID `gorm:"index"`
	Group  bool      `gorm:"column:is_group"`
	Role   string
	// On is a pattern whose project is a permanent id. Empty for platform roles.
	On        string `gorm:"column:resource"`
	Project   string `gorm:"index"` // of On, to forget a deleted project
	CreatedAt time.Time
}

func (Assignment) TableName() string { return "access_role_assignments" }

// Token lets a user call the API. It has the rights of its user, as they are when
// it is used. Only the hash of the secret is stored.
type Token struct {
	ID         uuid.UUID `gorm:"primaryKey"`
	UserID     uuid.UUID `gorm:"index"`
	Name       string
	Hash       string `gorm:"uniqueIndex"`
	Prefix     string
	CreatedAt  time.Time
	ExpiresAt  *time.Time
	LastUsedAt *time.Time
	RevokedAt  *time.Time
}

func (Token) TableName() string { return "access_personal_tokens" }

// Limit is the most that the functions of a project may do, whatever its code asks.
type Limit struct {
	ProjectID uuid.UUID `gorm:"primaryKey"`
	Allow     string    // space separated action@pattern, with permanent ids
	UpdatedAt time.Time
}

func (Limit) TableName() string { return "access_project_limits" }

// Models are the tables of this package, for the migration.
func Models() []any {
	return []any{&User{}, &Group{}, &Membership{}, &Assignment{}, &Token{}, &Limit{}}
}
