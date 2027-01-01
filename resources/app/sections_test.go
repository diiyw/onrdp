package app

import (
	"testing"

	"github.com/onix-engine/onix/module"
	"github.com/onix-engine/onix/scene"
	htmlui "github.com/onix-engine/onix/ui/html"

	"onrdp/internal/rdpclient"
	"onrdp/internal/store"
)

func TestPreferencePanesKeepDrafts(t *testing.T) {
	c, m, _, world := mountRuntimeWorldSize(t, 1024, 700)
	m.click(c, "nav-settings")
	if visible(m.node("sidebar")) || !visible(m.node("pane-connection")) || visible(m.node("pref:updates")) {
		t.Fatal("settings should open connection preferences and hide unavailable updates")
	}
	m.click(c, "pref:relay")
	m.input("setting-relay-port", "9898")
	for _, key := range []string{"security", "mcp", "appearance", "relay"} {
		m.click(c, "pref:"+key)
		for _, pane := range []string{"connection", "appearance", "security", "relay", "mcp", "updates"} {
			if visible(m.node("pane-"+pane)) != (pane == key) {
				t.Fatalf("unexpected visibility of %s with %s active", pane, key)
			}
		}
	}
	field, ok := c.Content().HTMLControl(c.Content().Root(), "setting-relay-port")
	if !ok || htmlui.ControlValue(world, field) != "9898" || m.vault.Settings().Relay.Port == 9898 {
		t.Fatal("switching preferences should retain the draft without saving it")
	}
	m.click(c, "settings-back")
	if m.page != "hosts" {
		t.Fatal("settings back did not reopen the library")
	}
}

func TestEditorNavigationTracksProtocolAndScroll(t *testing.T) {
	c, m := mountFixtureSize(t, 1024, 700)
	m.click(c, "add-host")
	m.input("field-name", "Office")
	if !visible(m.node("section:display")) || visible(m.node("section:network")) || visible(m.node("section:video")) {
		t.Fatal("wrong sections for RDP")
	}
	m.click(c, "section:display")
	form, _ := c.Content().HTMLNode(c.Content().Root(), "form-content")
	area, ok := form.ScrollContainer()
	if !ok {
		t.Fatal("missing editor scroll container")
	}
	scroll, _ := c.Content().Get[scene.UIScroll](area)
	if scroll.Position[1] >= 0 {
		t.Fatal("display shortcut did not scroll down")
	}
	m.click(c, "section:basic")
	scroll, _ = c.Content().Get[scene.UIScroll](area)
	if scroll.Position[1] != 0 || m.fields["name"] != "Office" {
		t.Fatal("top shortcut should return to the draft")
	}
	m.click(c, "protocol-vnc")
	if err := c.Content().SyncHTML(); err != nil {
		t.Fatal(err)
	}
	if visible(m.node("rdp-credentials")) || !visible(m.node("vnc-credentials")) || !visible(m.node("section:credentials")) {
		t.Fatal("VNC credential section not available")
	}
}

func TestLibrarySessionThumbnailsAndAddress(t *testing.T) {
	var copied string
	host := &module.Host{SetClipboardText: func(s string, done func(bool)) { copied = s; done(true) }}
	c, m, _, _ := mountRuntimeWorldSizeWithHost(t, 1024, 700, host)
	h := store.Host{ID: "office", Name: "Office", Address: "office.test", Port: 5900, Protocol: store.VNC}
	if err := m.vault.SaveHost(h); err != nil {
		t.Fatal(err)
	}
	render := func() {
		t.Helper()
		m.renderLists()
		if err := c.Content().SyncHTML(); err != nil {
			t.Fatal(err)
		}
	}
	render()
	if visible(m.node("sessions")) {
		t.Fatal("empty session list should be hidden")
	}
	m.click(c, "copy-address")
	if copied != h.Endpoint() {
		t.Fatalf("copied %q, want %q", copied, h.Endpoint())
	}
	tab := &connectionTab{selected: h.ID, frame: &frameTexture{tabID: "test"}, status: rdpclient.Snapshot{State: rdpclient.StateConnected}}
	m.tabs = []*connectionTab{tab}
	m.activateTab(tab)
	tab.frame.Apply(nil, 640, 360, 1)
	m.route("hosts")
	render()
	card, ok := m.root.FindByID("session:" + h.ID)
	if !ok || !visible(card) || tab.preview == "" {
		t.Fatal("returning to the library should show a session preview")
	}
	src, _ := attribute(c, "session-preview", "src")
	if tex, ok := m.library.frame.ResolveHTMLImage(src, 0, 0); !ok || tex == tab.frame.texture || src != tab.preview {
		t.Fatal("card does not use an independent thumbnail")
	}
	m.click(c, "session:"+h.ID)
	if m.connectionTab != tab || m.page != "rdp" || len(m.library.frame.previews) != 0 {
		t.Fatal("activating a card should reuse the session and release its thumbnail")
	}
	m.route("hosts")
	render()
	if len(m.library.frame.previews) != 1 {
		t.Fatal("expected a new preview when leaving the session")
	}
	tab.status.State = rdpclient.StateClosed
	if err := m.Update(c, module.Tick{Delta: .1}); err != nil {
		t.Fatal(err)
	}
	if m.libraryStates[h.ID] != rdpclient.StateClosed || len(m.library.frame.previews) != 0 {
		t.Fatal("disconnected tab still advertises a live frame")
	}
	m.closeTab(h.ID)
	render()
	if visible(m.node("sessions")) {
		t.Fatal("session cards still visible after closing the last tab")
	}
}
