//go:build (linux && !android && (amd64 || arm64)) || (darwin && !ios) || (windows && (amd64 || arm64))

package rustdesk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"onrdp/internal/i18n"
	"onrdp/internal/remotefs"
	"onrdp/internal/rustdesk/winsession"
)

// RustDesk authenticates file transfers separately from screen sharing. Keep
// a single lazy channel per desktop and never replay an interrupted operation.
type fileChannel struct {
	mu             sync.Mutex
	parent         context.Context
	network        Network
	host, password string
	core           *core
	s              *session
	unregister     func()
	home           string
	windows        bool
	nextID         int32
	selected       atomic.Pointer[winsession.Session]
}

func (c *Client) Files() remotefs.FileRunner {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.active == nil {
		return nil
	}
	return c.active.files.run
}

func (f *fileChannel) close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.disconnect()
}

func (f *fileChannel) disconnect() {
	if f.s != nil {
		f.s.cancel()
		f.s.closeCore(f.core)
		f.unregister()
		f.s = nil
		f.home = ""
		f.windows = false
	}
}

type fileRequest struct {
	*fileChannel
	ctx context.Context
}

func (f *fileChannel) run(parent context.Context, r remotefs.FileRequest) (*remotefs.Directory, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.parent.Err() != nil {
		return nil, context.Canceled
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	stop := context.AfterFunc(f.parent, cancel)
	defer stop()
	b := fileRequest{f, ctx}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if f.s == nil {
		if err := b.connect(); err != nil {
			f.disconnect()
			return nil, err
		}
	}
	if f.windows && r.Action != remotefs.ListFiles {
		if r.Dir == "/" {
			return nil, os.ErrPermission
		}
		for _, name := range append([]string{r.NewName}, r.Targets()...) {
			if strings.ContainsAny(name, ":*?\"<>|") || strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
				return nil, os.ErrInvalid
			}
		}
	}
	dir, err := r.Run(ctx, b)
	if errors.Is(err, io.EOF) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		f.disconnect()
	}
	return dir, err
}

func (b fileRequest) connect() error {
	target, err := b.network.Target(b.host)
	if err != nil {
		return err
	}
	b.core, err = loadCore()
	if err != nil {
		return err
	}
	s := newSession(b.parent)
	if err = s.add(b.core, target, b.password, b.network.ForceRelay, true); err != nil {
		s.cancel()
		return err
	}
	b.s = s
	port, unregister := registerPort(s.receive)
	b.unregister = unregister
	b.core.start(port, b.core.bytes(s.id[:]), b.core.str(target))
	// The initial listing is unsolicited and may omit hidden files. Consume
	// it before issuing a request so it cannot satisfy a subsequent refresh.
	var ready bool
	var home string
	for !ready || home == "" {
		e, err := b.next()
		if err != nil {
			return err
		}
		switch e.Name {
		case "peer_info":
			b.windows = e.Platform == "Windows"
			ready = true
		case "file_dir":
			var d fileDirectory
			if err := json.Unmarshal([]byte(e.Value), &d); err != nil {
				return err
			}
			home = d.Path
		case "job_error":
			return fmt.Errorf("RustDesk: %s", e.Err)
		}
	}
	b.home = b.uiPath(home)
	if !path.IsAbs(b.home) {
		return os.ErrInvalid
	}
	return nil
}

type fileEvent struct {
	Name, Type, Text, Title, Platform, Value, ID, Err, File string
	Finished                                                string `json:"finished_size"`
	WindowsSessions                                         string `json:"windows_sessions"`
}

