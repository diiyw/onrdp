package store

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/zalando/go-keyring"

	"onrdp/internal/authenticator"
	"onrdp/internal/i18n"
)

const sshAuthenticatorService = "OnRDP SSH Authenticator"

func (h Host) SameSSHAccount(other Host) bool {
	return h.Protocol == SSH && other.Protocol == SSH &&
		strings.EqualFold(h.Address, other.Address) && h.Port == other.Port && h.User == other.User
}

func LoadSSHAuthenticator(ref string) (authenticator.Token, error) {
	var token authenticator.Token
	encoded, err := keyring.Get(sshAuthenticatorService, ref)
	if err != nil || json.Unmarshal([]byte(encoded), &token) != nil || token.Validate() != nil {
		clear(token.Secret)
		return authenticator.Token{}, i18n.NewError("无法读取系统凭据库中的 SSH 验证器")
	}
	return token, nil
}

func saveSSHAuthenticator(ref string, token authenticator.Token) error {
	if err := token.Validate(); err != nil {
		return err
	}
	data, err := json.Marshal(token)
	if err != nil {
		return err
	}
	defer clear(data)
	if err := keyring.Set(sshAuthenticatorService, ref, string(data)); err != nil {
		return i18n.NewError("无法将 SSH 验证器保存到系统凭据库")
	}
	return nil
}

func deleteSSHAuthenticator(ref string) error {
	err := keyring.Delete(sshAuthenticatorService, ref)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}

func (v *Vault) retireSSHAuthenticator(ref string) {
	if ref != "" {
		v.data.RetiredSSHAuthenticators = append(v.data.RetiredSSHAuthenticators, ref)
	}
}

// The vault has already committed the replacement or removal. Retain any
// failed deletions so they can be retried the next time the vault opens or saves.
func (v *Vault) removeRetiredSSHAuthenticators() {
	retired := v.data.RetiredSSHAuthenticators
	if len(retired) == 0 {
		return
	}
	var pending []string
	for _, ref := range retired {
		if deleteSSHAuthenticator(ref) != nil {
			pending = append(pending, ref)
		}
	}
	if len(pending) != len(retired) {
		v.data.RetiredSSHAuthenticators = pending
		if v.writeLocked() != nil {
			v.data.RetiredSSHAuthenticators = retired
		}
	}
}
