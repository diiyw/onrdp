package app

import (
	"image"
	"testing"

	"github.com/onix-engine/onix/ecs"
	"github.com/onix-engine/onix/input"
	"github.com/onix-engine/onix/module"
	"github.com/onix-engine/onix/scene"
	"github.com/onix-engine/onix/ui"

	"onrdp/internal/platform"
	"onrdp/internal/rdpclient"
	"onrdp/internal/relay"
	"onrdp/internal/store"
)

func TestAndroidInputCaret(t *testing.T) {
	host := &module.Host{}
	window := &platform.DesktopWindow{}
	defer window.Bind(host)()
	c, m, _, world := mountRuntimeWorldSizeWithHost(t, 1024, 700, host)
	status := rdpclient.Snapshot{State: rdpclient.StateConnected, Width: 800, Height: 1320, Generation: 1}
	d := &relayDesktop{ctx: t.Context(), status: status, input: make(chan relay.Input, 16), frame: image.NewRGBA(image.Rect(0, 0, 800, 1320))}
	tab := &connectionTab{
		client: d, relayHost: &relayHost{conn: &relayConnection{}, host: store.Host{Protocol: store.Android}},
		frame: &frameTexture{}, status: status,
	}
	defer tab.frame.Dispose()
	m.activateTab(tab)
	m.applySessionFrame(nil, status.Width, status.Height, status.Generation)
	if err := c.Content().SyncHTML(); err != nil {
		t.Fatal(err)
	}
	if err := m.focusSessionInput(c); err != nil {
		t.Fatal(err)
	}
	if window.Keyboard.Ready() {
		t.Fatal("native scancode capture would bypass the local IME")
	}
	state, _ := world.GetResource[*input.State]()
	schedule := ecs.NewSchedule("android-text-input")
	for _, system := range []ecs.SystemConfig{ui.SyncTextInputSystem(""), platform.SyncTextInputCaretSystem()} {
		if err := schedule.Add(system); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want input.TextInputRect) {
		t.Helper()
		if err := c.Content().SyncHTML(); err != nil {
			t.Fatal(err)
		}
		if err := schedule.Run(world); err != nil {
			t.Fatal(err)
		}
		if cfg := state.TextInputConfig(); !cfg.Active || cfg.Caret != want {
			t.Fatalf("text config = %+v, want active with caret %+v", cfg, want)
		}
	}
	pointer := func(kind scene.InputEventKind, x, y float32) {
		m.pointer(module.Input{Event: scene.InputEvent{Kind: kind, Button: input.MouseLeft, X: x, Y: y}})
	}
	// Portrait video occupies x=312..712 below the 40px title bar.
	pointer(scene.InputEventPress, 370, 612)
	pointer(scene.InputEventRelease, 370, 612)
	pointer(scene.InputEventMove, 610, 120)
	pointer(scene.InputEventPress, 125, 100) // black bar
	tap := input.TextInputRect{X: 370, Y: 603, Width: 1, Height: 18}
	check(tap)
	revision := state.TextInputConfig().Revision
	state.ApplyTextComposition(input.TextComposition{Active: true, Text: "ni"})
	m.remoteKeys(state)
	report := func(generation uint64, rect image.Rectangle) {
		t.Helper()
		if err := d.apply(relay.Update{AndroidFocus: &rect, Width: 800, Height: 1320, Generation: generation}); err != nil {
			t.Fatal(err)
		}
	}
	report(1, image.Rect(20, 1100, 780, 1280))
	check(tap)
	report(1, image.Rect(50, 100, 700, 190))
	check(input.TextInputRect{X: 343, Y: 90, Width: 1, Height: 24})
	report(1, image.Rect(150, 1120, 151, 1160))
	report(0, image.Rect(400, 120, 401, 160)) // previous display
	report(1, image.Rect(-2, 120, 701, 160))
	check(input.TextInputRect{X: 387, Y: 600, Width: 1, Height: 20})

	world.InsertResource(scene.ViewportSize{Width: 800, Height: 370})
	for camera := range world.Query[scene.Camera]().All {
		world.GetMut[scene.Camera](camera).UpdateViewport(800, 370)
	}
	check(input.TextInputRect{X: 337.5, Y: 320, Width: 1, Height: 10})
	if state.TextInputConfig().Revision != revision || state.CompositionText() != "ni" {
		t.Fatal("updating Android focus interrupted composition")
	}
	state.PressKey(input.KeyEnter)
	state.CommitText("你")
	m.remoteKeys(state)
	state.EndFrame()
	state.ReleaseKey(input.KeyEnter)
	m.remoteKeys(state)
	var text, requests int
	for len(d.input) > 0 {
		event := <-d.input
		switch event.Kind {
		case "android-focus":
			requests++
		case "key":
			t.Fatal("IME selection leaked a physical key to Android")
		case "text":
			text++
			if event.Text != "你" {
				t.Fatalf("unexpected commit %q", event.Text)
			}
		}
	}
	if requests != 1 || text != 1 {
		t.Fatalf("got %d requests and %d commits", requests, text)
	}
	report(1, image.Rectangle{})
	m.applySessionFrame(nil, 1320, 800, 1)
	if _, ok := m.sessionCaretRect(); ok {
		t.Fatal("rotation retained the tap from the portrait display")
	}
}
