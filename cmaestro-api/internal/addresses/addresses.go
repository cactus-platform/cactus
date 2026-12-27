// Package addresses knows which project and environment an address belongs to: a path
// (/a/<project>/<environment>), a name below the wildcard domain of the platform, or a
// domain of a project.
package addresses

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Place is what an address leads to.
type Place struct {
	Project     uuid.UUID
	Environment string
}

// Project is a project with its name.
type Project struct {
	ID   uuid.UUID
	Name string
}

// Service finds places, and manages the domains of projects.
type Service struct {
	Table Table
	// Projects lists every project of the platform.
	Projects func(ctx context.Context) ([]Project, error)
	// Wildcard is the domain whose names are environments: <project>--<environment>.<it>.
	// Empty without one.
	Wildcard Wildcard
	// Public is the address of the platform itself, empty when nobody said.
	Public string
	// TXT reads DNS. Nil means the resolver of the system.
	TXT func(ctx context.Context, name string) ([]string, error)
	Now func() time.Time

	mu     sync.Mutex
	known  *names
	loaded time.Time // when known was read
	tried  time.Time // when reading it was last tried
}

// names is a copy of what addresses are made of.
type names struct {
	projects map[string]uuid.UUID // by name
	ids      map[uuid.UUID]string
	domains  map[string]Domain // the verified ones, by host
}

const (
	// fresh is how long a copy is used: how soon another replica knows a change.
	fresh = 5 * time.Second
	// pause is how long to wait after a failure, or before looking again for a name that
	// was not there.
	pause = time.Second
	// patience is how long reading may take: every request waits for it.
	patience = 3 * time.Second
)

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Wildcard is a domain that the DNS sends here with every name below it.
type Wildcard struct {
	Domain string
	Port   string // to show; requests are told apart by their names alone
}

// ParseWildcard reads "fn.example.com", with a port if it is not the usual one.
func ParseWildcard(s string) (Wildcard, error) {
	s = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(s)), "*.")
	if s == "" {
		return Wildcard{}, nil
	}
	w := Wildcard{Domain: s}
	if host, port, err := net.SplitHostPort(s); err == nil {
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return w, fmt.Errorf("%q has no valid port", s)
		}
		w = Wildcard{host, port}
	}
	if !hostName(w.Domain) {
		return w, fmt.Errorf("%q is not a domain such as fn.example.com", s)
	}
	return w, nil
}

var label = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

// hostName accepts names in the DNS, in lower case. Others are written as xn--.
func hostName(s string) bool {
	return len(s) <= 253 && net.ParseIP(s) == nil && !slices.ContainsFunc(strings.Split(s, "."), func(l string) bool { return len(l) > 63 || !label.MatchString(l) })
}

// hostOf is the name of a Host header, without its port and its last dot.
func hostOf(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.TrimSuffix(strings.ToLower(host), ".")
}

// separator is between a project and an environment in a name. One label for both, because
// a certificate for *.fn.example.com covers one.
const separator = "--"

// Label is the name of an environment below the wildcard domain. Names with anything but
// small letters, digits and dashes have none: "Shop" and "shop" are two projects, and must
// not get the same address.
func Label(project, environment string) (string, bool) {
	l := project + separator + environment
	ok := label.MatchString(project) && label.MatchString(environment) && !strings.Contains(environment, separator) && len(l) <= 63
	return l, ok
}

// split undoes Label. An environment has no "--" there, so there is one way to read a name.
func split(l string) (project, environment string, ok bool) {
	i := strings.LastIndex(l, separator)
	if i < 0 {
		return "", "", false
	}
	project, environment = l[:i], l[i+len(separator):]
	_, ok = Label(project, environment)
	return project, environment, ok
}

