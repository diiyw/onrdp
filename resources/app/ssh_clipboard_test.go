package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"strings"
	"testing"
	"time"

	"github.com/onix-engine/onix/module"

	"onrdp/internal/rdpclient"
	"onrdp/internal/store"
)

func TestSSHClipboardPasteProtocol(t *testing.T) {
	_, m, _, _ := mountRuntimeWorldSizeWithHost(t, 1024, 700, &module.Host{})
	inputs := make(chan (<-chan []byte), 1)
	m.startSSHTerminal(store.Host{}, func(ctx context.Context, _ *sshTerminal, _ image.Point, input <-chan []byte) error {
		inputs <- input
		<-ctx.Done()
		return ctx.Err()
	})
	s := m.ssh
	input := <-inputs
	read := func() string {
		t.Helper()
		select {
		case data := <-input:
			return string(data)
		case <-time.After(3 * time.Second):
			t.Fatal("no SSH terminal input")
			return ""
		}
	}
	expect := func(want string) {
		t.Helper()
		if got := read(); got != want {
			t.Fatalf("input = %q, want %q", got, want)
		}
	}
	write := func(data string) { s.writeOutput([]byte(data)) }

	write("\x1b[?5522$p")
	expect("\x1b[?5522;2$y")
	write("\x1b[?2004;5522h\x1b[?5522$p")
	expect("\x1b[?5522;1$y")
	request := func(fields, mimes string) {
		message := "\x1b]5522;type=read:id=paste.test" + fields + ";" + base64.StdEncoding.EncodeToString([]byte(mimes))
		// OSC requests can span multiple SSH writes, including the terminator.
		write(message[:len(message)/2])
		write(message[len(message)/2:] + "\x1b")
		write("\\")
	}
	request("", "image/png")
	expect("\x1b]5522;type=read:status=EPERM:id=paste.test\x1b\\")

	// This is larger than the terminal input queue can hold as DATA packets.
	imageData := bytes.Repeat([]byte{0x00, 0x1b, 0x07, 0xff, 0x54}, 70_001)
	snapshot := &sshClipboardSnapshot{text: []byte("第一行\nSecond line"), image: imageData}
	m.connectionTab.status.State = rdpclient.StateConnected
	s.clipboard.pending = snapshot
	s.events <- sshEvent{paste: snapshot}
	m.drainSSH()
	password := s.clipboard.password
	if password == "" {
		t.Fatal("paste notification has no password")
	}
	expect("\x1b]5522;type=read:status=OK:pw=" + password + "\x1b\\")
	expect("\x1b]5522;type=read:status=DATA:pw=" + password + ":mime=Lg==;dGV4dC9wbGFpbiBpbWFnZS9wbmc=\x1b\\")
	expect("\x1b]5522;type=read:status=DONE:pw=" + password + "\x1b\\")

	fields := ":pw=" + password + ":name=UGFzdGUgZXZlbnQ="
	request(fields+":loc=primary", "image/png")
	expect("\x1b]5522;type=read:status=ENOSYS:id=paste.test\x1b\\")
	request(fields, "image/png image/jpeg text/plain image/png")
	expect("\x1b]5522;type=read:status=OK:id=paste.test\x1b\\")
	for offset := 0; offset < len(imageData); offset += 4096 {
		packet := read()
		prefix := "\x1b]5522;type=read:status=DATA:id=paste.test:mime=aW1hZ2UvcG5n;"
		if !strings.HasPrefix(packet, prefix) || !strings.HasSuffix(packet, "\x1b\\") {
			t.Fatalf("image packet at offset %d has invalid framing", offset)
		}
		payload := strings.TrimSuffix(strings.TrimPrefix(packet, prefix), "\x1b\\")
		data, err := base64.StdEncoding.DecodeString(payload)
		if err != nil || !bytes.Equal(data, imageData[offset:min(offset+4096, len(imageData))]) {
			t.Fatalf("image packet at offset %d has an invalid payload", offset)
		}
	}
	expect("\x1b]5522;type=read:status=DATA:id=paste.test:mime=dGV4dC9wbGFpbg==;" +
		base64.StdEncoding.EncodeToString(snapshot.text) + "\x1b\\")
	expect("\x1b]5522;type=read:status=DONE:id=paste.test\x1b\\")
	request(fields, "text/plain")
	expect("\x1b]5522;type=read:status=EPERM:id=paste.test\x1b\\")

	write("\x1b[?5522l\x1b[?5522$p")
	expect("\x1b[?5522;2$y")
	s.Paste("plain paste")
	expect("\x1b[200~")
	expect("plain paste")
	expect("\x1b[201~")
}
