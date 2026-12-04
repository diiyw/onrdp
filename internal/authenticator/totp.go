package authenticator

import (
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var (
	ErrInvalid      = errors.New("invalid TOTP configuration")
	ErrAccountCount = errors.New("expected one exported TOTP account")
)

// Token contains the shared secret and the parameters used by the verifier.
type Token struct {
	Secret    []byte
	Algorithm string
	Digits    int
	Period    int
}

func Parse(link string) (Token, error) {
	if len(link) > 16384 {
		return Token{}, ErrInvalid
	}
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil || u.User != nil || u.Fragment != "" {
		return Token{}, ErrInvalid
	}
	params, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return Token{}, ErrInvalid
	}
	switch {
	case u.Scheme == "otpauth-migration" && u.Host == "offline" && u.Path == "":
		if len(params["data"]) != 1 {
			return Token{}, ErrInvalid
		}
		return parseMigration(params.Get("data"))
	case u.Scheme == "otpauth" && u.Host == "totp" && len(u.Path) > 1:
		return parseTOTP(params)
	default:
		return Token{}, ErrInvalid
	}
}

func parseTOTP(params url.Values) (Token, error) {
	for _, name := range []string{"secret", "algorithm", "digits", "period"} {
		if len(params[name]) > 1 {
			return Token{}, ErrInvalid
		}
	}
	token := Token{Algorithm: "SHA1", Digits: 6, Period: 30}
	secret, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(
		strings.TrimRight(strings.ToUpper(params.Get("secret")), "="),
	)
	if err != nil {
		return Token{}, ErrInvalid
	}
	token.Secret = secret
	if params.Has("algorithm") {
		token.Algorithm = strings.ToUpper(params.Get("algorithm"))
	}
	if params.Has("digits") {
		token.Digits, err = strconv.Atoi(params.Get("digits"))
		if err != nil {
			return Token{}, ErrInvalid
		}
	}
	if params.Has("period") {
		token.Period, err = strconv.Atoi(params.Get("period"))
		if err != nil {
			return Token{}, ErrInvalid
		}
	}
	if err := token.Validate(); err != nil {
		return Token{}, err
	}
	return token, nil
}

func (t Token) hash() func() hash.Hash {
	switch t.Algorithm {
	case "SHA1":
		return sha1.New
	case "SHA256":
		return sha256.New
	case "SHA512":
		return sha512.New
	}
	return nil
}

func (t Token) Validate() error {
	if len(t.Secret) == 0 || len(t.Secret) > 128 || t.hash() == nil ||
		(t.Digits != 6 && t.Digits != 8) || t.Period <= 0 {
		return ErrInvalid
	}
	return nil
}

// Code generates the RFC 6238 code for the time step containing now.
func (t Token) Code(now time.Time) (string, error) {
	if err := t.Validate(); err != nil || now.Unix() < 0 {
		return "", ErrInvalid
	}
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], uint64(now.Unix()/int64(t.Period)))
	mac := hmac.New(t.hash(), t.Secret)
	mac.Write(counter[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	value := binary.BigEndian.Uint32(sum[offset:]) & 0x7fffffff
	modulus := uint32(1000000)
	if t.Digits == 8 {
		modulus = 100000000
	}
	return fmt.Sprintf("%0*d", t.Digits, value%modulus), nil
}
