// Package remotefs implements the file operations shared by connected sessions.
package remotefs

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"onrdp/internal/i18n"
)

type FileAction int

const (
	ListFiles FileAction = iota
	MakeDirectory
	RenameFile
	DeleteFile
	MoveFile
	UploadFile
	DownloadFile
)

type FileRequest struct {
	Action             FileAction
	Dir, Name, NewName string
	Names              []string // Multiple selections for delete and move, in display order.
	Destination        string   // Remote directory for move.
	LocalPath          string   // Source file for upload, destination folder for download.
	Progress           func(done, total int64)
}

type Directory struct {
	Path          string
	Entries       []os.FileInfo
	Windows       bool // Drive paths are represented as /C:/... in the panel.
	NoPermissions bool // Listing has no POSIX permissions.
	NoMove        bool // Backend can only rename within this directory.
}

// FileRunner is used serially by one session. Only ListFiles returns a directory.
type FileRunner func(context.Context, FileRequest) (*Directory, error)

// Backend is bound to the context of a single request. Paths use slash
// separators, including /C:/... on Windows peers.
type Backend interface {
	List(string) (*Directory, error)
	Lstat(string) (os.FileInfo, error)
	Mkdir(string) error
	Rename(string, string) error
	Delete(string) error
	Upload(FileRequest, string, *os.File, int64) error
	Download(FileRequest, string, *os.File, int64) error
}

type Entry struct {
	Filename    string
	Bytes       int64
	Modified    time.Time
	Permissions os.FileMode
}

func (e Entry) Name() string       { return e.Filename }
func (e Entry) Size() int64        { return e.Bytes }
func (e Entry) ModTime() time.Time { return e.Modified }
func (e Entry) Mode() os.FileMode  { return e.Permissions }
func (e Entry) IsDir() bool        { return e.Mode().IsDir() }
func (e Entry) Sys() any           { return nil }

func ValidName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\\x00")
}

func (r FileRequest) Run(ctx context.Context, c Backend) (*Directory, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.ContainsRune(r.Dir, 0) || (r.Dir != "." && !path.IsAbs(r.Dir)) {
		return nil, os.ErrInvalid
	}
	if r.Action == ListFiles {
		dir, err := c.List(r.Dir)
		if err != nil {
			return nil, err
		}
		if !path.IsAbs(dir.Path) || strings.ContainsRune(dir.Path, 0) {
			return nil, os.ErrInvalid
		}
		slices.SortFunc(dir.Entries, func(a, b os.FileInfo) int {
			if a.IsDir() != b.IsDir() {
				if a.IsDir() {
					return -1
				}
				return 1
			}
			return strings.Compare(a.Name(), b.Name())
		})
		return dir, nil
	}
	if r.Action == DeleteFile || r.Action == MoveFile {
		return nil, r.changeEntries(ctx, c)
	}
	if !path.IsAbs(r.Dir) || !ValidName(r.Name) || (r.Action == RenameFile && !ValidName(r.NewName)) {
		return nil, i18n.NewError("请输入有效的文件或文件夹名称")
	}
	target := path.Join(r.Dir, r.Name)
	switch r.Action {
	case MakeDirectory:
		return nil, c.Mkdir(target)
	case RenameFile:
		newPath := path.Join(r.Dir, r.NewName)
		if err := checkDestination(c, newPath); err != nil {
			return nil, err
		}
		return nil, c.Rename(target, newPath)
	case UploadFile:
		return nil, r.upload(c, target)
	case DownloadFile:
		return nil, r.download(c, target)
	default:
		return nil, errors.New("unknown file operation")
	}
}

func (r FileRequest) Targets() []string {
	if len(r.Names) > 0 {
		return r.Names
	}
	return []string{r.Name}
}

