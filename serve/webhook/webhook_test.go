package webhook

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/cactus-platform/cactus/build/trigger"
)

var now = time.Unix(1_800_000_000, 0)

func TestGitHub(t *testing.T) {
	// The example of GitHub's documentation.
	const body, secret = "Hello, World!", "It's a Secret to Everybody"
	header := map[string]string{"x-hub-signature-256": "sha256=757107ea0eb2509fc211221cce984b8a37570b6d7586c22c46f4379c8b043e17", "x-github-delivery": "d1", "x-github-event": "push"}
	if _, err := Verify("github", secret, header, []byte(body), now); !errors.Is(err, ErrBody) {
		t.Errorf("signed, but no JSON: %v", err)
	}
	header["x-hub-signature-256"] = "sha256=" + hex.EncodeToString(sign([]byte("s"), `{}`))
	if d, err := Verify("github", "s", header, []byte(`{}`), now); err != nil || d != (Delivery{"d1", "push"}) {
		t.Errorf("%+v %v", d, err)
	}
}

func TestStandard(t *testing.T) {
	// The example of the specification's libraries.
	const secret, id, body = "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw", "msg_p5jXN8AQM9LWM0D4loKWxJek", `{"test": 2432232314}`
	const signature = "v1,g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE="
	at := time.Unix(1614265330, 0)
	for _, prefix := range []string{"webhook-", "svix-"} {
		header := map[string]string{prefix + "id": id, prefix + "timestamp": "1614265330", prefix + "signature": "v1,bm9wZQ== v2,x " + signature}
		if d, err := Verify("standard", secret, header, []byte(body), at.Add(time.Minute)); err != nil || d.ID != id {
			t.Errorf("%s: %+v %v", prefix, d, err)
		}
		if _, err := Verify("standard", secret, header, []byte(body), at.Add(time.Hour)); !errors.Is(err, ErrSignature) {
			t.Errorf("%s: an old one: %v", prefix, err)
		}
	}
	if _, err := Verify("standard", "not base64!", nil, []byte(body), at); !errors.Is(err, ErrSecret) {
		t.Error(err)
	}
}

func TestStripe(t *testing.T) {
	const body = `{"id":"evt_1","type":"invoice.paid"}`
	at := fmt.Sprint(now.Unix())
	good := hex.EncodeToString(sign([]byte("whsec_x"), at, ".", body))
	for name, c := range map[string]struct {
		header string
		now    time.Time
		ok     bool
	}{
		"fine":        {"t=" + at + ",v1=" + good, now, true},
		"two secrets": {"t=" + at + ", v1=00, v1=" + good + ",v0=1", now, true},
		"old":         {"t=" + at + ",v1=" + good, now.Add(6 * time.Minute), false},
		"other time":  {"t=1" + at + ",v1=" + good, now, false},
		"older kind":  {"t=" + at + ",v0=" + good, now, false},
		"none":        {"", now, false},
	} {
		d, err := Verify("stripe", "whsec_x", map[string]string{"stripe-signature": c.header}, []byte(body), c.now)
		if c.ok && (err != nil || d != (Delivery{"evt_1", "invoice.paid"})) || !c.ok && !errors.Is(err, ErrSignature) {
			t.Errorf("%s: %+v %v", name, d, err)
		}
	}
}

func TestEveryProvider(t *testing.T) {
	for _, p := range trigger.Providers {
		if _, err := Verify(p, "", nil, []byte(`{}`), now); !errors.Is(err, ErrSecret) {
			t.Errorf("%s must refuse an empty secret: %v", p, err)
		}
		standard := base64.StdEncoding.EncodeToString([]byte("secret"))
		if _, err := Verify(p, standard, map[string]string{}, []byte(`{}`), now); !errors.Is(err, ErrSignature) {
			t.Errorf("%s must refuse what is not signed: %v", p, err)
		}
	}
	if _, err := Verify("other", "s", nil, []byte(`{}`), now); err == nil {
		t.Error("an unknown provider lets nobody in")
	}
}
