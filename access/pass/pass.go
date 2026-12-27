// Package pass creates and checks what a function shows to prove which function
// it is and, when it serves a person, for whom.
//
// A pass is short-lived and holds no permissions: they are looked up whenever it
// is used, so a removed right stops working at once.
package pass

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Prefix starts every pass.
const Prefix = "cactp_"

// MinKey is the length of the shortest key accepted, in bytes.
const MinKey = 32

// Errors.
var (
	ErrInvalid = errors.New("pass: invalid")
	ErrExpired = errors.New("pass: expired")
	ErrNoKey   = errors.New("pass: no key")
)

// Pass is what one call hands to a function.
type Pass struct {
	Project     string `json:"p"` // permanent id
	Environment string `json:"e"`
	Function    string `json:"f"`
	User        string `json:"u,omitempty"` // whom the call is made for, as the API refers to them
	Invocation  string `json:"i"`
	// Trace is the first invocation of the calls that led to this one, without
	// dashes. It is empty when that is Invocation itself.
	Trace   string `json:"t,omitempty"`
	Debug   bool   `json:"d,omitempty"` // calls made with it get an X-ray too
	Expires int64  `json:"x"`           // Unix seconds
	// Chain is set when the call works for a Run, or was made by one that does.
	Chain
}

// Chain is where a Run stands among those that led to it. It is signed, so that the
// code that creates Runs cannot begin a new count.
type Chain struct {
	Root  string `json:"r,omitempty"` // the first Run
	Depth int    `json:"n,omitempty"` // how many are between the two
	Since int64  `json:"s,omitempty"` // when Root was created, in Unix seconds; delays do not count
}

// Keys sign and check passes. Previous stays valid for checking only, so that
// the key can change while calls are running.
type Keys struct {
	Current, Previous []byte
}

func sign(key []byte, body string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(Prefix + body))
	return m.Sum(nil)
}

// Sign returns the pass as functions send it.
func (k Keys) Sign(p Pass) (string, error) {
	if len(k.Current) < MinKey {
		return "", ErrNoKey
	}
	b, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	body := base64.RawURLEncoding.EncodeToString(b)
	return Prefix + body + "." + base64.RawURLEncoding.EncodeToString(sign(k.Current, body)), nil
}

// Verify checks the signature and the expiry of a pass.
func (k Keys) Verify(s string, now time.Time) (Pass, error) {
	rest, ok := strings.CutPrefix(s, Prefix)
	body, mac, found := strings.Cut(rest, ".")
	if !ok || !found {
		return Pass{}, ErrInvalid
	}
	got, err := base64.RawURLEncoding.DecodeString(mac)
	if err != nil {
		return Pass{}, ErrInvalid
	}
	valid := false
	for _, key := range [][]byte{k.Current, k.Previous} {
		// A missing key must never check anything: anyone can sign with it.
		if len(key) >= MinKey && hmac.Equal(got, sign(key, body)) {
			valid = true
		}
	}
	if !valid {
		return Pass{}, ErrInvalid
	}
	b, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		return Pass{}, ErrInvalid
	}
	var p Pass
	if err := json.Unmarshal(b, &p); err != nil {
		return Pass{}, ErrInvalid
	}
	if now.Unix() >= p.Expires {
		return Pass{}, ErrExpired
	}
	return p, nil
}
