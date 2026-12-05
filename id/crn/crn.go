// Package crn implements Cactus Resource Names: UUID-based, ARN-like identifiers.
//
//	crn:cactus:<service>:<region>:<tenant-uuid>:<resource-type>/<resource-uuid>
//
// The region is empty for global resources. Names are mutable labels resolved to
// CRNs elsewhere; a CRN never changes for the lifetime of a resource.
package crn

import (
	"errors"
	"fmt"
	"strings"
)

const (
	prefix    = "crn"
	partition = "cactus"
)

// Resource types.
const (
	TypeProject         = "project"
	TypeChange          = "change"
	TypeController      = "controller"
	TypeFunction        = "function"
	TypeFunctionVersion = "functionversion"
	TypeFlowVersion     = "flowversion"
	TypeRelease         = "release"
	TypeAlias           = "alias"
	TypeEntry           = "entry"
	TypeExit            = "exit"
	TypeInvocation      = "invocation"
	TypeVar             = "var"
	TypeSecret          = "secret"
	TypeConnector       = "connector"
	TypeSession         = "session"
	TypeRecommendation  = "recommendation"
	TypeRollout         = "rollout"
)

// Services group resource types.
const (
	ServiceProject   = "project"
	ServiceChange    = "change"
	ServiceFunction  = "function"
	ServiceFlow      = "flow"
	ServiceRelease   = "release"
	ServiceEndpoint  = "endpoint"
	ServiceInvoke    = "invoke"
	ServiceEnv       = "env"
	ServiceDebug     = "debug"
	ServiceOptimizer = "optimizer"
)

// ErrInvalid is wrapped by every parse error.
var ErrInvalid = errors.New("crn: invalid")

// CRN is a parsed Cactus Resource Name.
type CRN struct {
	Service string
	Region  string
	Tenant  UUID
	Type    string
	ID      UUID
}

// New builds a CRN with a fresh UUIDv7 resource id.
func New(service, region string, tenant UUID, resourceType string) CRN {
	return CRN{Service: service, Region: region, Tenant: tenant, Type: resourceType, ID: NewUUID()}
}

// Parse parses the textual form of a CRN.
func Parse(s string) (CRN, error) {
	parts := strings.Split(s, ":")
	if len(parts) != 6 {
		return CRN{}, fmt.Errorf("%w: want 6 ':'-separated fields, got %d", ErrInvalid, len(parts))
	}
	if parts[0] != prefix || parts[1] != partition {
		return CRN{}, fmt.Errorf("%w: must start with %s:%s", ErrInvalid, prefix, partition)
	}
	service, region := parts[2], parts[3]
	if !validToken(service) {
		return CRN{}, fmt.Errorf("%w: bad service %q", ErrInvalid, service)
	}
	if region != "" && !validToken(region) {
		return CRN{}, fmt.Errorf("%w: bad region %q", ErrInvalid, region)
	}
	tenant, err := ParseUUID(parts[4])
	if err != nil {
		return CRN{}, fmt.Errorf("%w: tenant: %v", ErrInvalid, err)
	}
	typ, id, ok := strings.Cut(parts[5], "/")
	if !ok || !validToken(typ) {
		return CRN{}, fmt.Errorf("%w: resource must be <type>/<uuid>", ErrInvalid)
	}
	rid, err := ParseUUID(id)
	if err != nil {
		return CRN{}, fmt.Errorf("%w: resource id: %v", ErrInvalid, err)
	}
	return CRN{Service: service, Region: region, Tenant: tenant, Type: typ, ID: rid}, nil
}

// MustParse is like Parse but panics on error. Intended for tests and constants.
func MustParse(s string) CRN {
	c, err := Parse(s)
	if err != nil {
		panic(err)
	}
	return c
}

// String returns the canonical textual form.
func (c CRN) String() string {
	return fmt.Sprintf("%s:%s:%s:%s:%s:%s/%s", prefix, partition, c.Service, c.Region, c.Tenant, c.Type, c.ID)
}

// IsZero reports whether c is the zero CRN.
func (c CRN) IsZero() bool { return c == CRN{} }

// MarshalText implements encoding.TextMarshaler.
// The zero CRN encodes as the empty string so optional CRN fields round-trip.
func (c CRN) MarshalText() ([]byte, error) {
	if c.IsZero() {
		return []byte{}, nil
	}
	return []byte(c.String()), nil
}

// UnmarshalText implements encoding.TextUnmarshaler.
func (c *CRN) UnmarshalText(b []byte) error {
	if len(b) == 0 {
		*c = CRN{}
		return nil
	}
	p, err := Parse(string(b))
	if err != nil {
		return err
	}
	*c = p
	return nil
}

func validToken(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
			return false
		}
	}
	return true
}
