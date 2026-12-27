package addresses

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/cactus-platform/cmaestro-core/storage/sql"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Domain is a host that a project says is its own. It leads to an environment once that
// was shown. Several projects may say so, and one is right.
type Domain struct {
	ProjectID   uuid.UUID `gorm:"type:uuid;primaryKey"`
	Host        string    `gorm:"primaryKey;uniqueIndex:domains_verified,where:verified_at IS NOT NULL"`
	Environment string    `gorm:"not null"`
	// Token is what the DNS of the host has to say.
	Token      string `gorm:"not null"`
	VerifiedAt *time.Time
	CreatedBy  string
	CreatedAt  time.Time
}

func (Domain) TableName() string { return "domains" }

// Record is the TXT record that shows whose a domain is.
func (d Domain) Record() (name, value string) { return "_cactus." + d.Host, "cactus-domain=" + d.Token }

// Table keeps the domains. SQL in production, memory in tests.
type Table interface {
	// Verified lists those of every project that lead somewhere.
	Verified(ctx context.Context) ([]Domain, error)
	Of(ctx context.Context, project uuid.UUID) ([]Domain, error)
	// Save adds or changes a domain of a project. ErrTaken says that another one has it.
	Save(ctx context.Context, d Domain) error
	Delete(ctx context.Context, project uuid.UUID, host string) error
	Forget(ctx context.Context, project string) error
}

// Domains lists those of a project by their names.
func (s *Service) Domains(ctx context.Context, project uuid.UUID) ([]Domain, error) {
	return s.Table.Of(ctx, project)
}

func (s *Service) find(ctx context.Context, project uuid.UUID, host string) (Domain, error) {
	list, err := s.Table.Of(ctx, project)
	if err != nil {
		return Domain{}, err
	}
	i := slices.IndexFunc(list, func(d Domain) bool { return d.Host == hostOf(host) })
	if i < 0 {
		return Domain{}, ErrNotFound
	}
	return list[i], nil
}

// Add gives a project a domain, or an own domain another environment. It leads there once
// it is verified, at once when an admin trusts it.
func (s *Service) Add(ctx context.Context, project uuid.UUID, host, environment, by string, trust bool) (Domain, error) {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	wildcard := s.Wildcard.Domain
	switch {
	case !hostName(host) || !strings.Contains(host, "."):
		return Domain{}, &ErrHost{"A domain is a full name such as api.example.com, without https:// and a port"}
	case host == hostOf(publicHost(s.Public)):
		return Domain{}, &ErrHost{"That is the address of Cactus itself"}
	case wildcard != "" && (host == wildcard || strings.HasSuffix(host, "."+wildcard)):
		return Domain{}, &ErrHost{"Names below " + wildcard + " are given by Cactus"}
	case environment == "" || strings.ContainsAny(environment, "/ ") || environment == "preview":
		return Domain{}, &ErrHost{"A domain leads to an environment, such as prod"}
	}
	d, err := s.find(ctx, project, host)
	switch {
	case errors.Is(err, ErrNotFound):
		d = Domain{ProjectID: project, Host: host, Token: rand.Text(), CreatedBy: by, CreatedAt: s.now()}
	case err != nil:
		return Domain{}, err
	}
	d.Environment = environment
	if trust && d.VerifiedAt == nil {
		now := s.now()
		d.VerifiedAt = &now
	}
	return d, s.save(ctx, d)
}

func (s *Service) save(ctx context.Context, d Domain) error {
	err := s.Table.Save(ctx, d)
	if err == nil {
		s.changed()
	}
	return err
}

