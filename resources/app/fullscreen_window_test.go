package app

import (
	"bytes"
	"errors"
	"testing"

	"github.com/onix-engine/onix/ecs"
	"github.com/onix-engine/onix/input"
	"github.com/onix-engine/onix/module"
	"github.com/onix-engine/onix/scene"
	"onrdp/internal/platform"
	"onrdp/internal/rdpclient"
)

func TestFullscreenMovesLiveTabBetweenWindows(t *testing.T) {
	checkToggleIcon := func(c *module.Context, icon string) {
		t.Helper()
		for _, suffix := range []string{"", "-dark"} {
			id := "rdp-toolbar-toggle-icon" + suffix
			if got, _ := attribute(c, id, "src"); got != "icons/"+icon+suffix+".svg" {
				t.Fatalf("toolbar toggle icon %s = %q, want %s%s.svg", id, got, icon, suffix)
			}
		}
	}
	var child *platform.DesktopWindow
	launcher := &platform.DesktopWindow{OpenFullscreen: func(w *platform.DesktopWindow) { child = w }}
	captured := true
	host := &module.Host{
		RequestRender:    func() {},
		ToggleFullscreen: func() { t.Fatal("launcher entered fullscreen") },
		SetMouseCaptured: func(value bool) bool { captured = value; return true },
	}
	unbind := launcher.Bind(host)
	defer unbind()
	c, owner, _, _ := mountRuntimeWorldSizeWithHost(t, 1024, 700, host)
	other := &connectionTab{selected: "other", frame: &frameTexture{}}
	client := rdpclient.New(nil)
	tab := &connectionTab{selected: "active", client: client, frame: &frameTexture{tabID: "active"}}
	owner.tabs = []*connectionTab{other, tab}
	owner.activateTab(tab)
	checkToggleIcon(c, "chevron")
	pixels := []byte{200, 40, 10, 255}
	tab.frame.Apply([]rdpclient.Region{{Width: 1, Height: 1, Pixels: pixels}}, 1, 1, 1)
	windowed := tab.frame.texture
	owner.click(c, "rdp-fullscreen")
	if child == nil || !child.IsSession() || tab.detached == nil || tab.detached.DesktopWindow != child || owner.connectionTab != other || owner.fullscreen || tab.frame.texture != nil || captured {
		t.Fatal("one tab should move out while the other stays active in the windowed launcher")
	}

	childHost := &module.Host{RequestRender: func() {}, ToggleFullscreen: func() {}}
	unbindChild := child.Bind(childHost)
	defer unbindChild()
	cc, fullscreen, rt, world := mountRuntimeWorldSizeWithHost(t, 1280, 900, childHost)
	if fullscreen.connectionTab != tab || fullscreen.client != client || fullscreen.vault != owner.vault {
		t.Fatal("the fullscreen window must adopt the live session and shared settings")
	}
	texture := tab.frame.texture
	if texture == nil || texture == windowed || !bytes.Equal(tab.frame.buffer, pixels) {
		t.Fatal("fullscreen must rebuild its own GPU texture from the existing framebuffer")
	}
	stage, _ := fullscreen.node("rdp-stage").Bounds()
	bar, _ := fullscreen.node("rdp-toolbar").Bounds()
	if stage.X != 0 || stage.Y != 0 || stage.Width != 1280 || stage.Height != 900 ||
		visible(fullscreen.node("titlebar")) || visible(fullscreen.node("sidebar")) ||
		bar.Width <= 0 || bar.Y <= 0 || bar.X+bar.Width >= stage.Width ||
		!fullscreen.overLocalUI(bar.X+1, bar.Y+1) || fullscreen.overLocalUI(200, 20) {
		t.Fatalf("fullscreen stage=%+v toolbar=%+v", stage, bar)
	}
	checkToggleIcon(cc, "back")
	fullscreen.click(cc, "rdp-toolbar-toggle")
	checkToggleIcon(cc, "chevron")
	fullscreen.click(cc, "rdp-toolbar-toggle")
	checkToggleIcon(cc, "back")
	exerciseFullscreenToolbarDrag(t, cc, fullscreen, rt, world)
	owner.click(c, "nav-home")
	raised := false
	child.Activate = func() { raised = true }
	owner.openHost(tab.selected)
	if !raised || owner.page != "hosts" || len(owner.tabs) != 2 {
		t.Fatal("choosing the detached host should raise its window")
	}

	closed := false
	child.RequestClose = func() { closed = true }
	fullscreen.click(cc, "rdp-fullscreen")
	if !closed {
		t.Fatal("window-mode button did not request close")
	}
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	child.DidClose(nil)
	if err := owner.Update(c, module.Tick{}); err != nil {
		t.Fatal(err)
	}
	if owner.connectionTab != tab || owner.client != client || tab.detached != nil ||
		owner.tabs[1] != tab || tab.frame.texture == nil || tab.frame.texture == texture || !bytes.Equal(tab.frame.buffer, pixels) {
		t.Fatal("returning should restore the same connection, tab position and framebuffer")
	}
	checkToggleIcon(c, "chevron")
	owner.click(c, "rdp-toolbar-toggle")
	checkToggleIcon(c, "back")
	owner.click(c, "rdp-toolbar-toggle")
	checkToggleIcon(c, "chevron")

	owner.click(c, "rdp-fullscreen")
	child.DidClose(errors.New("test window creation failure"))
	if err := owner.Update(c, module.Tick{}); err != nil {
		t.Fatal(err)
	}
	if owner.connectionTab != tab || tab.detached != nil || owner.client != client {
		t.Fatal("failed window creation must return the live tab to its launcher")
	}
}