// Host finds the place of a Host header. ours says that the host is for functions, even if
// it leads nowhere: the platform itself must not answer there.
func (s *Service) Host(ctx context.Context, header string) (p Place, found, ours bool) {
	if s == nil {
		return p, false, false
	}
	host := hostOf(header)
	if host == hostOf(publicHost(s.Public)) { // first, because it can be below the wildcard
		return p, false, false
	}
	if d := s.Wildcard.Domain; d != "" && (host == d || strings.HasSuffix(host, "."+d)) {
		project, environment, ok := split(strings.TrimSuffix(host, "."+d))
		if !ok {
			return p, false, true
		}
		p.Project, found = s.Project(ctx, project)
		p.Environment = environment
		return p, found, true
	}
	if !strings.Contains(host, ".") || net.ParseIP(host) != nil {
		return p, false, false // the platform, by whatever name the cluster has for it
	}
	n, _ := s.names(ctx, fresh)
	if n == nil { // nobody knows: the platform has to answer its health checks
		return p, false, false
	}
	d, ok := n.domains[host]
	return Place{d.ProjectID, d.Environment}, ok, ok
}

// Project finds a project by its name or its id.
func (s *Service) Project(ctx context.Context, name string) (uuid.UUID, bool) {
	id, isID := uuid.Parse(name)
	for _, age := range []time.Duration{fresh, pause} { // it may have been created just now
		n, _ := s.names(ctx, age)
		if n == nil {
			return uuid.Nil, false
		}
		if found, ok := n.projects[name]; ok {
			return found, true
		}
		if _, ok := n.ids[id]; ok && isID == nil {
			return id, true
		}
	}
	return uuid.Nil, false
}

// names returns a copy that is not older than age, or the last one when a newer one cannot
// be read.
func (s *Service) names(ctx context.Context, age time.Duration) (*names, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if s.known != nil && now.Sub(s.loaded) < age || now.Sub(s.tried) < pause {
		return s.known, nil
	}
	s.tried = now
	// Whoever asked may leave. The others wait for the same answer.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), patience)
	defer cancel()
	projects, err := s.Projects(ctx)
	if err != nil {
		log.Printf("addresses: listing the projects: %v", err)
		return s.known, err
	}
	domains, err := s.Table.Verified(ctx)
	if err != nil {
		log.Printf("addresses: listing the domains: %v", err)
		return s.known, err
	}
	n := &names{projects: map[string]uuid.UUID{}, ids: map[uuid.UUID]string{}, domains: map[string]Domain{}}
	for _, p := range projects {
		n.projects[p.Name], n.ids[p.ID] = p.ID, p.Name
	}
	for _, d := range domains {
		n.domains[d.Host] = d
	}
	s.known, s.loaded = n, now
	return n, nil
}

// changed makes the next request read everything again.
func (s *Service) changed() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loaded, s.tried = time.Time{}, time.Time{}
}

func publicHost(public string) string {
	u, err := url.Parse(public)
	if err != nil {
		return ""
	}
	return u.Host
}

// Of lists where the functions of an environment answer, the nicest address first. The
// last one has no host when nobody said what that of the platform is.
func (s *Service) Of(ctx context.Context, project Project, environment string) []string {
	if s == nil {
		return nil
	}
	scheme := "https"
	if u, err := url.Parse(s.Public); err == nil && u.Scheme != "" {
		scheme = u.Scheme
	}
	var out []string
	if n, err := s.names(ctx, fresh); err == nil && n != nil {
		for host, d := range n.domains {
			if d.ProjectID == project.ID && d.Environment == environment {
				out = append(out, scheme+"://"+host)
			}
		}
		slices.Sort(out)
	}
	if l, ok := Label(project.Name, environment); ok && s.Wildcard.Domain != "" {
		at := l + "." + s.Wildcard.Domain
		if s.Wildcard.Port != "" {
			at += ":" + s.Wildcard.Port
		}
		out = append(out, scheme+"://"+at)
	}
	if strings.Contains(environment, "/") { // <owner>/<project>/<number>, a preview
		environment = "preview/" + environment
	}
	return append(out, strings.TrimSuffix(s.Public, "/")+"/a/"+url.PathEscape(project.Name)+"/"+environment)
}

// Errors of domains.
var (
	ErrNotFound = errors.New("addresses: no such domain")
	ErrTaken    = errors.New("addresses: another project has the domain")
	// ErrUnverified means that the DNS does not say what it should yet.
	ErrUnverified = errors.New("addresses: the record is not there")
)

// ErrHost is about a name that cannot be the domain of a project, safe to show.
type ErrHost struct{ Message string }

func (e *ErrHost) Error() string { return e.Message }
