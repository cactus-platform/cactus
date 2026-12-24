package client

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// Do sends in as JSON and reads the data of the answer into out. Both can be nil.
func (c *Client) Do(ctx context.Context, method, path string, in, out any) error {
	var body bytes.Buffer
	if in != nil {
		if err := json.NewEncoder(&body).Encode(in); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, c.url("/api/v1"+path), &body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return c.call(req, out)
}

// User is a person with an account.
type User struct {
	Name       string     `json:"name"`
	Email      string     `json:"email"`
	DisabledAt *time.Time `json:"disabled_at"`
}

// Group gives its members the roles it has.
type Group struct {
	Name    string   `json:"name"`
	Members []string `json:"members"`
}

// Role is a role that a user or a group has.
type Role struct {
	ID    string `json:"id,omitempty"`
	User  string `json:"user,omitempty"`
	Group string `json:"group,omitempty"`
	Role  string `json:"role"`
	On    string `json:"on,omitempty"`
}

// Setting is a number of the platform, the value that applies and where it comes from.
type Setting struct {
	Key     string `json:"key"`
	Value   string `json:"value"`
	From    string `json:"from"`
	Maximum string `json:"max"`
	About   string `json:"about"`
}

// Limit is the most that the functions of a project may do.
type Limit struct {
	Project string   `json:"project"`
	Allow   []string `json:"allow"`
	Default bool     `json:"default"`
}

// PersonalToken is a token of a user. Token is its secret, only when created.
type PersonalToken struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Prefix  string `json:"prefix"`
	Revoked bool   `json:"revoked"`
	Token   string `json:"token"`
}
