package people

import (
	"context"
	"errors"
	"time"

	"github.com/cactus-platform/cmaestro-core/storage/sql"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrNotFound means that a record does not exist.
var ErrNotFound = errors.New("people: not found")

// Store keeps the records. SQL in production, memory in tests.
type Store interface {
	Users(ctx context.Context) ([]User, error)
	User(ctx context.Context, id uuid.UUID) (*User, error)
	SaveUser(ctx context.Context, u *User) error

	Groups(ctx context.Context) ([]Group, error)
	SaveGroup(ctx context.Context, g *Group) error
	// DeleteGroup also removes its memberships and roles.
	DeleteGroup(ctx context.Context, id uuid.UUID) error
	Memberships(ctx context.Context) ([]Membership, error)
	GroupsOf(ctx context.Context, user uuid.UUID) ([]Group, error)
	AddMember(ctx context.Context, m Membership) error
	RemoveMember(ctx context.Context, m Membership) error

	Assignments(ctx context.Context) ([]Assignment, error)
	AssignmentsOf(ctx context.Context, holders []uuid.UUID) ([]Assignment, error)
	SaveAssignment(ctx context.Context, a *Assignment) error
	DeleteAssignment(ctx context.Context, id uuid.UUID) error

	TokenByHash(ctx context.Context, hash string) (*Token, error)
	Token(ctx context.Context, id uuid.UUID) (*Token, error)
	TokensOf(ctx context.Context, user uuid.UUID) ([]Token, error)
	SaveToken(ctx context.Context, t *Token) error
	TouchToken(ctx context.Context, id uuid.UUID, at time.Time) error

	Limit(ctx context.Context, project uuid.UUID) (*Limit, error)
	SaveLimit(ctx context.Context, l *Limit) error
	DeleteLimit(ctx context.Context, project uuid.UUID) error
	// ForgetProject removes the roles and the limit of a deleted project.
	ForgetProject(ctx context.Context, project uuid.UUID) error
}

// SQL is the Store of the platform database.
type SQL struct{ DB *sql.Client }

func all[T any](q *gorm.DB) ([]T, error) {
	out := []T{}
	return out, q.Find(&out).Error
}

func one[T any](q *gorm.DB) (*T, error) {
	found, err := all[T](q.Limit(1)) // unlike Take, it does not log a missing record as an error
	if err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, ErrNotFound
	}
	return &found[0], nil
}

func (s SQL) Users(ctx context.Context) ([]User, error) {
	return all[User](s.DB.WithContext(ctx).Order("name"))
}

func (s SQL) User(ctx context.Context, id uuid.UUID) (*User, error) {
	return one[User](s.DB.WithContext(ctx).Where("id = ?", id))
}

func (s SQL) SaveUser(ctx context.Context, u *User) error { return s.DB.WithContext(ctx).Save(u).Error }

func (s SQL) Groups(ctx context.Context) ([]Group, error) {
	return all[Group](s.DB.WithContext(ctx).Order("name"))
}

func (s SQL) SaveGroup(ctx context.Context, g *Group) error {
	return s.DB.WithContext(ctx).Save(g).Error
}

func (s SQL) DeleteGroup(ctx context.Context, id uuid.UUID) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return errors.Join(
			tx.Where("group_id = ?", id).Delete(&Membership{}).Error,
			tx.Where("holder = ?", id).Delete(&Assignment{}).Error,
			tx.Where("id = ?", id).Delete(&Group{}).Error,
		)
	})
}

func (s SQL) Memberships(ctx context.Context) ([]Membership, error) {
	return all[Membership](s.DB.WithContext(ctx))
}

func (s SQL) GroupsOf(ctx context.Context, user uuid.UUID) ([]Group, error) {
	return all[Group](s.DB.WithContext(ctx).Order("name").
		Where("id IN (?)", s.DB.WithContext(ctx).Model(&Membership{}).Select("group_id").Where("user_id = ?", user)))
}

func (s SQL) AddMember(ctx context.Context, m Membership) error {
	return s.DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&m).Error
}

func (s SQL) RemoveMember(ctx context.Context, m Membership) error {
	return s.DB.WithContext(ctx).Where("group_id = ? AND user_id = ?", m.GroupID, m.UserID).Delete(&Membership{}).Error
}

func (s SQL) Assignments(ctx context.Context) ([]Assignment, error) {
	return all[Assignment](s.DB.WithContext(ctx).Order("created_at"))
}

func (s SQL) AssignmentsOf(ctx context.Context, holders []uuid.UUID) ([]Assignment, error) {
	return all[Assignment](s.DB.WithContext(ctx).Order("created_at").Where("holder IN ?", holders))
}

func (s SQL) SaveAssignment(ctx context.Context, a *Assignment) error {
	return s.DB.WithContext(ctx).Create(a).Error
}

func (s SQL) DeleteAssignment(ctx context.Context, id uuid.UUID) error {
	return s.DB.WithContext(ctx).Where("id = ?", id).Delete(&Assignment{}).Error
}

func (s SQL) TokenByHash(ctx context.Context, hash string) (*Token, error) {
	return one[Token](s.DB.WithContext(ctx).Where("hash = ?", hash))
}

func (s SQL) Token(ctx context.Context, id uuid.UUID) (*Token, error) {
	return one[Token](s.DB.WithContext(ctx).Where("id = ?", id))
}

func (s SQL) TokensOf(ctx context.Context, user uuid.UUID) ([]Token, error) {
	return all[Token](s.DB.WithContext(ctx).Order("created_at").Where("user_id = ?", user))
}

func (s SQL) SaveToken(ctx context.Context, t *Token) error {
	return s.DB.WithContext(ctx).Save(t).Error
}

func (s SQL) TouchToken(ctx context.Context, id uuid.UUID, at time.Time) error {
	return s.DB.WithContext(ctx).Model(&Token{}).Where("id = ?", id).Update("last_used_at", at).Error
}

func (s SQL) Limit(ctx context.Context, project uuid.UUID) (*Limit, error) {
	return one[Limit](s.DB.WithContext(ctx).Where("project_id = ?", project))
}

func (s SQL) SaveLimit(ctx context.Context, l *Limit) error {
	return s.DB.WithContext(ctx).Save(l).Error
}

func (s SQL) DeleteLimit(ctx context.Context, project uuid.UUID) error {
	return s.DB.WithContext(ctx).Where("project_id = ?", project).Delete(&Limit{}).Error
}

func (s SQL) ForgetProject(ctx context.Context, project uuid.UUID) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return errors.Join(
			tx.Where("project = ?", project.String()).Delete(&Assignment{}).Error,
			tx.Where("project_id = ?", project).Delete(&Limit{}).Error,
		)
	})
}
