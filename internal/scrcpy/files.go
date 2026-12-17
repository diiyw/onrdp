package scrcpy

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"os"
	"os/exec"
	"path"
	"strconv"
	"strings"
	"time"

	"onrdp/internal/remotefs"
)

// Always select the transport of the mirror, even with one connected device.
func (t Tools) Files(serial string) remotefs.FileRunner {
	return func(ctx context.Context, r remotefs.FileRequest) (*remotefs.Directory, error) {
		if serial == "" {
			return nil, os.ErrInvalid
		}
		return r.Run(ctx, adbFiles{t, serial, ctx})
	}
}

type adbFiles struct {
	Tools
	serial string
	ctx    context.Context
}

// adb shell joins its arguments into a shell command. Quote even paths that
// came from an earlier listing, including embedded quotes and newlines.
func adbQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func (a adbFiles) shell(script string) *exec.Cmd {
	return a.command(a.ctx, "-s", a.serial, "shell", "-T", script)
}

func (a adbFiles) output(script string) (string, error) {
	out, err := a.shell(script).Output()
	var exit *exec.ExitError
	if a.ctx.Err() != nil {
		return "", a.ctx.Err()
	}
	if errors.As(err, &exit) && len(exit.Stderr) != 0 {
		return "", errors.New(strings.TrimSpace(string(exit.Stderr)))
	}
	return string(out), err
}

func (a adbFiles) ResolveDir(dir string) (string, error) {
	out, err := a.output("cd -P " + adbQuote(dir) + " && pwd -P")
	return strings.TrimSuffix(out, "\n"), err
}

// NUL records keep names with whitespace intact and avoid a round trip per file.
const adbFormat = ` -printf '%M %m %s %T@ %P\0'`

func (a adbFiles) List(dir string) (*remotefs.Directory, error) {
	if dir == "." {
		dir = "/sdcard"
	}
	data, err := a.output("cd -P " + adbQuote(dir) + ` && printf '%s\000' "$PWD" && find . -mindepth 1 -maxdepth 1` + adbFormat)
	if err != nil {
		return nil, err
	}
	resolved, records, ok := strings.Cut(data, "\x00")
	if !ok || !path.IsAbs(resolved) {
		return nil, os.ErrInvalid
	}
	result := &remotefs.Directory{Path: resolved}
	for records != "" {
		record, rest, ok := strings.Cut(records, "\x00")
		if !ok {
			return nil, os.ErrInvalid
		}
		entry, err := adbEntry(record)
		if err != nil {
			return nil, err
		}
		result.Entries = append(result.Entries, entry)
		records = rest
	}
	return result, nil
}

func adbEntry(record string) (remotefs.Entry, error) {
	var e remotefs.Entry
	fields := strings.SplitN(record, " ", 5)
	if len(fields) != 5 || fields[0] == "" {
		return e, os.ErrInvalid
	}
	mode, e1 := strconv.ParseUint(fields[1], 8, 32)
	size, e2 := strconv.ParseInt(fields[2], 10, 64)
	seconds, _, _ := strings.Cut(fields[3], ".")
	stamp, e3 := strconv.ParseInt(seconds, 10, 64)
	if e1 != nil || e2 != nil || e3 != nil || size < 0 {
		return e, os.ErrInvalid
	}
	e = remotefs.Entry{Filename: fields[4], Bytes: size, Modified: time.Unix(stamp, 0), Permissions: os.FileMode(mode) & 0777}
	switch fields[0][0] {
	case 'd':
		e.Permissions |= os.ModeDir
	case 'l':
		e.Permissions |= os.ModeSymlink
	case '-':
	default:
		e.Permissions |= os.ModeIrregular
	}
	return e, nil
}

func (a adbFiles) Lstat(target string) (os.FileInfo, error) {
	q := adbQuote(target)
	data, err := a.output("if [ -e " + q + " ] || [ -L " + q + " ]; then find " + q + " -maxdepth 0" + adbFormat + "; fi")
	if err != nil {
		return nil, err
	}
	if data == "" {
		return nil, os.ErrNotExist
	}
	entry, err := adbEntry(strings.TrimSuffix(data, "\x00"))
	entry.Filename = path.Base(target)
	return entry, err
}

func (a adbFiles) Mkdir(target string) error {
	_, err := a.output("mkdir " + adbQuote(target))
	return err
}

func (a adbFiles) Rename(src, dst string) error {
	// mv -n can report success when it skips an existing destination.
	q := adbQuote(src)
	_, err := a.output("mv -nT " + q + " " + adbQuote(dst) + " && ! [ -e " + q + " ] && ! [ -L " + q + " ]")
	return err
}

func (a adbFiles) Delete(target string) error {
	_, err := a.output("rm -r " + adbQuote(target))
	return err
}

func (a adbFiles) Upload(r remotefs.FileRequest, target string, src *os.File, size int64) error {
	temp := path.Join(r.Dir, ".onrdp-"+rand.Text()+".part")
	cmd := a.shell("set -C; cat > " + adbQuote(temp))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	err = r.CopyFile(a.ctx, stdin, src, size)
	stdin.Close()
	if waitErr := cmd.Wait(); waitErr != nil {
		if stderr.Len() > 0 {
			err = errors.New(strings.TrimSpace(stderr.String()))
		} else if err == nil {
			err = waitErr
		}
	}
	if err == nil {
		err = a.Rename(temp, target)
	}
	if a.ctx.Err() != nil {
		err = a.ctx.Err()
	}
	if err != nil {
		cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		a.ctx = cleanup
		_, _ = a.output("rm -f " + adbQuote(temp))
	}
	return err
}

func (a adbFiles) Download(r remotefs.FileRequest, target string, dst *os.File, size int64) error {
	q := adbQuote(target)
	cmd := a.shell("[ ! -L " + q + " ] && [ -f " + q + " ] && cat " + q)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	err = r.CopyFile(a.ctx, dst, stdout, size)
	stdout.Close()
	if waitErr := cmd.Wait(); err == nil {
		err = waitErr
	}
	if a.ctx.Err() != nil {
		return a.ctx.Err()
	}
	return err
}
