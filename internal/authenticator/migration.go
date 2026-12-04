package authenticator

import (
	"bytes"
	"encoding/base64"
	"strings"

	"google.golang.org/protobuf/encoding/protowire"
)

// Google Authenticator exports a base64 protobuf payload in its transfer QR.
// Each host binds one TOTP account, so the user selects it on the exporting phone.
func parseMigration(data string) (Token, error) {
	// Some exporters leave the base64 plus character unescaped in the URL.
	data = strings.ReplaceAll(data, " ", "+")
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(data)
		if err != nil {
			return Token{}, ErrInvalid
		}
	}
	defer clear(raw)

	var account []byte
	for len(raw) > 0 {
		field, wire, tagLen := protowire.ConsumeTag(raw)
		if tagLen < 0 {
			return Token{}, ErrInvalid
		}
		raw = raw[tagLen:]
		fieldLen := protowire.ConsumeFieldValue(field, wire, raw)
		if fieldLen < 0 {
			return Token{}, ErrInvalid
		}
		switch field {
		case 1:
			if account != nil {
				return Token{}, ErrAccountCount
			}
			if wire != protowire.BytesType {
				return Token{}, ErrInvalid
			}
			account, _ = protowire.ConsumeBytes(raw)
		case 2, 3, 4:
			if wire != protowire.VarintType {
				return Token{}, ErrInvalid
			}
			value, _ := protowire.ConsumeVarint(raw)
			if field == 2 && value != 1 && value != 2 {
				return Token{}, ErrInvalid
			}
			if (field == 3 && value > 1) || (field == 4 && value != 0) {
				return Token{}, ErrAccountCount
			}
		}
		raw = raw[fieldLen:]
	}
	if len(account) == 0 {
		return Token{}, ErrInvalid
	}
	return parseMigrationAccount(account)
}

func parseMigrationAccount(raw []byte) (Token, error) {
	token := Token{Algorithm: "SHA1", Digits: 6, Period: 30}
	var kind uint64
	for len(raw) > 0 {
		field, wire, tagLen := protowire.ConsumeTag(raw)
		if tagLen < 0 {
			return Token{}, ErrInvalid
		}
		raw = raw[tagLen:]
		fieldLen := protowire.ConsumeFieldValue(field, wire, raw)
		if fieldLen < 0 {
			return Token{}, ErrInvalid
		}
		switch field {
		case 1:
			if wire != protowire.BytesType {
				return Token{}, ErrInvalid
			}
			token.Secret, _ = protowire.ConsumeBytes(raw)
		case 4, 5, 6:
			if wire != protowire.VarintType {
				return Token{}, ErrInvalid
			}
			value, _ := protowire.ConsumeVarint(raw)
			switch field {
			case 4:
				switch value {
				case 0, 1:
					token.Algorithm = "SHA1"
				case 2:
					token.Algorithm = "SHA256"
				case 3:
					token.Algorithm = "SHA512"
				default:
					return Token{}, ErrInvalid
				}
			case 5:
				switch value {
				case 0, 1:
					token.Digits = 6
				case 2:
					token.Digits = 8
				default:
					return Token{}, ErrInvalid
				}
			case 6:
				kind = value
			}
		}
		raw = raw[fieldLen:]
	}
	if kind != 2 || token.Validate() != nil {
		return Token{}, ErrInvalid
	}
	token.Secret = bytes.Clone(token.Secret)
	return token, nil
}
