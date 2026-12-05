package sshclient

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/crypto/ssh"
	"onrdp/internal/i18n"
)

// PrivateKeyPaths lists saved paths and usable private keys found in the home directory's .ssh folder.
func PrivateKeyPaths(home string, saved []string) []string {
	paths := make(map[string]string)
	for _, path := range saved {
		resolved := path
		if home != "" && strings.HasPrefix(path, "~/") {
			resolved = filepath.Join(home, path[2:])
		}
		paths[filepath.Clean(resolved)] = path
	}
	if home != "" {
		dir := filepath.Join(home, ".ssh")
		entries, _ := os.ReadDir(dir)
		for _, entry := range entries {
			name := entry.Name()
			path := filepath.Join(dir, name)
			if _, known := paths[path]; known || entry.IsDir() || strings.HasSuffix(name, ".pub") {
				continue
			}
			if isPrivateKey(path) {
				paths[path] = "~/.ssh/" + name
			}
		}
	}
	return slices.Sorted(maps.Values(paths))
}

func isPrivateKey(path string) bool {
	key, err := readPrivateKey(path)
	if err != nil {
		return false
	}
	defer clear(key)
	_, err = ssh.ParsePrivateKey(key)
	var locked *ssh.PassphraseMissingError
	return err == nil || errors.As(err, &locked)
}

func readPrivateKey(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil, i18n.NewError("请选择有效的 SSH 私钥文件")
	}
	return os.ReadFile(path)
}
