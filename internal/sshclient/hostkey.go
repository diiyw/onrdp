// Package sshclient opens interactive SSH shells for desktop sessions.
package sshclient

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/ssh"
	"onrdp/internal/i18n"
)

// HostKeyVerifier pins the exact server key per endpoint. A second window or
// process may finish confirming the same endpoint while the prompt is open.
func HostKeyVerifier(dir string, confirm func(string, string) bool) ssh.HostKeyCallback {
	return hostKeyVerifier(dir, confirm, true)
}

// SessionHostKeyVerifier checks existing pins and lets the user accept an
// unrecognized host key for the current session without writing a new pin.
func SessionHostKeyVerifier(dir string, confirm func(string, string) bool) ssh.HostKeyCallback {
	return hostKeyVerifier(dir, confirm, false)
}

func hostKeyVerifier(dir string, confirm func(string, string) bool, persist bool) ssh.HostKeyCallback {
	return func(endpoint string, _ net.Addr, key ssh.PublicKey) error {
		path := filepath.Join(dir, fmt.Sprintf("%x.pub", sha256.Sum256([]byte(strings.ToLower(endpoint)))))
		expected := ssh.MarshalAuthorizedKey(key)
		check := func() error {
			raw, err := os.ReadFile(path)
			if err == nil && !bytes.Equal(raw, expected) {
				return i18n.NewError("SSH 主机密钥已更改，连接已终止")
			}
			return err
		}
		if err := check(); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if !confirm(endpoint, ssh.FingerprintSHA256(key)) {
			return i18n.NewError("未信任此 SSH 主机")
		}
		if !persist {
			if err := check(); !errors.Is(err, os.ErrNotExist) {
				return err
			}
			return nil
		}
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		file, err := os.CreateTemp(dir, ".key-*")
		if err != nil {
			return err
		}
		defer os.Remove(file.Name())
		_, err = file.Write(expected)
		if err = errors.Join(err, file.Close()); err != nil {
			return err
		}
		// Publish only a complete key, without replacing an existing pin.
		err = os.Link(file.Name(), path)
		if errors.Is(err, os.ErrExist) {
			return check()
		}
		return err
	}
}