func (b fileRequest) next() (fileEvent, error) {
	var e fileEvent
	timer := time.NewTimer(60 * time.Second)
	defer timer.Stop()
	for {
		if err := b.ctx.Err(); err != nil {
			return e, err
		}
		s := b.s
		s.mu.Lock()
		if len(s.events) == 0 {
			s.mu.Unlock()
			select {
			case <-s.signal:
				continue
			case <-b.ctx.Done():
				return e, b.ctx.Err()
			case <-timer.C:
				return e, context.DeadlineExceeded
			}
		}
		raw := s.events[0].text
		s.events = s.events[1:]
		s.mu.Unlock()
		if raw == "close" {
			return e, io.EOF
		}
		e = fileEvent{}
		if err := json.Unmarshal([]byte(raw), &e); err != nil {
			return e, err
		}
		switch e.Name {
		case "set_multiple_windows_session":
			sid, err := b.fileSessionID(e.WindowsSessions)
			if err != nil {
				return e, err
			}
			if err := s.selectWindowsSession(b.core, sid); err != nil {
				return e, err
			}
		case "msgbox":
			switch e.Type {
			case "input-password", "re-input-password":
				return e, i18n.NewError("请在主机设置中填写正确的 RustDesk 密码")
			case "input-2fa":
				return e, i18n.NewError("此 RustDesk 主机要求双重认证")
			case "error":
				return e, fmt.Errorf("RustDesk: %s %s", e.Title, e.Text)
			}
		case "permission":
			if e.File == "false" {
				return e, os.ErrPermission
			}
		case "file_dir", "peer_info", "job_error", "job_done", "job_progress", "override_file_confirm":
			return e, nil
		}
	}
}

// Never silently follow a recycled SID into another user's files.
func (f *fileChannel) fileSessionID(raw string) (string, error) {
	p, err := winsession.Parse(raw)
	if err != nil {
		return "", err
	}
	if selected := f.selected.Load(); selected != nil {
		if current, ok := p.Find(selected.SID); ok && current == *selected {
			return selected.SID, nil
		}
	}
	return "", i18n.NewError("Windows 会话已变化，请重新连接桌面后再打开文件")
}

func (f *fileChannel) uiPath(p string) string {
	if f.windows && p != "/" {
		p = "/" + strings.ReplaceAll(p, "\\", "/")
	}
	return path.Clean(p)
}
func (f *fileChannel) wirePath(p string) string {
	if !f.windows || p == "/" {
		return p
	}
	p = strings.TrimPrefix(p, "/")
	if len(p) == 2 && p[1] == ':' {
		p += "/"
	}
	return strings.ReplaceAll(p, "/", "\\")
}

type fileDirectory struct {
	Path    string
	ID      int
	Entries []struct {
		Name     string
		Size     int64
		Type     int   `json:"entry_type"`
		Modified int64 `json:"modified_time"`
	}
}

func (d fileDirectory) listing(dir string, windows bool) (*remotefs.Directory, error) {
	result := &remotefs.Directory{Path: dir, Windows: windows, NoMove: true, NoPermissions: true}
	for _, item := range d.Entries {
		if !remotefs.ValidName(item.Name) || item.Size < 0 || (windows && dir != "/" && strings.Contains(item.Name, ":")) {
			return nil, os.ErrInvalid
		}
		e := remotefs.Entry{Filename: item.Name, Bytes: item.Size, Modified: time.Unix(item.Modified, 0)}
		switch item.Type {
		case 0, 3:
			e.Permissions = os.ModeDir
		case 2, 5:
			e.Permissions = os.ModeSymlink
		case 4:
		default:
			e.Permissions = os.ModeIrregular
		}
		result.Entries = append(result.Entries, e)
	}
	return result, nil
}

