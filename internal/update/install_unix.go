//go:build !windows

package update

import (
	"errors"
	"os/exec"
	"runtime"
)

func openInstaller(path string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("/usr/bin/open", path).Run()
	case "linux":
		cmd := exec.Command("x-terminal-emulator", "-e", "/usr/bin/sudo", "/usr/bin/apt", "install", "--", path)
		if err := cmd.Start(); err != nil {
			return err
		}
		go func() { _ = cmd.Wait() }()
		return nil
	default:
		return errors.New("no installer for this platform")
	}
}
