package app

import (
	"image"
	"strings"
	"testing"

	"github.com/onix-engine/onix/ecs"
	"github.com/onix-engine/onix/input"
	"github.com/onix-engine/onix/module"
	"github.com/onix-engine/onix/scene"
	"github.com/onix-engine/onix/ui"
	"onrdp/internal/audio"
	"onrdp/internal/rdpclient"
	"onrdp/internal/scrcpy"
)

func TestToolbarHoverFollowsPointerBetweenButtons(t *testing.T) {
	context, mod, runtime, world := mountRuntimeWorldSize(t, 1024, 700)
	mod.mirror = &androidMirror{}
	mod.route("rdp")
	mod.applyTheme(true)
	if err := context.Content().SyncHTML(); err != nil {
		t.Fatal(err)
	}
	root, err := context.Content().HTMLRoot(context.Content().Root())
	if err != nil {
		t.Fatal(err)
	}
	tip, ok := root.FindByID("rdp-tooltip")
	if !ok {
		t.Fatal("toolbar tooltip missing")
	}

	state, _ := world.GetResource[*input.State]()
	var events ecs.MessageReader[scene.InputEvent]
	frame := func(x, y float32) {
		t.Helper()
		state.MoveMouse(float64(x), float64(y))
		runtime.SyncScopes()
		for _, system := range []ecs.SystemConfig{scene.SyncGlobalTransformSystem(""), scene.SyncUIGlobalTransformSystem(""), scene.DispatchInputEvents2DSystem("")} {
			if err := system.Run(world); err != nil {
				t.Fatal(err)
			}
		}
		for event := range events.All(world) {
			if err := runtime.HandleInput(*event); err != nil {
				t.Fatal(err)
			}
		}
		if err := runtime.Update(1.0 / 60); err != nil {
			t.Fatal(err)
		}
		for _, system := range []ecs.SystemConfig{ui.UpdateSystem(""), ui.SyncSystem(""), scene.SyncUIGlobalTransformSystem(""), ui.SyncAfterLayoutSystem("")} {
			if err := system.Run(world); err != nil {
				t.Fatal(err)
			}
		}
		state.EndFrame()
		world.AdvanceMessages()
	}
	frame(500, 100)
	buttons := []string{"rdp-toolbar-toggle", "rdp-reconnect", "rdp-info-toggle"}
	for _, step := range []struct{ button, hint string }{
		{"rdp-reconnect", "重连"},
		{"rdp-toolbar-toggle", "收起工具条"},
		{"rdp-info-toggle", "连接信息"},
		{},
	} {
		x, y := float32(500), float32(100)
		if step.button != "" {
			bounds, ok := mod.node(step.button).Bounds()
			if !ok {
				t.Fatalf("button %s has no bounds", step.button)
			}
			x, y = bounds.X+bounds.Width/2, bounds.Y+bounds.Height/2
		}
		frame(x, y)
		for _, id := range buttons {
			entity, ok := context.Content().HTMLControl(context.Content().Root(), id)
			if !ok {
				t.Fatalf("button %s has no control", id)
			}
			sprite := world.GetRef[scene.Sprite2D](entity)
			if sprite == nil || (sprite.Shape.Fill.A > 0) != (id == step.button) {
				t.Errorf("pointer over %q: button %s has background sprite %+v", step.button, id, sprite)
			}
		}
		if visible(mod.node("rdp-tooltip")) != (step.hint != "") {
			t.Errorf("pointer over %q: unexpected tooltip visibility", step.button)
		}
		if step.hint != "" {
			markup, _ := tip.Serialize()
			if !strings.Contains(markup, mod.tr(step.hint)) {
				t.Errorf("pointer over %q: incorrect tooltip %s", step.button, markup)
			}
		}
	}
}

func TestToolbarSharesTitlebarAndLeavesFrameClear(t *testing.T) {
	for _, width := range []int{420, 1024} {
		c, m := mountFixtureSize(t, width, 700)
		m.route("rdp")
		m.toolbar.info = true
		m.renderToolbar()
		if err := c.Content().SyncHTML(); err != nil {
			t.Fatal(err)
		}
		bar, _ := m.node("rdp-toolbar").Bounds()
		stage, _ := m.node("rdp-stage").Bounds()
		keys, _ := m.node("rdp-keys-toggle").Bounds()
		if bar.Width <= 0 || bar.X+bar.Width > float32(width) || keys.Width <= 0 || keys.X+keys.Width != bar.X+bar.Width || bar.Y+bar.Height > stage.Y {
			t.Fatalf("width %d bar=%+v stage=%+v keys=%+v", width, bar, stage, keys)
		}
		if !visible(m.node("rdp-info")) {
			t.Fatal("connection info should open below the titlebar")
		}
	}
}

