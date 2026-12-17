package sshclient

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"image"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// The single authenticated transport serves a shell, rejects the first SFTP
// request, then allows a single subsystem channel for the whole test.
func serveFiles(l net.Listener, cfg *ssh.ServerConfig, dir string) error {
	raw, err := l.Accept()
	if err != nil {
		return err
	}
	defer raw.Close()
	raw.SetDeadline(time.Now().Add(10 * time.Second))
	conn, channels, requests, err := ssh.NewServerConn(raw, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	go ssh.DiscardRequests(requests)
	channel, ok := <-channels
	if !ok {
		return io.EOF
	}
	shell, reqs, err := channel.Accept()
	if err != nil {
		return err
	}
	defer shell.Close()
	for _, kind := range []string{"pty-req", "shell"} {
		r := <-reqs
		if r == nil || r.Type != kind {
			return errors.New("expected " + kind)
		}
		r.Reply(true, nil)
	}
	for _, allow := range []bool{false, true} {
		ch, ok := <-channels
		if !ok {
			return io.EOF
		}
		stream, requests, err := ch.Accept()
		if err != nil {
			return err
		}
		req := <-requests
		var subsystem struct{ Name string }
		if req == nil || req.Type != "subsystem" || ssh.Unmarshal(req.Payload, &subsystem) != nil || subsystem.Name != "sftp" {
			return errors.New("expected SFTP")
		}
		req.Reply(allow, nil)
		if !allow {
			stream.Close()
			continue
		}
		server, err := sftp.NewServer(stream, sftp.WithServerWorkingDirectory(dir))
		if err != nil {
			return err
		}
		defer server.Close()
		go server.Serve()
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(shell, buf); err != nil {
		return err
	}
	if _, err := shell.Write(buf); err != nil {
		return err
	}
	_, err = shell.SendRequest("exit-status", false, make([]byte, 4))
	return err
}

func TestSFTPOverShell(t *testing.T) {
	remote, local := t.TempDir(), t.TempDir()
	_, host := testKey(t)
	password := rand.Text()
	cfg := &ssh.ServerConfig{PasswordCallback: func(_ ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
		if string(p) != password {
			return nil, errors.New("invalid test password")
		}
		return nil, nil
	}}
	cfg.AddHostKey(host)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	serverDone := make(chan error, 1)
	go func() { serverDone <- serveFiles(l, cfg, remote) }()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	input := make(chan []byte, 1)
	var output bytes.Buffer
	ready := make(chan FileRunner, 1)
	shellDone := make(chan error, 1)
	go func() {
		shellDone <- Run(ctx, Config{Endpoint: l.Addr().String(), User: "test", Password: password}, ssh.FixedHostKey(host.PublicKey()), Terminal{
			Size: image.Pt(80, 24), Input: input, Output: &output,
			Ready: func(_ CommandRunner, run FileRunner) { ready <- run },
		})
	}()
	var run FileRunner
	select {
	case run = <-ready:
	case err := <-shellDone:
		t.Fatalf("shell closed: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	list := FileRequest{Dir: "."}
	if _, err := run(ctx, list); err == nil {
		t.Fatal("server rejected SFTP, expected error")
	}
	call := func(req FileRequest) *Directory {
		t.Helper()
		dir, err := run(ctx, req)
		if err != nil {
			t.Fatalf("%+v: %v", req, err)
		}
		return dir
	}
	root := call(list).Path
	call(FileRequest{Action: MakeDirectory, Dir: root, Name: "z"})
	payload := bytes.Repeat([]byte("data\x00"), 240000)
	src := filepath.Join(local, "source")
	if err := os.WriteFile(src, payload, 0600); err != nil {
		t.Fatal(err)
	}
	const name = "a test 文件"
	up := FileRequest{Action: UploadFile, Dir: root, Name: name, LocalPath: src}
	call(up)
	dir := call(list)
	if len(dir.Entries) != 2 || dir.Entries[0].Name() != "z" || dir.Entries[1].Name() != name || dir.Entries[1].Size() != int64(len(payload)) {
		t.Fatalf("unexpected listing %+v", dir)
	}
	for _, r := range []FileRequest{up, {Action: RenameFile, Dir: root, Name: "z", NewName: name}, {Action: MakeDirectory, Dir: root, Name: "../bad"}} {
		if _, err := run(ctx, r); err == nil {
			t.Fatalf("should reject %+v", r)
		}
	}
	call(FileRequest{Action: RenameFile, Dir: root, Name: name, NewName: "result"})
	down := FileRequest{Action: DownloadFile, Dir: root, Name: "result", LocalPath: local}
	for _, r := range []FileRequest{down, {Action: UploadFile, Dir: root, Name: "incomplete", LocalPath: src}} {
		transfer, stop := context.WithCancel(ctx)
		r.Progress = func(done, total int64) { stop() }
		_, err := run(transfer, r)
		stop()
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel transfer: %v", err)
		}
	}
	if len(call(list).Entries) != 2 {
		t.Fatal("canceled upload left a file")
	}
	call(down)
	destination := filepath.Join(local, down.Name)
	if got, err := os.ReadFile(destination); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("download mismatch: %v", err)
	}
	if err := os.WriteFile(destination, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, down); err == nil {
		t.Fatal("download replaced existing file")
	}
	if got, err := os.ReadFile(destination); err != nil || string(got) != "keep" {
		t.Fatal("changed existing file")
	}
	call(FileRequest{Action: MakeDirectory, Dir: root + "/z", Name: ".nested"})
	call(FileRequest{Action: UploadFile, Dir: root + "/z/.nested", Name: ".hidden", LocalPath: src})
	call(FileRequest{Action: MakeDirectory, Dir: root, Name: "out"})
	call(FileRequest{Action: MakeDirectory, Dir: root + "/out", Name: "result"})
	move := FileRequest{Action: MoveFile, Dir: root, Names: []string{"z", "result"}, Destination: root + "/out"}
	for _, req := range []FileRequest{
		move, // Conflict on the second item must leave the first in place too.
		{Action: MoveFile, Dir: root, Name: "z", Destination: root + "/z/.nested"},
		{Action: MoveFile, Dir: root, Name: "z", Destination: root + "/result"},
		{Action: DeleteFile, Dir: root, Names: []string{"result", ".."}},
	} {
		if _, err := run(ctx, req); err == nil {
			t.Fatalf("unexpected success: %+v", req)
		}
	}
	call(FileRequest{Action: DeleteFile, Dir: root + "/out", Name: "result"})
	call(move)
	if len(call(list).Entries) != 1 || len(call(FileRequest{Dir: root + "/out/z/.nested"}).Entries) != 1 {
		t.Fatal("move lost nested files or left source entries")
	}
	if err := os.Symlink(local, filepath.Join(remote, "out", "z", "link")); err != nil {
		t.Logf("symlinks unavailable: %v", err)
	}
	remove := FileRequest{Action: DeleteFile, Dir: root + "/out", Names: []string{"z", "result"}}
	stopCtx, stop := context.WithCancel(ctx)
	defer stop()
	remove.Progress = func(done, total int64) {
		if done != 1 || total != 2 {
			t.Fatalf("unexpected delete progress %d/%d", done, total)
		}
		stop()
	}
	if _, err := run(stopCtx, remove); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation after first deletion, got %v", err)
	}
	if left := call(FileRequest{Dir: root + "/out"}).Entries; len(left) != 1 || left[0].Name() != "result" {
		t.Fatalf("unexpected entries after cancellation: %+v", left)
	}
	if b, err := os.ReadFile(src); err != nil || !bytes.Equal(b, payload) {
		t.Fatal("recursive deletion affected a symlink target")
	}
	remove = FileRequest{Action: DeleteFile, Dir: root, Name: "out"}
	call(remove)
	if _, err := run(ctx, remove); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected missing folder error, got %v", err)
	}
	if len(call(list).Entries) != 0 {
		t.Fatal("remote directory not empty")
	}
	input <- []byte("ping")
	if err := <-shellDone; err != nil {
		t.Fatal(err)
	}
	if err := <-serverDone; err != nil {
		t.Fatal(err)
	}
	if output.String() != "ping" {
		t.Fatal("shell did not survive SFTP operations")
	}
}

func TestSFTPRejectsUnsafeNames(t *testing.T) {
	for _, name := range []string{"", ".", "..", "/abs", "../file", "a/b", "a\\b", "a\x00b"} {
		if validName(name) {
			t.Errorf("accepted %q", name)
		}
	}
}
