package authenticator

import (
	"testing"
	"time"
)

func TestTOTPFromLink(t *testing.T) {
	token, err := Parse("otpauth://totp/example?secret=GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ&digits=8")
	if err != nil {
		t.Fatal(err)
	}
	// RFC 6238 Appendix B, SHA-1.
	if code, err := token.Code(time.Unix(59, 0)); err != nil || code != "94287082" {
		t.Fatalf("code = %q, %v", code, err)
	}
}