func (r FileRequest) changeEntries(ctx context.Context, c Backend) error {
	names := r.Targets()
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if !path.IsAbs(r.Dir) || !ValidName(name) || seen[name] {
			return i18n.NewError("请输入有效的文件或文件夹名称")
		}
		seen[name] = true
	}
	var dest string
	if r.Action == MoveFile {
		if !path.IsAbs(r.Destination) || strings.ContainsRune(r.Destination, '\x00') {
			return i18n.NewError("请选择其他已有的目标文件夹")
		}
		var err error
		resolver, ok := c.(interface{ ResolveDir(string) (string, error) })
		if !ok {
			return errors.ErrUnsupported
		}
		dest, err = resolver.ResolveDir(r.Destination)
		if err != nil {
			return err
		}
		if !path.IsAbs(dest) || dest == r.Dir {
			return i18n.NewError("请选择其他已有的目标文件夹")
		}
		// Check the entire selection before moving anything. A destination
		// reached through a symlink can still be inside a selected folder.
		for _, name := range names {
			if err := ctx.Err(); err != nil {
				return err
			}
			source := path.Join(r.Dir, name)
			if dest == source || strings.HasPrefix(dest, source+"/") {
				return i18n.NewError("无法将文件夹移到自身或其子文件夹中")
			}
			if err := checkDestination(c, path.Join(dest, name)); err != nil {
				return err
			}
		}
	}
	for i, name := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		target := path.Join(r.Dir, name)
		var err error
		if r.Action == MoveFile {
			err = c.Rename(target, path.Join(dest, name))
		} else {
			err = c.Delete(target)
		}
		if err != nil {
			return err
		}
		if r.Progress != nil {
			r.Progress(int64(i+1), int64(len(names)))
		}
	}
	return nil
}

func checkDestination(c Backend, target string) error {
	_, err := c.Lstat(target)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil
	case err == nil:
		return i18n.NewError("目标位置已存在同名文件或文件夹")
	default:
		return err
	}
}

func (r FileRequest) upload(c Backend, target string) error {
	info, err := os.Stat(r.LocalPath)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return i18n.NewError("仅支持传输普通文件")
	}
	src, err := os.Open(r.LocalPath)
	if err != nil {
		return err
	}
	defer src.Close()
	if err := checkDestination(c, target); err != nil {
		return err
	}

	return c.Upload(r, target, src, info.Size())
}

func (r FileRequest) download(c Backend, target string) error {
	// The filename comes from the server. Confine writes to the selected
	// local folder and never follow an existing file or symlink.
	name, err := filepath.Localize(r.Name)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(r.LocalPath)
	if err != nil {
		return err
	}
	defer root.Close()
	info, err := c.Lstat(target)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return i18n.NewError("仅支持传输普通文件")
	}
	dst, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		return i18n.NewError("目标位置已存在同名文件或文件夹")
	}
	if err != nil {
		return err
	}
	err = c.Download(r, target, dst, info.Size())
	closeErr := dst.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		_ = root.Remove(name)
		return err
	}
	return nil
}

type transferWriter struct {
	io.Writer
	ctx         context.Context
	done, total int64
	progress    func(done, total int64)
}

func (w *transferWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if int64(len(p)) > w.total-w.done {
		return 0, i18n.NewError("传输期间文件大小发生变化")
	}
	n, err := w.Writer.Write(p)
	w.done += int64(n)
	if w.progress != nil {
		w.progress(w.done, w.total)
	}
	return n, err
}

func (r FileRequest) CopyFile(ctx context.Context, dst io.Writer, src io.Reader, size int64) error {
	w := &transferWriter{Writer: dst, ctx: ctx, total: size, progress: r.Progress}
	var n int64
	var err error
	if r.Action == UploadFile {
		// Batch multiple SFTP packets per round trip. Hide os.File.WriteTo
		// so CopyBuffer uses our buffer even when the source is a local file.
		n, err = io.CopyBuffer(w, struct{ io.Reader }{src}, make([]byte, 512<<10))
	} else {
		n, err = io.Copy(w, src)
	}
	if err != nil {
		return err
	}
	if n != size {
		return i18n.NewError("传输期间文件大小发生变化")
	}
	return ctx.Err()
}
