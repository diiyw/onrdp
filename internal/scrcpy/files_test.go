package scrcpy

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"onrdp/internal/remotefs"
)

func TestDeviceFiles(t *testing.T) {
	// Run against an explicitly selected device, or emulate adb shell locally.
	serial := os.Getenv("ONRDP_ADB_TEST_SERIAL")
	base := "/sdcard"
	adb := "adb"
	if serial == "" {
		if runtime.GOOS != "linux" {
			t.Skip("local adb fixture needs GNU find")
		}
		serial = "test-device"
		base = t.TempDir()
		adb = filepath.Join(t.TempDir(), "adb")
		if err := os.WriteFile(adb, []byte(`#!/bin/sh
[ "$1 $2 $3 $4" = "-s test-device shell -T" ] || exit 1
exec sh -c "$5"
`), 0700); err != nil {
			t.Fatal(err)
		}
	} else if _, err := exec.LookPath(adb); err != nil {
		t.Fatal(err)
	}
	run := Tools{ADB: adb}.Files(serial)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	call := func(req remotefs.FileRequest) *remotefs.Directory {
		t.Helper()
		dir, err := run(ctx, req)
		if err != nil {
			t.Fatalf("%+v: %v", req, err)
		}
		return dir
	}
	name := "onrdp-test-" + rand.Text()
	call(remotefs.FileRequest{Action: remotefs.MakeDirectory, Dir: base, Name: name})
	defer call(remotefs.FileRequest{Action: remotefs.DeleteFile, Dir: base, Name: name})
	dir := call(remotefs.FileRequest{Dir: path.Join(base, name)}).Path
	local := t.TempDir()
	src := filepath.Join(local, "source")
	data := bytes.Repeat([]byte("a\x00\r\n\xff"), 200000)
	if err := os.WriteFile(src, data, 0600); err != nil {
		t.Fatal(err)
	}
	const file = " .a '中文' $(echo hi)"
	upload := remotefs.FileRequest{Action: remotefs.UploadFile, Dir: dir, Name: file, LocalPath: src}
	call(upload)
	if _, err := run(ctx, upload); err == nil {
		t.Fatal("overwrote existing file")
	}
	call(remotefs.FileRequest{Action: remotefs.MakeDirectory, Dir: dir, Name: "out"})
	entries := call(remotefs.FileRequest{Dir: dir}).Entries
	if len(entries) != 2 || !entries[0].IsDir() || entries[1].Name() != file || entries[1].Size() != int64(len(data)) {
		t.Fatalf("listing: %+v", entries)
	}
	call(remotefs.FileRequest{Action: remotefs.DownloadFile, Dir: dir, Name: file, LocalPath: local})
	if got, err := os.ReadFile(filepath.Join(local, file)); err != nil || !bytes.Equal(data, got) {
		t.Fatalf("download got %d bytes, err %v", len(got), err)
	}
	call(remotefs.FileRequest{Action: remotefs.RenameFile, Dir: dir, Name: file, NewName: "new"})
	call(remotefs.FileRequest{Action: remotefs.MoveFile, Dir: dir, Name: "new", Destination: path.Join(dir, "out")})
	child, stop := context.WithCancel(ctx)
	defer stop()
	upload.Progress = func(int64, int64) { stop() }
	if _, err := run(child, upload); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel upload: %v", err)
	}
	if entries := call(remotefs.FileRequest{Dir: dir}).Entries; len(entries) != 1 {
		t.Fatalf("incomplete file: %+v", entries)
	}
}
