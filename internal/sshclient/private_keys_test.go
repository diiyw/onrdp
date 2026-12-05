package sshclient

import (
	"encoding/pem"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestPrivateKeyPaths(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".ssh")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	key, signer := testKey(t)
	plain, err := ssh.MarshalPrivateKey(key, "")
	if err != nil {
		t.Fatal(err)
	}
	locked, err := ssh.MarshalPrivateKeyWithPassphrase(key, "", []byte("test-only"))
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{
		"custom-key":      pem.EncodeToMemory(plain),
		"encrypted-key":   pem.EncodeToMemory(locked),
		"custom-key.pub":  ssh.MarshalAuthorizedKey(signer.PublicKey()),
		"authorized_keys": ssh.MarshalAuthorizedKey(signer.PublicKey()),
		"config":          []byte("Host example\n  User tester\n"),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"~/.ssh/custom-key", "~/.ssh/encrypted-key"}
	if got := PrivateKeyPaths(home, nil); !slices.Equal(got, want) {
		t.Fatalf("detected paths = %q, want %q", got, want)
	}
	remembered := []string{filepath.Join(home, "outside"), filepath.Join(dir, "custom-key"), "~/.ssh/custom-key"}
	want = append(want, remembered[0])
	slices.Sort(want)
	if got := PrivateKeyPaths(home, remembered); !slices.Equal(got, want) {
		t.Fatalf("available paths = %q, want %q", got, want)
	}
}
