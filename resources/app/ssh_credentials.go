package app

import (
	"crypto/sha256"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/onix-engine/onix/module"

	"onrdp/internal/sshclient"
	"onrdp/internal/store"
)

type sshAuthenticatorSource struct {
	ref   string
	label string
}

func sshAuthenticatorLabel(h store.Host) string {
	return h.Name + " · " + h.User + "@" + h.Endpoint()
}

func savedSSHAuthenticatorHosts(hosts []store.Host) []store.Host {
	type authenticatorKey struct {
		ref        string
		secretHash [sha256.Size]byte
		algorithm  string
		digits     int
		period     int
	}
	seen := make(map[authenticatorKey]struct{})
	var choices []store.Host
	for _, h := range hosts {
		if h.Protocol != store.SSH || h.SSHAuthenticator == "" {
			continue
		}
		// Keep unreadable credentials selectable by reference.
		key := authenticatorKey{ref: h.SSHAuthenticator}
		if token, err := store.LoadSSHAuthenticator(h.SSHAuthenticator); err == nil {
			key = authenticatorKey{
				secretHash: sha256.Sum256(token.Secret),
				algorithm:  token.Algorithm,
				digits:     token.Digits,
				period:     token.Period,
			}
			clear(token.Secret)
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		choices = append(choices, h)
	}
	slices.SortStableFunc(choices, func(a, b store.Host) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return choices
}

func (m *Mod) toggleSSHCredentialPicker(picker string) {
	if m.page != "edit" || m.draft.Protocol != store.SSH {
		return
	}
	if m.sshCredentialPicker == picker {
		m.setSSHCredentialPicker("")
		return
	}
	list := m.node(picker + "-choices")
	list.Clear()
	hosts := m.vault.Snapshot().Hosts
	count := 0
	if picker == "ssh-key" {
		var saved []string
		for _, h := range hosts {
			if h.Protocol == store.SSH && h.SSHKeyPath != "" {
				saved = append(saved, h.SSHKeyPath)
			}
		}
		homeDir, _ := os.UserHomeDir()
		paths := sshclient.PrivateKeyPaths(homeDir, saved)
		for _, path := range paths {
			m.appendFormPickerChoice(list, "ssh-key-path:"+path, path)
		}
		count = len(paths)
	} else {
		choices := savedSSHAuthenticatorHosts(hosts)
		for _, h := range choices {
			m.appendFormPickerChoice(list, "ssh-authenticator-source:"+h.ID, sshAuthenticatorLabel(h))
		}
		count = len(choices)
	}
	m.hide(picker+"-empty", count != 0)
	m.setSSHCredentialPicker(picker)
}

func (m *Mod) setSSHCredentialPicker(picker string) {
	if picker == m.sshCredentialPicker {
		return
	}
	m.sshCredentialPicker = picker
	for _, id := range []string{"ssh-key", "ssh-authenticator"} {
		open := picker == id
		m.hide(id+"-picker", !open)
		m.node(id+"-choose").SetAttribute("aria-expanded", strconv.FormatBool(open))
	}
	m.dirty = true
}

func (m *Mod) chooseSSHKey(c *module.Context, path string) {
	if m.sshCredentialPicker != "ssh-key" {
		return
	}
	m.fields["ssh-key"] = path
	m.value(c, "field-ssh-key", path)
	m.setSSHCredentialPicker("")
	m.renderSSHCredentials()
}

func (m *Mod) chooseSSHAuthenticator(c *module.Context, id string) {
	if m.sshCredentialPicker != "ssh-authenticator" {
		return
	}
	m.setSSHCredentialPicker("")
	host, ok := m.findHost(id)
	if !ok || host.Protocol != store.SSH || host.SSHAuthenticator == "" {
		return
	}
	m.clearSSHAuthenticatorDraft(c)
	m.sshAuthenticatorReuse = sshAuthenticatorSource{ref: host.SSHAuthenticator, label: sshAuthenticatorLabel(host)}
	m.renderSSHAuthenticator()
}
