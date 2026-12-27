// Package webhook checks who sent a webhook: every provider signs the bytes of the
// body with a secret that only it and the receiver know, in a header of its own.
package webhook

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Delivery is what a provider says about something it sent.
type Delivery struct {
	ID    string // the same when it is sent again
	Event string // its type, such as push or invoice.paid
}

var (
	// ErrSignature means that whoever sent it does not have the secret, or sent it too
	// long ago.
	ErrSignature = errors.New("the signature is missing, wrong or too old")
	// ErrSecret means that nothing can be checked with this secret.
	ErrSecret = errors.New("the secret cannot be used")
	// ErrBody means that it was signed, and still is not what the provider sends.
	ErrBody = errors.New("the body or its headers are not those of the provider")
)

// maxAge is how far the time of a signature may be from now. Someone who recorded a
// webhook cannot send it again after that.
const maxAge = 5 * time.Minute

// Verify checks a webhook. header has names in lower case. GitHub signs no time and
// neither the id nor the event: a recorded webhook of its is only known by its id.
func Verify(provider, secret string, header map[string]string, body []byte, now time.Time) (Delivery, error) {
	if strings.TrimSpace(secret) == "" { // anyone can sign with nothing
		return Delivery{}, fmt.Errorf("%w: it is empty", ErrSecret)
	}
	var d Delivery
	var err error
	switch provider {
	case "github":
		d, err = github(secret, header, body)
	case "stripe":
		d, err = stripe(secret, header, body, now)
	case "standard":
		d, err = standard(secret, header, body, now)
	default:
		return d, fmt.Errorf("there is no webhook provider %q", provider)
	}
	switch {
	case err != nil:
		return Delivery{}, err
	case !json.Valid(body):
		return Delivery{}, fmt.Errorf("%w: it must be JSON", ErrBody)
	case d.ID == "" || len(d.ID) > 256:
		return Delivery{}, fmt.Errorf("%w: it has no id", ErrBody)
	}
	return d, nil
}

func sign(key []byte, parts ...string) []byte {
	h := hmac.New(sha256.New, key)
	for _, p := range parts {
		h.Write([]byte(p))
	}
	return h.Sum(nil)
}

func recent(seconds string, now time.Time) bool {
	at, err := strconv.ParseInt(seconds, 10, 64)
	return err == nil && now.Sub(time.Unix(at, 0)).Abs() <= maxAge
}

func github(secret string, header map[string]string, body []byte) (Delivery, error) {
	given, ok := strings.CutPrefix(header["x-hub-signature-256"], "sha256=")
	got, err := hex.DecodeString(given)
	if !ok || err != nil || !hmac.Equal(got, sign([]byte(secret), string(body))) {
		return Delivery{}, ErrSignature
	}
	return Delivery{ID: header["x-github-delivery"], Event: header["x-github-event"]}, nil
}

// typed reads what the body says about itself.
func typed(body []byte) (d Delivery) {
	var in struct{ ID, Type any }
	if json.Unmarshal(body, &in) == nil {
		d.ID, _ = in.ID.(string)
		d.Event, _ = in.Type.(string)
	}
	return d
}

func stripe(secret string, header map[string]string, body []byte, now time.Time) (Delivery, error) {
	var at string
	var given []string // two while a secret is replaced
	for _, part := range strings.Split(header["stripe-signature"], ",") {
		switch k, v, _ := strings.Cut(strings.TrimSpace(part), "="); k {
		case "t":
			at = v
		case "v1":
			given = append(given, v)
		}
	}
	want := sign([]byte(secret), at, ".", string(body))
	for _, g := range given {
		if got, err := hex.DecodeString(g); err == nil && hmac.Equal(got, want) && recent(at, now) {
			return typed(body), nil
		}
	}
	return Delivery{}, ErrSignature
}

// standard is https://www.standardwebhooks.com. Svix, where it comes from, has its own
// names for the same headers.
func standard(secret string, header map[string]string, body []byte, now time.Time) (Delivery, error) {
	key, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, "whsec_"))
	if err != nil || len(key) == 0 {
		return Delivery{}, fmt.Errorf("%w: it is whsec_ and base64", ErrSecret)
	}
	prefix := "webhook-"
	if header["webhook-id"] == "" {
		prefix = "svix-"
	}
	id, at := header[prefix+"id"], header[prefix+"timestamp"]
	want := sign(key, id, ".", at, ".", string(body))
	for _, part := range strings.Fields(header[prefix+"signature"]) {
		version, value, _ := strings.Cut(part, ",")
		if got, err := base64.StdEncoding.DecodeString(value); version == "v1" && err == nil && hmac.Equal(got, want) && recent(at, now) {
			return Delivery{ID: id, Event: typed(body).Event}, nil
		}
	}
	return Delivery{}, ErrSignature
}