func (b fileRequest) invoke(fn func(int64, *wireBytes)) error {
	if err := b.ctx.Err(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(b.ctx, 5*time.Second)
	defer cancel()
	_, err := call(ctx, func(port int64) { fn(port, b.core.bytes(b.s.id[:])) })
	return err
}

func (b fileRequest) List(dir string) (*remotefs.Directory, error) {
	if dir == "." {
		dir = b.home
	}
	if b.windows && dir != "/" {
		if len(dir) < 3 || dir[2] != ':' || !strings.ContainsAny(dir[1:2], "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ") || (len(dir) > 3 && dir[3] != '/') || strings.ContainsAny(dir[3:], ":\\") {
			return nil, os.ErrInvalid
		}
	}
	if err := b.invoke(func(port int64, id *wireBytes) {
		b.core.readDir(port, id, b.core.str(b.wirePath(dir)), true)
	}); err != nil {
		return nil, err
	}
	for {
		e, err := b.next()
		if err != nil {
			return nil, err
		}
		if e.Name == "job_error" && e.ID == "0" {
			return nil, fmt.Errorf("RustDesk: %s", e.Err)
		}
		if e.Name != "file_dir" {
			continue
		}
		var d fileDirectory
		if err := json.Unmarshal([]byte(e.Value), &d); err != nil {
			return nil, err
		}
		if d.ID == 0 && b.uiPath(d.Path) == dir {
			return d.listing(dir, b.windows)
		}
	}
}

func (b fileRequest) Lstat(target string) (os.FileInfo, error) {
	dir, err := b.List(path.Dir(target))
	if err != nil {
		return nil, err
	}
	name := path.Base(target)
	for _, e := range dir.Entries {
		if e.Name() == name || b.windows && strings.EqualFold(e.Name(), name) {
			return e, nil
		}
	}
	return nil, os.ErrNotExist
}

func (b fileRequest) job(start func(int64, *wireBytes, int32), progress func(int64)) error {
	b.nextID++
	n := b.nextID
	if err := b.invoke(func(port int64, id *wireBytes) { start(port, id, n) }); err != nil {
		return err
	}
	for {
		e, err := b.next()
		if err == nil && e.ID != strconv.Itoa(int(n)) {
			continue
		}
		if err == nil {
			switch e.Name {
			case "job_done":
				return nil
			case "job_error":
				return fmt.Errorf("RustDesk: %s", e.Err)
			case "override_file_confirm":
				err = i18n.NewError("目标位置已存在同名文件或文件夹")
			case "job_progress":
				if progress != nil {
					done, _ := strconv.ParseFloat(e.Finished, 64)
					progress(int64(done))
				}
			}
		}
		if err != nil {
			_, _ = b.s.call(func(port int64) { b.core.cancelJob(port, b.core.bytes(b.s.id[:]), n) })
			return err
		}
	}
}

func (b fileRequest) Mkdir(target string) error {
	return b.job(func(port int64, id *wireBytes, n int32) {
		b.core.mkdir(port, id, n, b.core.str(b.wirePath(target)), true)
	}, nil)
}

func (b fileRequest) Rename(from, to string) error {
	if path.Dir(from) != path.Dir(to) {
		return errors.ErrUnsupported
	}
	return b.job(func(port int64, id *wireBytes, n int32) {
		b.core.rename(port, id, n, b.core.str(b.wirePath(from)), b.core.str(path.Base(to)), true)
	}, nil)
}

func (b fileRequest) Delete(target string) error {
	entry, err := b.Lstat(target)
	if err != nil {
		return err
	}
	return b.remove(target, entry)
}

func (b fileRequest) remove(target string, entry os.FileInfo) error {
	if entry.IsDir() {
		dir, err := b.List(target)
		if err != nil {
			return err
		}
		for _, child := range dir.Entries {
			if err := b.remove(path.Join(target, child.Name()), child); err != nil {
				return err
			}
		}
	}
	return b.job(func(port int64, id *wireBytes, n int32) {
		q := b.core.str(b.wirePath(target))
		if entry.IsDir() {
			b.core.removeEmptyDirs(port, id, n, q, true)
		} else {
			b.core.removeFile(port, id, n, q, 0, true)
		}
	}, nil)
}

func (b fileRequest) transferFile(r remotefs.FileRequest, from, to string, size int64) error {
	return b.job(func(port int64, id *wireBytes, n int32) {
		b.core.transfer(port, id, n, b.core.str(from), b.core.str(to), 0, true, r.Action == remotefs.DownloadFile, false)
	}, func(done int64) {
		if r.Progress != nil {
			r.Progress(done, size)
		}
	})
}

func (b fileRequest) Upload(r remotefs.FileRequest, target string, src *os.File, size int64) error {
	return b.transferFile(r, src.Name(), b.wirePath(target), size)
}

func (b fileRequest) Download(r remotefs.FileRequest, target string, dst *os.File, size int64) error {
	// The native API accepts only paths. Give it a private staging directory
	// and publish through the exclusive, rooted destination selected by Go.
	tmp, err := os.MkdirTemp("", "onrdp-rustdesk-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	file := filepath.Join(tmp, "download")
	if err = b.transferFile(r, b.wirePath(target), file, size); err != nil {
		return err
	}
	root, err := os.OpenRoot(tmp)
	if err != nil {
		return err
	}
	defer root.Close()
	src, err := root.Open("download")
	if err != nil {
		return err
	}
	defer src.Close()
	r.Progress = nil
	return r.CopyFile(b.ctx, dst, src, size)
}