// Verify reads the DNS, and opens the domain if it says what it should.
func (s *Service) Verify(ctx context.Context, project uuid.UUID, host string) (Domain, error) {
	d, err := s.find(ctx, project, host)
	if err != nil || d.VerifiedAt != nil {
		return d, err
	}
	look := s.TXT
	if look == nil {
		look = net.DefaultResolver.LookupTXT
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	name, want := d.Record()
	found, err := look(ctx, name)
	if err != nil {
		log.Printf("addresses: reading %s: %v", name, err)
	}
	if !slices.Contains(found, want) {
		return d, ErrUnverified
	}
	now := s.now()
	d.VerifiedAt = &now
	return d, s.save(ctx, d)
}

// Remove takes a domain from a project.
func (s *Service) Remove(ctx context.Context, project uuid.UUID, host string) error {
	d, err := s.find(ctx, project, host)
	if err != nil {
		return err
	}
	if err := s.Table.Delete(ctx, project, d.Host); err != nil {
		return err
	}
	s.changed()
	return nil
}

// Forget removes the domains of a project that is deleted.
func (s *Service) Forget(ctx context.Context, project string) error {
	defer s.changed()
	return s.Table.Forget(ctx, project)
}

// SQL is the Table of the platform database.
type SQL struct{ DB *sql.Client }

func (t SQL) Verified(ctx context.Context) ([]Domain, error) {
	var out []Domain
	err := t.DB.WithContext(ctx).Where("verified_at IS NOT NULL").Find(&out).Error
	return out, err
}

func (t SQL) Of(ctx context.Context, project uuid.UUID) ([]Domain, error) {
	var out []Domain
	err := t.DB.WithContext(ctx).Where("project_id = ?", project).Order("host").Find(&out).Error
	return out, err
}

func (t SQL) Save(ctx context.Context, d Domain) error {
	return t.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if d.VerifiedAt != nil {
			// Two projects at once: the second one waits, and then sees the first.
			if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "domains "+d.Host).Error; err != nil {
				return err
			}
			var others int64
			err := tx.Model(&Domain{}).Where("host = ? AND project_id <> ? AND verified_at IS NOT NULL", d.Host, d.ProjectID).Count(&others).Error
			if err != nil {
				return err
			}
			if others > 0 {
				return ErrTaken
			}
		}
		if err := tx.Save(&d).Error; err != nil {
			return fmt.Errorf("saving the domain %s: %w", d.Host, err)
		}
		return nil
	})
}

func (t SQL) Delete(ctx context.Context, project uuid.UUID, host string) error {
	return t.DB.WithContext(ctx).Where("project_id = ? AND host = ?", project, host).Delete(&Domain{}).Error
}

func (t SQL) Forget(ctx context.Context, project string) error {
	return t.DB.WithContext(ctx).Where("project_id = ?", project).Delete(&Domain{}).Error
}

// Memory is a Table for tests.
type Memory struct {
	Rows []Domain
	Down error
}

func (m *Memory) list(keep func(Domain) bool) ([]Domain, error) {
	var out []Domain
	for _, d := range m.Rows {
		if keep(d) {
			out = append(out, d)
		}
	}
	return out, m.Down
}

func (m *Memory) Verified(context.Context) ([]Domain, error) {
	return m.list(func(d Domain) bool { return d.VerifiedAt != nil })
}

func (m *Memory) Of(_ context.Context, project uuid.UUID) ([]Domain, error) {
	return m.list(func(d Domain) bool { return d.ProjectID == project })
}

func (m *Memory) Save(ctx context.Context, d Domain) error {
	for _, o := range m.Rows {
		if d.VerifiedAt != nil && o.VerifiedAt != nil && o.Host == d.Host && o.ProjectID != d.ProjectID {
			return ErrTaken
		}
	}
	if err := m.Delete(ctx, d.ProjectID, d.Host); err != nil {
		return err
	}
	m.Rows = append(m.Rows, d)
	return nil
}

func (m *Memory) Delete(_ context.Context, project uuid.UUID, host string) error {
	m.Rows = slices.DeleteFunc(m.Rows, func(d Domain) bool { return d.ProjectID == project && d.Host == host })
	return m.Down
}

func (m *Memory) Forget(_ context.Context, project string) error {
	m.Rows = slices.DeleteFunc(m.Rows, func(d Domain) bool { return d.ProjectID.String() == project })
	return m.Down
}
