package sshclient

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"onrdp/internal/i18n"
	"onrdp/internal/remotefs"
)

type FileAction = remotefs.FileAction
type FileRequest = remotefs.FileRequest
type FileRunner = remotefs.FileRunner
type Directory = remotefs.Directory

const (
	ListFiles     = remotefs.ListFiles
	MakeDirectory = remotefs.MakeDirectory
	RenameFile    = remotefs.RenameFile
	DeleteFile    = remotefs.DeleteFile
	MoveFile      = remotefs.MoveFile
	UploadFile    = remotefs.UploadFile
	DownloadFile  = remotefs.DownloadFile
)

// Open the subsystem lazily. The shell owns the underlying transport, so
// closing the tab also releases the SFTP channel and unblocks pending I/O.
func newFileRunner(client *ssh.Client) FileRunner {
	var files *sftp.Client
	return func(ctx context.Context, req FileRequest) (*Directory, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if files == nil {
			c, err := sftp.NewClient(client, sftp.UseConcurrentWrites(true))
			if err != nil {
				return nil, i18n.NewError("无法打开 SFTP，请检查服务器是否已启用该服务（%s）", err)
			}
			files = c
		}
		dir, err := req.Run(ctx, sftpBackend{files, ctx})
		if errors.Is(err, sftp.ErrSSHFxConnectionLost) {
			// A later manual retry can open a new channel. Never replay a write.
			files = nil
		}
		return dir, err
	}
}

type sftpBackend struct {
	*sftp.Client
	ctx context.Context
}

func (c sftpBackend) List(dir string) (*Directory, error) {
	dir, err := c.RealPath(dir)
	if err != nil {
		return nil, err
	}
	entries, err := c.ReadDirContext(c.ctx, dir)
	return &Directory{Path: dir, Entries: entries}, err
}

func (c sftpBackend) ResolveDir(dir string) (string, error) {
	dest, err := c.RealPath(dir)
	if err != nil {
		return "", err
	}
	info, err := c.Stat(dest)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", i18n.NewError("请选择其他已有的目标文件夹")
	}
	return dest, nil
}

func (c sftpBackend) Delete(target string) error { return removeEntry(c.ctx, c.Client, target) }

func validName(name string) bool { return remotefs.ValidName(name) }

// Delete only the selected tree. Lstat treats links (including links to
// directories) as leaves. Rmdir fails if new children arrive during deletion.
func removeEntry(ctx context.Context, c *sftp.Client, target string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := c.Lstat(target)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return c.Remove(target)
	}
	entries, err := c.ReadDirContext(ctx, target)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !validName(entry.Name()) {
			return i18n.NewError("请输入有效的文件或文件夹名称")
		}
		if err := removeEntry(ctx, c, path.Join(target, entry.Name())); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return c.RemoveDirectory(target)
}

func (c sftpBackend) Upload(r FileRequest, target string, src *os.File, size int64) error {
	// Publish only complete uploads. SFTP v3 RENAME fails if target exists.
	temp := path.Join(r.Dir, ".onrdp-"+rand.Text()+".part")
	dst, err := c.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY)
	if err != nil {
		return err
	}
	err = r.CopyFile(c.ctx, dst, src, size)
	if closeErr := dst.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = c.Rename(temp, target)
	}
	if err != nil {
		_ = c.Remove(temp)
	}
	return err
}

func (c sftpBackend) Download(r FileRequest, target string, dst *os.File, size int64) error {
	src, err := c.Open(target)
	if err != nil {
		return err
	}
	defer src.Close()
	return r.CopyFile(c.ctx, dst, src, size)
}
