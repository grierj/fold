package totp

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

var rfcSecret = []byte("12345678901234567890")

// RFC 4226 appendix D: HOTP for counters 0 to 9.
func TestHOTPVectors(t *testing.T) {
	want := []string{"755224", "287082", "359152", "969429", "338314", "254676", "287922", "162583", "399871", "520489"}
	for i, w := range want {
		if got := hotp(rfcSecret, uint64(i), 6); got != w {
			t.Errorf("counter %d: %s, want %s", i, got, w)
		}
	}
}

// RFC 6238 appendix B, the SHA-1 rows: eight digits there, and the six an
// app shows are their last six.
func TestTOTPVectors(t *testing.T) {
	for _, v := range []struct {
		unix int64
		want string
	}{
		{59, "94287082"}, {1111111109, "07081804"}, {1111111111, "14050471"},
		{1234567890, "89005924"}, {2000000000, "69279037"}, {20000000000, "65353130"},
	} {
		at := time.Unix(v.unix, 0)
		if got := hotp(rfcSecret, uint64(StepAt(at)), 8); got != v.want {
			t.Errorf("%d: %s, want %s", v.unix, got, v.want)
		}
		if got := Code(rfcSecret, StepAt(at)); got != v.want[2:] {
			t.Errorf("%d: six digits %s, want %s", v.unix, got, v.want[2:])
		}
	}
}

// A code from the step before or after counts, for a phone's clock that
// drifts; two steps away does not. Only a step after the last one accepted
// counts, and the step returned is the one the code was made for, so a code
// taken through drift cannot be used again a step later.
func TestMatchDriftAndOnce(t *testing.T) {
	now := time.Unix(1111111111, 0)
	at := StepAt(now)
	for _, c := range []struct {
		step int64
		ok   bool
	}{{at - 2, false}, {at - 1, true}, {at, true}, {at + 1, true}, {at + 2, false}} {
		step, ok := Match(rfcSecret, Code(rfcSecret, c.step), now, 0)
		if ok != c.ok || (ok && step != c.step) {
			t.Errorf("step %+d: got %d %v", c.step-at, step, ok)
		}
	}
	if _, ok := Match(rfcSecret, Code(rfcSecret, at), now, at); ok {
		t.Error("a code was accepted twice in its step")
	}
	ahead, _ := Match(rfcSecret, Code(rfcSecret, at+1), now, 0)
	if _, ok := Match(rfcSecret, Code(rfcSecret, at+1), now.Add(Period), ahead); ok {
		t.Error("a code accepted ahead of its step was accepted again in it")
	}
	wrong := []byte(Code(rfcSecret, at))
	wrong[0] = '0' + (wrong[0]-'0'+1)%10
	if _, ok := Match(rfcSecret, string(wrong), now, 0); ok {
		t.Error("a wrong code matched")
	}
}

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{"123456": "123456", " 123 456 ": "123456", "123-456": "123456", "12345": "", "1234567": "", "12345a": ""} {
		got, ok := Normalize(in)
		if got != want || ok != (want != "") {
			t.Errorf("%q: %q %v", in, got, ok)
		}
	}
}

func TestURIAndText(t *testing.T) {
	raw := URI("Cloverdale Church of God", "pat@cloverdale.example", rfcSecret)
	if raw != "otpauth://totp/Cloverdale%20Church%20of%20God:pat@cloverdale.example?algorithm=SHA1&digits=6&issuer=Cloverdale%20Church%20of%20God&period=30&secret=GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ" {
		t.Fatalf("uri %s", raw)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "otpauth" || u.Host != "totp" {
		t.Fatalf("%v %v", u, err)
	}
	if u.Path != "/Cloverdale Church of God:pat@cloverdale.example" {
		t.Fatalf("label %q", u.Path)
	}
	q := u.Query()
	if q.Get("secret") != "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ" || q.Get("issuer") != "Cloverdale Church of God" || q.Get("digits") != "6" {
		t.Fatalf("query %v", q)
	}
	if got := Text(rfcSecret); got != "GEZD GNBV GY3T QOJQ GEZD GNBV GY3T QOJQ" || strings.ReplaceAll(got, " ", "") != q.Get("secret") {
		t.Fatalf("text %q", got)
	}
	if len(NewSecret()) != SecretBytes {
		t.Fatal("secret length")
	}
}
