//go:build linux && !android && (amd64 || arm64)

package rustdesk

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"testing"
	"time"

	"onrdp/internal/rdpclient"
	"onrdp/internal/remotefs"
)

func TestFileListing(t *testing.T) {
	var d fileDirectory
	err := json.Unmarshal([]byte(`{"path":"C:\\Users","entries":[{"entry_type":0,"name":"test"},{"entry_type":2,"name":"link"},{"entry_type":4,"name":"a","size":23},{"entry_type":5,"name":"b"}]}`), &d)
	if err != nil {
		t.Fatal(err)
	}
	f := fileChannel{windows: true}
	dir, err := d.listing(f.uiPath(d.Path), true)
	if err != nil || dir.Path != "/C:/Users" || f.wirePath(dir.Path) != d.Path || f.wirePath("/C:") != "C:\\" || f.wirePath("/") != "/" {
		t.Fatalf("Windows directory %+v: %v", dir, err)
	}
	if !dir.Entries[0].IsDir() || dir.Entries[1].Mode() != os.ModeSymlink || dir.Entries[2].Size() != 23 || dir.Entries[3].Mode() != os.ModeSymlink {
		t.Fatal(dir.Entries)
	}
	d.Entries[0].Name = "../outside"
	if _, err := d.listing("/", false); err == nil {
		t.Fatal("accepted unsafe listing")
	}
}

func TestNativeRustDeskFiles(t *testing.T) {
	target := os.Getenv("ONRDP_RUSTDESK_TEST_PEER")
	if target == "" || os.Getenv("ONRDP_RUSTDESK_LIB") == "" || os.Getenv("ONRDP_RUSTDESK_TEST_FILES") == "" {
		t.Skip("requires an isolated writable RustDesk test peer and native core")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	client := New(nil, Network{}, VideoQuality{})
	defer client.Close()
	client.Connect(rdpclient.Config{Host: target, Password: os.Getenv("ONRDP_RUSTDESK_TEST_PASSWORD")})
	for client.Status().State != rdpclient.StateConnected {
		if ctx.Err() != nil || client.Status().State == rdpclient.StateClosed {
			t.Fatal(client.Status())
		}
		time.Sleep(30 * time.Millisecond)
	}
	run := client.Files()
	call := func(req remotefs.FileRequest) *remotefs.Directory {
		t.Helper()
		t.Logf("action %d", req.Action)
		d, err := run(ctx, req)
		if err != nil {
			t.Fatalf("action %d: %v", req.Action, err)
		}
		return d
	}
	home := call(remotefs.FileRequest{Dir: "."}).Path
	name := "onrdp-test-" + rand.Text()
	call(remotefs.FileRequest{Action: remotefs.MakeDirectory, Dir: home, Name: name})
	dir := path.Join(home, name)
	local := t.TempDir()
	src := filepath.Join(local, "file.bin")
	data := bytes.Repeat([]byte("a\x00\r\n\xff"), 200000)
	if err := os.WriteFile(src, data, 0600); err != nil {
		t.Fatal(err)
	}
	up := remotefs.FileRequest{Action: remotefs.UploadFile, Dir: dir, Name: "file.bin", LocalPath: src}
	call(up)
	if _, err := run(ctx, up); err == nil {
		t.Fatal("overwrote existing file")
	}
	call(remotefs.FileRequest{Action: remotefs.RenameFile, Dir: dir, Name: "file.bin", NewName: ".改名"})
	call(remotefs.FileRequest{Action: remotefs.DownloadFile, Dir: dir, Name: ".改名", LocalPath: local})
	if got, err := os.ReadFile(filepath.Join(local, ".改名")); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("download got %d bytes: %v", len(got), err)
	}
	call(remotefs.FileRequest{Action: remotefs.DeleteFile, Dir: home, Name: name})
	for _, entry := range call(remotefs.FileRequest{Dir: home}).Entries {
		if entry.Name() == name {
			t.Fatal("folder not deleted")
		}
	}
	if client.Status().State != rdpclient.StateConnected {
		t.Fatal("desktop session closed")
	}
}
