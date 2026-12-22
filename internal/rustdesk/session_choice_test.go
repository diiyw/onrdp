//go:build (linux && !android && (amd64 || arm64)) || (darwin && !ios)

package rustdesk

import (
	"net"
	"os"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
	"onrdp/internal/rdpclient"
	"onrdp/internal/rustdesk/winsession"
)

const testSessions = `[{"sid":"1","name":"Console"},{"sid":"42","name":"RDP"}]`

func TestWindowsSessionAnswers(t *testing.T) {
	c := New(nil, Network{}, VideoQuality{})
	s := newSession(t.Context())
	c.active = s
	defer c.Close()
	p1, err := winsession.Parse(testSessions)
	if err != nil {
		t.Fatal(err)
	}
	first := c.askWindowsSession(s, p1)
	p2, _ := winsession.Parse(testSessions)
	next := c.askWindowsSession(s, p2)
	c.SelectWindowsSession(p1.ID, "1")
	c.SelectWindowsSession(p2.ID, "2")
	if len(first) != 0 || len(next) != 0 || c.WindowsSessions() != p2 {
		t.Fatal("stale request or unlisted session was accepted")
	}
	c.SelectWindowsSession(p2.ID, "42")
	c.SelectWindowsSession(p2.ID, "1")
	if c.WindowsSessions() != nil || len(next) != 1 || (<-next).Name != "RDP" {
		t.Fatal("did not select exactly the requested session")
	}
	cancel := c.askWindowsSession(s, p1)
	c.SelectWindowsSession(p1.ID, "")
	if len(cancel) != 1 || (<-cancel).SID != "" || c.WindowsSessions() != nil {
		t.Fatal("cancel chose a desktop")
	}
}

func TestWindowsSessionFiles(t *testing.T) {
	f := new(fileChannel)
	if _, err := f.fileSessionID(testSessions); err == nil {
		t.Fatal("files picked a default desktop")
	}
	f.selected.Store(&winsession.Session{SID: "42", Name: "RDP"})
	if sid, err := f.fileSessionID(testSessions); sid != "42" || err != nil {
		t.Fatalf("%q %v", sid, err)
	}
	for _, bad := range []string{`[{"sid":"42","name":"other"}]`, `[{"sid":"1","name":"Console"}]`, `[]`, `[{"sid":"42","name":"RDP"},{"sid":"42"}]`, `[{"sid":"4294967296"}]`, `[{"sid":"-1"}]`, `[{}]`, `bad`} {
		if _, err := f.fileSessionID(bad); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestWindowsReconnectDiscardsInput(t *testing.T) {
	c := New(nil, Network{}, VideoQuality{})
	s := newSession(t.Context())
	c.active = s
	defer c.Close()
	c.status = rdpclient.Snapshot{State: rdpclient.StateConnected, Generation: 2}
	s.heldModifiers = shiftKeys
	s.fresh = true
	s.video = &sessionVideo{streaming: true}
	c.SendText("before")
	if len(s.inputs) != 1 {
		t.Fatal("expected queued input")
	}
	c.beginDesktopReconnect(s)
	c.SendText("during")
	if len(s.inputs) != 0 || s.heldModifiers != 0 || s.fresh || s.video.streaming {
		t.Fatal("carried previous input or frame into new connection")
	}
	if status := c.Status(); status.State != rdpclient.StateConnecting || status.Generation != 2 {
		t.Fatalf("unexpected reconnect state %+v", status)
	}
}

// Exercise the RustDesk core against a loopback Windows peer. The first
// desktop is a console. Choosing the second must send Misc.selected_sid=42.
// When the Windows worker moves to that desktop, its first connection closes.
func TestNativeRustDeskWindowsSession(t *testing.T) {
	if os.Getenv("ONRDP_RUSTDESK_LIB") == "" {
		t.Skip("requires the native RustDesk core")
	}
	t.Run("single", func(t *testing.T) { testWindowsUnlock(t, false) })
	t.Run("multiple", func(t *testing.T) { testWindowsUnlock(t, true) })
}

// Unlocking Windows can reset the socket after the login screen was displayed,
// including on machines that never offered a session picker.
func testWindowsUnlock(t *testing.T, multiple bool) {
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	deadline := time.Now().Add(15 * time.Second)
	l.SetDeadline(deadline)
	wake := make(chan struct{}, 1)
	c := New(func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}, Network{}, VideoQuality{})
	defer c.Close()
	c.Connect(rdpclient.Config{Host: l.Addr().String(), Password: "test"})
	wait := func(allowClose bool) {
		t.Helper()
		select {
		case <-wake:
		case <-time.After(time.Until(deadline)):
			t.Fatalf("timeout: %+v", c.Status())
		}
		if !allowClose && c.Status().State == rdpclient.StateClosed {
			t.Fatalf("closed: %v", c.Status().Error)
		}
	}
	rounds := []byte{42, 42}
	if multiple {
		rounds = []byte{1, 42, 42}
	}
	for round, current := range rounds {
		conn, err := l.AcceptTCP()
		if err != nil {
			t.Fatalf("accept: %v, status %+v", err, c.Status())
		}
		defer conn.Close()
		conn.SetDeadline(deadline)
		rdWrite(t, conn, rdField(9, append(rdField(1, []byte("local")), rdField(2, []byte("fixture"))...)))
		for len(rdChild(rdRead(t, conn), 7)) == 0 {
		}
		pi := append(rdField(3, []byte("Windows")), rdField(4, []byte{24, 64, 32, 64, 48, 1})...)
		pi = append(pi, rdField(7, []byte("1.4.9"))...)
		if multiple {
			windows := rdField(1, append([]byte{8, 1}, rdField(2, []byte("Console"))...))
			windows = append(windows, rdField(1, append([]byte{8, 42}, rdField(2, []byte("RDP"))...))...)
			pi = append(pi, rdField(13, append(windows, 16, current))...)
		}
		rdWrite(t, conn, rdField(8, rdField(2, pi)))
		if current == 1 {
			for c.WindowsSessions() == nil {
				wait(false)
			}
			p := c.WindowsSessions()
			if len(p.Sessions) != 2 || p.Sessions[1].Name != "RDP" {
				t.Fatalf("sessions %+v", p)
			}
			c.SelectWindowsSession(p.ID, "42")
		}
		for multiple {
			sid := rdChild(rdChild(rdRead(t, conn), 19), 35)
			if len(sid) == 0 {
				continue
			}
			if got, n := protowire.ConsumeVarint(sid); n < 0 || got != 42 {
				t.Fatalf("sent SID %x", sid)
			}
			break
		}
		if current == 1 {
			conn.Close()
			continue
		}
		rdVideo(t, conn, 12, keyVP8)
		for c.Status().State != rdpclient.StateConnected {
			wait(false)
		}
		if c.WindowsSessions() != nil || c.Status().Width != 64 {
			t.Fatalf("unexpected status %+v", c.Status())
		}
		if regions, _, _, _ := c.Flush(); len(regions) != 1 {
			t.Fatal("missing fresh desktop")
		}
		if err := conn.SetLinger(0); err != nil {
			t.Fatal(err)
		}
		conn.Close()
		last := round == len(rounds)-1
		for c.Status().State == rdpclient.StateConnected {
			wait(last)
		}
		if !last {
			continue
		}
		// A second reset must surface the error, not loop indefinitely.
		if status := c.Status(); status.State != rdpclient.StateClosed || status.Error == nil {
			t.Fatalf("unexpected second retry %+v", status)
		}
	}
}
