package totp

import (
	"strings"
	"testing"
)

// The vectors of RFC 6238 for SHA-1, cut to six digits.
func TestCodes(t *testing.T) {
	const secret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	for unix, want := range map[int64]string{59: "287082", 1111111109: "081804", 1234567890: "005924", 20000000000: "353130"} {
		if got := At(secret, unix); got != want {
			t.Errorf("At(%d) = %s, want %s", unix, got, want)
		}
	}
	for _, unix := range []int64{59, 89, 29} {
		if step, ok := Verify(secret, " 287082 ", unix); !ok || step != 1 {
			t.Errorf("Verify at %d = %d, %v", unix, step, ok)
		}
	}
	for _, code := range []string{"", "28708", "000000"} {
		if _, ok := Verify(secret, code, 59); ok {
			t.Errorf("%q was accepted", code)
		}
	}
	if _, ok := Verify("not base32!", "287082", 59); ok {
		t.Error("an invalid secret accepted a code")
	}
}

func TestSetup(t *testing.T) {
	secret := Secret()
	if len(secret) != 32 || At(secret, 0) == "" {
		t.Errorf("secret = %q", secret)
	}
	uri := URI("My App", "ana@example.test", secret)
	if !strings.HasPrefix(uri, "otpauth://totp/My%20App:ana%40example.test?secret="+secret) {
		t.Errorf("uri = %s", uri)
	}
	if qr := QR(uri); !strings.HasPrefix(qr, "data:image/svg+xml;base64,") {
		t.Errorf("qr = %.40s", qr)
	}
}
