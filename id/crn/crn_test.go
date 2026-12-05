package crn

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestUUIDv7(t *testing.T) {
	now := time.UnixMilli(1_750_000_000_123)
	u := NewUUIDAt(now)
	if got := u[6] >> 4; got != 7 {
		t.Fatalf("version = %d, want 7", got)
	}
	if got := u[8] >> 6; got != 0b10 {
		t.Fatalf("variant = %b, want 10", got)
	}
	if !u.Time().Equal(now) {
		t.Fatalf("Time() = %v, want %v", u.Time(), now)
	}
	later := NewUUIDAt(now.Add(time.Second))
	if u.String() >= later.String() {
		t.Fatalf("uuids must sort by time: %s >= %s", u, later)
	}
}

func TestUUIDRoundTrip(t *testing.T) {
	u := NewUUID()
	p, err := ParseUUID(u.String())
	if err != nil || p != u {
		t.Fatalf("round trip failed: %v %v", p, err)
	}
	for _, bad := range []string{"", "xyz", "0192f3a1-0000-7000-8000-00000000000g", "0192f3a100007000800000000000000000"} {
		if _, err := ParseUUID(bad); err == nil {
			t.Errorf("ParseUUID(%q) should fail", bad)
		}
	}
}

func TestCRNRoundTrip(t *testing.T) {
	tenant := NewUUID()
	c := New(ServiceFunction, "eu-west-1", tenant, TypeFunction)
	got, err := Parse(c.String())
	if err != nil {
		t.Fatal(err)
	}
	if got != c {
		t.Fatalf("got %v, want %v", got, c)
	}
	global := New(ServiceProject, "", tenant, TypeProject)
	if got, _ := Parse(global.String()); got != global {
		t.Fatalf("global crn round trip failed: %v", got)
	}
}

func TestParseErrors(t *testing.T) {
	good := New(ServiceFunction, "", NewUUID(), TypeFunction).String()
	cases := map[string]string{
		"empty":        "",
		"wrong prefix": "arn" + good[3:],
		"too few":      "crn:cactus:function::x",
		"bad service":  "crn:cactus:Func::" + NewUUID().String() + ":function/" + NewUUID().String(),
		"bad tenant":   "crn:cactus:function::nope:function/" + NewUUID().String(),
		"no slash":     "crn:cactus:function::" + NewUUID().String() + ":function",
		"bad id":       "crn:cactus:function::" + NewUUID().String() + ":function/zzz",
	}
	for name, in := range cases {
		if _, err := Parse(in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
}

func TestJSON(t *testing.T) {
	type doc struct {
		Ref CRN `json:"ref"`
	}
	in := doc{Ref: New(ServiceEnv, "", NewUUID(), TypeSecret)}
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out doc
	if err := json.Unmarshal(b, &out); err != nil || out != in {
		t.Fatalf("json round trip: %v %v", out, err)
	}
}

func TestZeroCRNRoundTripsAsEmpty(t *testing.T) {
	type doc struct {
		Ref CRN `json:"ref"`
	}
	b, err := json.Marshal(doc{})
	if err != nil || string(b) != `{"ref":""}` {
		t.Fatalf("marshal = %s, %v", b, err)
	}
	var out doc
	if err := json.Unmarshal(b, &out); err != nil || !out.Ref.IsZero() {
		t.Fatalf("unmarshal = %+v, %v", out, err)
	}
}