func TestToolbarBlocksRemoteButtonsAndReleasesExistingDrags(t *testing.T) {
	context, mod := mountFixtureSize(t, 1024, 700)
	mod.route("rdp")
	mod.hide("rdp-overlay", true)
	if err := context.Content().SyncHTML(); err != nil {
		t.Fatal(err)
	}
	mod.status = rdpclient.Snapshot{State: rdpclient.StateConnected, Width: 1024, Height: 700}
	bar, _ := mod.node("rdp-toolbar").Bounds()
	x, y := bar.X+bar.Width-20, bar.Y+20
	for _, button := range []input.MouseButton{input.MouseLeft, input.MouseRight, input.MouseMiddle} {
		mod.pointer(module.Input{Event: scene.InputEvent{Kind: scene.InputEventPress, Button: button, X: x, Y: y}})
		if mod.pressed != [3]bool{} {
			t.Fatalf("toolbar sent button %d to remote desktop", button)
		}
		mod.pointer(module.Input{Event: scene.InputEvent{Kind: scene.InputEventPress, Button: button, X: 700, Y: 500}})
		if !mod.pressed[int(button)] {
			t.Fatal("desktop press stopped working")
		}
		mod.pointer(module.Input{Event: scene.InputEvent{Kind: scene.InputEventRelease, Button: button, X: x, Y: y}})
		if mod.pressed != [3]bool{} {
			t.Fatal("release over toolbar left remote mouse button held")
		}
	}
}

func TestAndroidToolbarFitsTwoAppScreens(t *testing.T) {
	for _, width := range []int{420, 640, 1024} {
		c, m := mountFixtureSize(t, width, 700)
		m.sound = audio.NewControl(false)
		m.status.AudioAvailable = true
		m.mirror = &androidMirror{androidTabList: androidTabList{display: 15,
			displays: []scrcpy.Display{{ID: 0}, {ID: 7, App: "first.app", TaskID: 11}, {ID: 15, App: "second.app", TaskID: 13}},
		}}
		m.route("rdp")
		m.renderDisplays()
		if err := c.Content().SyncHTML(); err != nil {
			t.Fatal(err)
		}
		strip, _ := m.node("android-tabs").Bounds()
		left := strip.X
		for _, id := range []string{"display-item:7", "display-item:15"} {
			tab, ok := m.root.FindByID(id)
			bounds, laidOut := tab.Bounds()
			if !ok || !laidOut || bounds.Width < 56 || bounds.X < left || bounds.X+bounds.Width > strip.X+strip.Width {
				t.Errorf("width %d: %s clipped or overlapping: tab=%+v strip=%+v", width, id, bounds, strip)
			}
			left = bounds.X + bounds.Width
		}
	}
}

func TestAndroidToolbarAppScreenControls(t *testing.T) {
	c, m, runtime, world := mountRuntimeWorldSize(t, 1024, 700)
	icon := image.NewRGBA(image.Rect(0, 0, 48, 48))
	m.mirror = &androidMirror{androidTabList: androidTabList{display: 47,
		displays: []scrcpy.Display{{ID: 0}, {ID: 22}, {ID: 47, App: "example.chat", TaskID: 72}},
		apps:     map[string]scrcpy.AppInfo{"example.chat": {Label: "Chat", Icon: icon}},
	}}
	m.status.State = rdpclient.StateConnected
	m.route("rdp")
	m.renderDisplays()
	if err := c.Content().SyncHTML(); err != nil {
		t.Fatal(err)
	}
	root, _ := c.Content().HTMLRoot(c.Content().Root())
	list, _ := root.FindByID("android-tabs")
	markup, _ := list.Serialize()
	if strings.Contains(markup, "display:22") || strings.Contains(markup, "display:0") ||
		!strings.Contains(markup, "Chat") || !strings.Contains(markup, "android-app-icon?") {
		t.Fatalf("unexpected toolbar tabs %s", markup)
	}
	if texture, ok := m.frame.ResolveHTMLImage(m.frame.appIconSource("example.chat", icon), 16, 16); !ok || texture == nil {
		t.Fatal("app icon did not resolve")
	}
	button, _ := m.root.FindByID("display:47")
	app, _ := button.Bounds()
	toolbar, _ := m.node("rdp-toolbar").Bounds()
	if app.Width <= 20 || !containsPoint(toolbar, app.X+app.Width/2, app.Y+app.Height/2) {
		t.Fatalf("app tab outside toolbar: tab=%+v, toolbar=%+v", app, toolbar)
	}

	state, frame := launcherFrames(t, runtime, world)
	for _, dark := range []bool{false, true} {
		m.applyTheme(dark)
		frame()
		for _, id := range []string{"display:47", "close-app:47:72:example.chat"} {
			node, _ := m.root.FindByID(id)
			bounds, _ := node.Bounds()
			x, y := float64(bounds.X+bounds.Width/2), float64(bounds.Y+bounds.Height/2)
			state.MoveMouse(x, y)
			for _, pressed := range []bool{false, true} {
				if pressed {
					state.PressMouse(input.MouseLeft, x, y)
				}
				frame()
				frame()
				entity, _ := c.Content().HTMLControl(c.Content().Root(), id)
				sprite := world.GetRef[scene.Sprite2D](entity)
				if sprite == nil || sprite.Shape.Fill.A != 0 {
					t.Fatalf("%s painted over the tab background (dark=%t, pressed=%t)", id, dark, pressed)
				}
			}
			state.MoveMouse(500, 100)
			state.ReleaseMouse(input.MouseLeft, 500, 100)
			frame()
		}
	}
}

