package pass

import (
	"bytes"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"
)

var (
	now = time.Unix(1_800_000_000, 0)
	a   = bytes.Repeat([]byte("a"), MinKey)
	b   = bytes.Repeat([]byte("b"), MinKey)
	p   = Pass{Project: "1", Environment: "acme/shop/12", Function: "Orders.create", User: "token:7", Invocation: "9", Expires: now.Unix() + 35}
)

func TestPass(t *testing.T) {
	s, err := Keys{Current: a}.Sign(p)
	if err != nil || !strings.HasPrefix(s, Prefix) {
		t.Fatal(s, err)
	}
	check := func(k Keys, s string, at time.Time, want error) {
		t.Helper()
		got, err := k.Verify(s, at)
		if !errors.Is(err, want) || want == nil && got != p {
			t.Errorf("got %+v %v, want %v", got, err, want)
		}
	}
	check(Keys{Current: a}, s, now, nil)
	check(Keys{Current: b, Previous: a}, s, now, nil)
	check(Keys{Current: a}, s, now.Add(34*time.Second), nil)
	check(Keys{Current: a}, s, now.Add(35*time.Second), ErrExpired)
	check(Keys{Current: b}, s, now, ErrInvalid)
	check(Keys{}, s, now, ErrInvalid)

	// Another user with the signature of the first one.
	_, mac, _ := strings.Cut(s, ".")
	forged := Prefix + base64.RawURLEncoding.EncodeToString([]byte(`{"p":"1","u":"admin","x":9999999999}`)) + "." + mac
	for _, bad := range []string{forged, "", Prefix, Prefix + ".", s + "x", strings.TrimPrefix(s, Prefix), strings.Split(s, ".")[0]} {
		check(Keys{Current: a}, bad, now, ErrInvalid)
	}
}

func TestAnEmptyOrShortKeyIsNoKey(t *testing.T) {
	for _, key := range [][]byte{nil, {}, []byte("short")} {
		if _, err := (Keys{Current: key}).Sign(p); !errors.Is(err, ErrNoKey) {
			t.Errorf("%q: %v", key, err)
		}
		body := base64.RawURLEncoding.EncodeToString([]byte(`{"x":9999999999}`))
		s := Prefix + body + "." + base64.RawURLEncoding.EncodeToString(sign(key, body))
		if _, err := (Keys{Current: key, Previous: key}).Verify(s, now); !errors.Is(err, ErrInvalid) {
			t.Errorf("%q signs: %v", key, err)
		}
	}
}