func exerciseFullscreenToolbarDrag(t *testing.T, c *module.Context, m *Mod, runtime *module.Runtime, world *ecs.World) {
	t.Helper()
	client, status := m.client, m.status
	remote := &recordingSessionInput{recordingKeyboard: recordingKeyboard{remoteClient: client}}
	m.client, m.status = remote, remote.Status()
	defer func() { m.client, m.status = client, status }()
	state, _ := world.GetResource[*input.State]()
	var events ecs.MessageReader[scene.InputEvent]
	frame := func() {
		t.Helper()
		if err := c.Content().SyncHTML(); err != nil {
			t.Fatal(err)
		}
		for _, system := range []ecs.SystemConfig{
			scene.SyncGlobalTransformSystem(""), scene.SyncUIGlobalTransformSystem(""), scene.DispatchInputEvents2DSystem(""),
		} {
			if err := system.Run(world); err != nil {
				t.Fatal(err)
			}
		}
		for event := range events.All(world) {
			if err := runtime.HandleInput(*event); err != nil {
				t.Fatal(err)
			}
		}
		state.EndFrame()
		world.AdvanceMessages()
	}
	m.toolbar.info = true
	m.renderToolbar()
	frame()
	handle, _ := m.node("rdp-drag").Bounds()
	state.PressMouse(input.MouseLeft, float64(handle.X+14), float64(handle.Y+14))
	frame()
	if !m.floatingToolbar.dragging {
		t.Fatal("press on drag handle did not start dragging")
	}
	state.MoveMouse(100, 800)
	frame()
	state.MoveMouse(100, 898)
	frame()
	state.ReleaseMouse(input.MouseLeft, 100, 898)
	frame()
	frame()
	bar, _ := m.node("rdp-toolbar").Bounds()
	panel, _ := m.node("tool-panels").Bounds()
	if m.floatingToolbar.dragging || bar.X >= 100 || bar.Y+bar.Height != 900 ||
		panel.Width == 0 || panel.Y+panel.Height >= bar.Y {
		t.Fatalf("dragging=%t, toolbar=%+v, panel=%+v", m.floatingToolbar.dragging, bar, panel)
	}
	if len(remote.buttons) != 0 || remote.moves != 0 {
		t.Fatalf("toolbar drag forwarded %v buttons and %d moves", remote.buttons, remote.moves)
	}
	state.MoveMouse(640, 450)
	frame()
	if remote.moves != 1 {
		t.Fatalf("remote mouse should resume after dragging, got %d moves", remote.moves)
	}
}