func TestToolbarIconsSurviveLocalizationAndFullscreen(t *testing.T) {
	context, mod := mountFixture(t)
	mod.host = &module.Host{ToggleFullscreen: func() {}}
	mod.route("rdp")
	for _, language := range []string{"en", "ja", "zh-TW", "zh-CN"} {
		mod.setLanguage(language)
		mod.toggleFullscreen()
		label, icon := "全屏", "fullscreen"
		if mod.fullscreen {
			label, icon = "窗口模式", "window"
		}
		if got, _ := attribute(context, "rdp-fullscreen", "aria-label"); got != mod.tr(label) {
			t.Fatalf("fullscreen label = %q, want %q", got, mod.tr(label))
		}
		for _, dark := range []bool{false, true} {
			mod.applyTheme(dark)
			if err := context.Content().SyncHTML(); err != nil {
				t.Fatal(err)
			}
			for _, suffix := range []string{"", "-dark"} {
				id := "rdp-fullscreen-icon" + suffix
				if visible(mod.node(id)) != (dark == (suffix == "-dark")) {
					t.Fatalf("wrong icon visibility for %s in dark=%t", id, dark)
				}
				if got, _ := attribute(context, id, "src"); got != "icons/toolbar-"+icon+suffix+".svg" {
					t.Fatalf("fullscreen icon = %q", got)
				}
			}
		}
		root, err := context.Content().HTMLRoot(context.Content().Root())
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range toolbarLabels {
			node, _ := root.FindByID(item.id)
			markup, _ := node.Serialize()
			if item.id == "rdp-drag" {
				if strings.Count(markup, "<span>") != 3 {
					t.Fatalf("%s: toolbar drag handle erased by text binding", language)
				}
			} else if !strings.Contains(markup, "<img") {
				t.Fatalf("%s: %s icon erased by text binding", language, item.id)
			}
		}
	}
}

func TestRemoteSoundToolbar(t *testing.T) {
	c, m := mountFixtureSize(t, 640, 700)
	m.click(c, "setting-audio")
	if !m.vault.Settings().MuteAudio {
		t.Fatal("default mute not saved")
	}
	m.sound = audio.NewControl(m.vault.Settings().MuteAudio)
	m.mirror = &androidMirror{}
	m.route("rdp")
	if _, hidden := attribute(c, "rdp-audio-toggle", "hidden"); !hidden {
		t.Fatal("sound shown before negotiation")
	}
	m.status = rdpclient.Snapshot{State: rdpclient.StateConnected, AudioAvailable: true}
	m.renderToolbar()
	for i := range 3 {
		muted := i%2 == 0
		if m.sound.Muted() != muted || !m.vault.Settings().MuteAudio {
			t.Fatal("session mute changed the default")
		}
		if err := c.Content().SyncHTML(); err != nil {
			t.Fatal(err)
		}
		if !visible(m.node("rdp-audio-toggle")) {
			t.Fatal("no audio control")
		}
		action, icon := "关闭声音", "sound"
		if muted {
			action, icon = "开启声音", "muted"
		}
		if got, _ := attribute(c, "rdp-audio-toggle", "title"); got != m.tr(action) {
			t.Fatalf("tooltip %q", got)
		}
		for _, suffix := range []string{"", "-dark"} {
			if got, _ := attribute(c, "rdp-audio-icon"+suffix, "src"); got != "icons/toolbar-"+icon+suffix+".svg" {
				t.Fatal(got)
			}
		}
		m.click(c, "rdp-audio-toggle")
	}
	m.mirror = nil
	m.ssh = &sshTerminal{}
	m.renderToolbar()
	m.ssh = nil
	if err := c.Content().SyncHTML(); err != nil {
		t.Fatal(err)
	}
	if visible(m.node("rdp-audio-toggle")) {
		t.Fatal("audio control visible on SSH")
	}
}
