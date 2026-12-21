package app

import (
	"context"
	"testing"

	"github.com/onix-engine/onix/input"
	"onrdp/internal/relay"
	"onrdp/internal/rustdesk/winsession"
)

func TestWindowsSessionDialog(t *testing.T) {
	c, m, runtime, world := mountRuntimeWorldSize(t, 440, 340)
	state, frame := launcherFrames(t, runtime, world)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d := &relayDesktop{ctx: ctx, cancel: cancel, input: make(chan relay.Input, 4)}
	m.client = d
	m.route("rdp")
	p := &winsession.Prompt{ID: 7, Sessions: []winsession.Session{{SID: "1", Name: "Console"}, {SID: "42", Name: "RDP (user)"}}}
	if err := d.apply(relay.Update{WindowsSessions: p}); err != nil {
		t.Fatal(err)
	}
	syncDialog := func() {
		t.Helper()
		m.syncWindowsSessions(c)
		if err := c.Content().SyncHTML(); err != nil {
			t.Fatal(err)
		}
		runtime.SyncScopes()
	}
	syncDialog()
	for _, id := range []string{"confirm-windows:7:1", "confirm-windows:7:42", "confirm-cancel"} {
		row, ok := m.root.FindByID(id)
		if !ok || !visible(row) {
			t.Fatalf("session choice is not visible: %s", id)
		}
	}
	if visible(m.node("confirm-ok")) {
		t.Fatal("generic confirmation would select a default session")
	}
	m.click(c, "confirm-ok")
	m.click(c, "confirm-windows:7:999")
	if len(d.input) > 0 || m.confirm != "windows-session" {
		t.Fatal("unexpected automatic choice")
	}
	other := *p
	other.ID = 8
	if err := d.apply(relay.Update{WindowsSessions: &other}); err != nil {
		t.Fatal(err)
	}
	syncDialog()
	m.click(c, "confirm-windows:7:1")
	if len(d.input) > 0 {
		t.Fatal("stale choice was forwarded")
	}
	frame()
	button, _ := m.root.FindByID("confirm-windows:8:42")
	box, _ := button.Bounds()
	x, y := float64(box.X+box.Width/2), float64(box.Y+box.Height/2)
	state.MoveMouse(x, y)
	frame()
	state.PressMouse(input.MouseLeft, x, y)
	frame()
	state.ReleaseMouse(input.MouseLeft, x, y)
	frame()
	frame()
	syncDialog()
	if len(d.input) != 1 || m.confirm != "" || visible(m.node("confirm-modal")) {
		t.Fatal("selection did not dismiss the dialog")
	}
	if got := <-d.input; got.Kind != "windows-session" || got.PromptID != 8 || got.Text != "42" {
		t.Fatalf("selected %+v", got)
	}
	if err := d.apply(relay.Update{WindowsSessions: p}); err != nil {
		t.Fatal(err)
	}
	syncDialog()
	m.click(c, "confirm-cancel")
	if len(d.input) != 1 || (<-d.input).Text != "" || m.confirm != "" {
		t.Fatal("cancel chose a desktop")
	}
	if err := d.apply(relay.Update{WindowsSessions: p}); err != nil {
		t.Fatal(err)
	}
	frame()
	state.PressKey(input.KeyEscape)
	frame()
	state.ReleaseKey(input.KeyEscape)
	frame()
	if len(d.input) != 1 || (<-d.input).Text != "" || m.confirm != "" {
		t.Fatal("Escape did not cancel session selection")
	}
	m.requestConfirm("close:other", "断开连接？", "")
	syncDialog()
	if !visible(m.node("confirm-ok")) || visible(m.node("confirm-windows-list")) {
		t.Fatal("another confirmation inherited session controls")
	}
}

func TestWindowsSessionRelayValidation(t *testing.T) {
	d := &relayDesktop{ctx: t.Context(), input: make(chan relay.Input, 1)}
	if d.apply(relay.Update{WindowsSessions: &winsession.Prompt{ID: 1}}) == nil {
		t.Fatal("accepted empty session list")
	}
	p := &winsession.Prompt{ID: 1, Sessions: []winsession.Session{{SID: "2", Name: "RDP"}}}
	if err := d.apply(relay.Update{WindowsSessions: p}); err != nil {
		t.Fatal(err)
	}
	applyRelayInput(d, relay.Input{Kind: "windows-session", PromptID: 2, Text: "2"}, false)
	applyRelayInput(d, relay.Input{Kind: "windows-session", PromptID: 1, Text: "3"}, false)
	if len(d.input) > 0 || d.WindowsSessions() != p {
		t.Fatal("unoffered session or stale prompt accepted")
	}
	applyRelayInput(d, relay.Input{Kind: "windows-session", PromptID: 1, Text: "2"}, false)
	if len(d.input) != 1 || d.WindowsSessions() != nil {
		t.Fatal("selection not forwarded")
	}
}
