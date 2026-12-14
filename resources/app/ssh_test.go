package app

import (
	"context"
	"image"
	"image/color"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/vt"
	"github.com/onix-engine/onix/ecs"
	"github.com/onix-engine/onix/input"
	"github.com/onix-engine/onix/module"
	"github.com/onix-engine/onix/scene"
	"github.com/onix-engine/onix/ui"
	htmlui "github.com/onix-engine/onix/ui/html"

	"onrdp/internal/platform"
	"onrdp/internal/rdpclient"
	"onrdp/internal/store"
)

func TestSSHTitlebarClose(t *testing.T) {
	for _, tc := range []struct {
		name   string
		state  rdpclient.State
		queued bool
	}{
		{name: "closed", state: rdpclient.StateClosed},
		{name: "just closed", state: rdpclient.StateConnected, queued: true},
		{name: "connected", state: rdpclient.StateConnected},
		{name: "connecting", state: rdpclient.StateConnecting},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, m, runtime, _ := mountRuntimeWorldSizeWithHost(t, 1024, 700, &module.Host{})
			h := store.Host{ID: store.NewID(), Name: "build", Protocol: store.SSH, Address: "localhost", Port: 22, User: "tester", Password: "login"}
			if err := m.vault.SaveHost(h); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			ssh := &sshTerminal{Emulator: vt.NewEmulator(80, 24), ctx: ctx, cancel: cancel, events: make(chan sshEvent, 1)}
			tab := &connectionTab{selected: h.ID, frame: &frameTexture{tabID: h.ID}, ssh: ssh, status: rdpclient.Snapshot{State: tc.state}}
			m.tabs = append(m.tabs, tab)
			m.activateTab(tab)
			m.renderTabs([]store.Host{h})
			if tc.queued {
				ssh.events <- sshEvent{state: rdpclient.StateClosed}
			}
			id := "close:" + h.ID
			if err := runtime.HandleHTMLEvent(htmlui.Event{Entity: c.Content().Root(), ID: id, Kind: htmlui.EventClick}); err != nil {
				t.Fatal(err)
			}
			if tc.state == rdpclient.StateClosed || tc.queued {
				if m.confirm != "" || len(m.tabs) != 0 || m.page != "hosts" || ctx.Err() == nil {
					t.Fatal("closing a disconnected SSH tab should immediately remove it and return to the hosts page")
				}
			} else if m.confirm != id || m.tabFor(h.ID) != tab || ctx.Err() != nil {
				t.Fatal("closing an active SSH tab should ask for confirmation")
			}
		})
	}
}

func TestSSHInputCaretFollowsTerminalCursor(t *testing.T) {
	host := &module.Host{}
	window := &platform.DesktopWindow{}
	defer window.Bind(host)()
	c, m, _, world := mountRuntimeWorldSizeWithHost(t, 1030, 710, host)
	terminal := vt.NewEmulator(80, 24)
	defer terminal.Close()
	tab := &connectionTab{
		ssh:    &sshTerminal{Emulator: terminal, resize: make(chan image.Point, 1)},
		frame:  &frameTexture{},
		status: rdpclient.Snapshot{State: rdpclient.StateConnected},
	}
	defer tab.frame.Dispose()
	m.activateTab(tab)
	frame, err := tab.ssh.render()
	if err != nil {
		t.Fatal(err)
	}
	m.applySessionFrame(nil, frame.Bounds().Dx(), frame.Bounds().Dy(), 0)
	if err := c.Content().SyncHTML(); err != nil {
		t.Fatal(err)
	}
	if err := m.focusSessionInput(c); err != nil {
		t.Fatal(err)
	}
	schedule := ecs.NewSchedule("text-input")
	for _, system := range []ecs.SystemConfig{ui.SyncTextInputSystem(""), platform.SyncTextInputCaretSystem()} {
		if err := schedule.Add(system); err != nil {
			t.Fatal(err)
		}
	}
	state, _ := world.GetResource[*input.State]()
	checkCaret := func(move string, want input.TextInputRect) {
		t.Helper()
		if _, err := terminal.Write([]byte(move)); err != nil {
			t.Fatal(err)
		}
		if err := c.Content().SyncHTML(); err != nil {
			t.Fatal(err)
		}
		if err := schedule.Run(world); err != nil {
			t.Fatal(err)
		}
		if got := state.TextInputConfig(); !got.Active || got.Caret != want {
			t.Fatalf("text input config = %+v, want active with caret %+v", got, want)
		}
	}
	checkCaret("\x1b[8;13H", input.TextInputRect{X: 165, Y: 250, Width: 1, Height: 25})
	revision := state.TextInputConfig().Revision
	state.ApplyTextComposition(input.TextComposition{Active: true, Text: "ni"})
	checkCaret("\x1b[10;21H", input.TextInputRect{X: 265, Y: 300, Width: 1, Height: 25})
	world.InsertResource(scene.ViewportSize{Width: 600, Height: 355})
	for camera := range world.Query[scene.Camera]().All {
		world.GetMut[scene.Camera](camera).UpdateViewport(600, 355)
	}
	checkCaret("\x1b[10;21H", input.TextInputRect{X: 175, Y: 160, Width: 1, Height: 12.5})
	if state.TextInputConfig().Revision != revision || state.CompositionText() != "ni" {
		t.Fatal("updating the terminal caret interrupted composition")
	}
	m.updateSSH()
	select {
	case size := <-tab.ssh.resize:
		if want := image.Pt(57, 14); size != want {
			t.Fatalf("requested terminal size = %v, want %v", size, want)
		}
	default:
		t.Fatal("no terminal resize requested after shrinking the window")
	}
	if got, want := image.Pt(tab.frame.width, tab.frame.height), image.Pt(594, 304); got != want {
		t.Fatalf("padded frame size = %v, want %v", got, want)
	}
}

func TestSSHCursorBlinksWhileIdle(t *testing.T) {
	var deadline time.Time
	host := &module.Host{WakeAt: func(at time.Time) { deadline = at }}
	c, m, _, _ := mountRuntimeWorldSizeWithHost(t, 1024, 700, host)
	s := &sshTerminal{Emulator: newSSHEmulator(80, 24), resize: make(chan image.Point, 1)}
	defer s.Emulator.Close()
	tab := &connectionTab{ssh: s, frame: &frameTexture{}, status: rdpclient.Snapshot{State: rdpclient.StateConnected}}
	defer tab.frame.Dispose()
	m.activateTab(tab)
	if err := c.Content().SyncHTML(); err != nil {
		t.Fatal(err)
	}

	cursor := color.RGBA{R: 0x83, G: 0xdf, B: 0xb6, A: 255}
	background := color.RGBAModel.Convert(s.BackgroundColor()).(color.RGBA)
	expectPixel := func(x, y int, want color.RGBA) {
		t.Helper()
		if got := s.screen.RGBAAt(sshPadding+x, sshPadding+y); got != want {
			t.Fatalf("pixel at (%d, %d) = %v, want %v", x, y, got, want)
		}
	}
	expectBlinkScheduled := func() {
		t.Helper()
		if deadline.IsZero() || deadline != s.cursorBlinkAt {
			t.Fatalf("wake deadline = %v, want %v", deadline, s.cursorBlinkAt)
		}
	}

	m.updateSSH()
	expectBlinkScheduled()
	expectPixel(0, 0, cursor)
	expectPixel(sshCellWidth-1, sshCellHeight-1, cursor)
	expectPixel(sshCellWidth, 0, background)
	for _, want := range []color.RGBA{background, cursor} {
		s.cursorBlinkAt = time.Now().Add(-time.Millisecond)
		deadline = time.Time{}
		m.updateSSH()
		expectBlinkScheduled()
		expectPixel(0, 0, want)
		expectPixel(sshCellWidth-1, sshCellHeight-1, want)
	}

	s.writeOutput([]byte("\x1b[6 q"))
	deadline = time.Time{}
	m.updateSSH()
	expectPixel(0, 0, cursor)
	expectPixel(sshCellWidth-1, sshCellHeight-1, background)
	if !deadline.IsZero() {
		t.Fatal("steady cursor scheduled another blink")
	}
	s.writeOutput([]byte("\x1b[?25l"))
	m.updateSSH()
	expectPixel(0, 0, background)
}

func TestSSHStageAndFrameColors(t *testing.T) {
	c, m, _, _ := mountRuntimeWorldSizeWithHost(t, 1024, 700, &module.Host{})
	terminal := newSSHEmulator(80, 24)
	defer terminal.Close()
	tab := &connectionTab{
		ssh: &sshTerminal{
			Emulator: terminal,
			events:   make(chan sshEvent, 1),
			resize:   make(chan image.Point, 1),
		},
		frame:  &frameTexture{},
		status: rdpclient.Snapshot{State: rdpclient.StateConnected},
	}
	defer tab.frame.Dispose()
	m.activateTab(tab)
	if err := c.Content().SyncHTML(); err != nil {
		t.Fatal(err)
	}
	stage, _ := m.node("rdp-stage").Bounds()
	checkBackground := func(wantStyle string, want color.RGBA) {
		t.Helper()
		if got, _ := attribute(c, "rdp-stage", "style"); got != wantStyle {
			t.Fatalf("stage style = %q, want %q", got, wantStyle)
		}
		frame := tab.ssh.screen
		corner := frame.Bounds().Max.Sub(image.Pt(1, 1))
		for _, p := range []image.Point{{}, corner, {X: sshPadding, Y: sshPadding}} {
			if got := frame.RGBAAt(p.X, p.Y); got != want {
				t.Fatalf("frame background at %v = %v, want %v", p, got, want)
			}
		}
	}
	// Underlined spaces provide solid foreground pixels independent of the font.
	tab.ssh.events <- sshEvent{data: []byte("\x1b[4;33m \x1b[34m \x1b[38;5;4m \x1b[90m \x1b[38;5;21m \x1b[38;2;12;34;56m \x1b[0m")}
	m.updateSSH()
	if tab.frame.width == int(stage.Width) && tab.frame.height == int(stage.Height) {
		t.Fatal("test viewport must expose the stage around the frame")
	}
	defaultBg := color.RGBA{R: 0x1c, G: 0x1f, B: 0x26, A: 255}
	checkBackground("background-color:#1c1f26", defaultBg)
	for x, want := range []color.RGBA{
		{R: 0xe1, G: 0xbf, B: 0x70, A: 255},
		{R: 0x82, G: 0xaa, B: 0xff, A: 255},
		{R: 0x82, G: 0xaa, B: 0xff, A: 255},
		{R: 0x84, G: 0x8d, B: 0x9f, A: 255},
		{B: 255, A: 255},
		{R: 12, G: 34, B: 56, A: 255},
	} {
		if got := tab.ssh.screen.RGBAAt(sshPadding+x*sshCellWidth, sshPadding+sshCellHeight-2); got != want {
			t.Errorf("foreground at column %d = %v, want %v", x, got, want)
		}
	}
	customBg := color.RGBA{R: 0x32, G: 0x3a, B: 0x49, A: 255}
	tab.ssh.events <- sshEvent{data: []byte("\x1b]11;#323a49\x07")}
	m.updateSSH()
	checkBackground("background-color:#323a49", customBg)
	if &tab.frame.buffer[0] != &tab.ssh.screen.Pix[0] {
		t.Fatal("terminal and texture should share pixels")
	}
	m.activateTab(&connectionTab{frame: &frameTexture{}})
	if tab.frame.buffer != nil || tab.ssh.screen != nil || tab.frame.texture != nil {
		t.Fatal("hidden terminal retained its raster")
	}
	if got, ok := attribute(c, "rdp-stage", "style"); ok {
		t.Fatalf("non-SSH stage inherited SSH background %q", got)
	}
	m.activateTab(tab)
	checkBackground("background-color:#323a49", customBg)
	tab.ssh.events <- sshEvent{data: []byte("\x1b]111\x07")}
	m.updateSSH()
	checkBackground("background-color:#1c1f26", defaultBg)
}

func TestSSHSelectAndCopy(t *testing.T) {
	var clipboard string
	host := &module.Host{SetClipboardText: func(text string, _ func(bool)) { clipboard = text }}
	c, m, runtime, world := mountRuntimeWorldSizeWithHost(t, 1024, 700, host)
	s := &sshTerminal{Emulator: newSSHEmulator(80, 24), resize: make(chan image.Point, 1)}
	defer s.Emulator.Close()
	tab := &connectionTab{ssh: s, frame: &frameTexture{}, status: rdpclient.Snapshot{State: rdpclient.StateConnected}}
	defer tab.frame.Dispose()
	m.activateTab(tab)
	s.writeOutput([]byte("skip 你 好\r\n  row2 suffix"))
	if err := c.Content().SyncHTML(); err != nil {
		t.Fatal(err)
	}

	state, _ := world.GetResource[*input.State]()
	var pointerEvents ecs.MessageReader[scene.InputEvent]
	var htmlEvents ecs.MessageReader[htmlui.Event]
	frame := func() {
		t.Helper()
		runtime.SyncScopes()
		for _, system := range []ecs.SystemConfig{
			ui.UpdateSystem(""), ui.SyncSystem(""), scene.SyncGlobalTransformSystem(""),
			scene.SyncUIGlobalTransformSystem(""), ui.SyncAfterLayoutSystem(""), scene.DispatchInputEvents2DSystem(""),
		} {
			if err := system.Run(world); err != nil {
				t.Fatal(err)
			}
		}
		for event := range pointerEvents.All(world) {
			if err := runtime.HandleInput(*event); err != nil {
				t.Fatal(err)
			}
		}
		for event := range htmlEvents.All(world) {
			if err := runtime.HandleHTMLEvent(*event); err != nil {
				t.Fatal(err)
			}
		}
		if err := runtime.Update(1.0 / 60); err != nil {
			t.Fatal(err)
		}
		state.EndFrame()
		world.AdvanceMessages()
	}
	frame()
	frame()
	bounds, _ := m.node("rdp-frame").Bounds()
	scale, offsetX, offsetY, _ := fitSessionFrame(bounds, tab.frame.width, tab.frame.height)
	point := func(col, row float32) (float64, float64) {
		return float64(bounds.X + offsetX + (sshPadding+col*sshCellWidth)*scale),
			float64(bounds.Y + offsetY + (sshPadding+row*sshCellHeight)*scale)
	}
	startX, startY := point(5.9, 0.5) // Snap to the left edge of the wide glyph.
	endX, endY := point(6.1, 1.5)
	state.PressMouse(input.MouseLeft, endX, endY)
	frame()
	state.MoveMouse(startX, startY)
	frame()
	state.ReleaseMouse(input.MouseLeft, startX, startY)
	frame()
	const want = "你 好\n  row2"
	if got := s.selectedText(); got != want {
		t.Fatalf("selected text = %q, want %q", got, want)
	}
	y := sshPadding + 2
	bg := s.screen.RGBAAt(sshPadding+3, y)
	for _, col := range []int{5, 6} {
		if got := s.screen.RGBAAt(sshPadding+col*sshCellWidth, y); got == bg {
			t.Fatalf("selected cell %d has the terminal background", col)
		}
	}

	checkCopy := func() {
		t.Helper()
		if clipboard != want {
			t.Fatalf("clipboard = %q, want %q", clipboard, want)
		}
		clipboard = ""
	}
	chord := func(key input.KeyCode, modifiers ...input.KeyCode) {
		t.Helper()
		for _, modifier := range modifiers {
			state.PressKey(modifier)
		}
		state.PressKey(key)
		frame()
		state.ReleaseKey(key)
		for _, modifier := range modifiers {
			state.ReleaseKey(modifier)
		}
		frame()
	}
	chord(input.KeyC, input.KeyLeftControl, input.KeyLeftShift)
	checkCopy()
	chord(input.KeyC, input.KeyLeftSuper)
	checkCopy()

	// Desktop right clicks are delivered directly to the HTML surface.
	if err := runtime.HandleInput(scene.InputEvent{
		Entity: c.Content().Root(), Device: input.PointerDeviceMouse,
		Kind: scene.InputEventPress, Button: input.MouseRight, X: float32(startX), Y: float32(startY),
	}); err != nil {
		t.Fatal(err)
	}
	frame()
	button, visible := m.node("ssh-copy").Bounds()
	if !visible || button.Width == 0 {
		t.Fatal("the copy menu did not open")
	}
	x, mouseY := float64(button.X+button.Width/2), float64(button.Y+button.Height/2)
	state.PressMouse(input.MouseLeft, x, mouseY)
	frame()
	state.ReleaseMouse(input.MouseLeft, x, mouseY)
	frame()
	frame()
	checkCopy()

	sent := make(chan byte, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		var data [1]byte
		if _, err := io.ReadFull(s.Emulator, data[:]); err == nil {
			sent <- data[0]
		}
		io.Copy(io.Discard, s.Emulator)
	}()
	defer func() {
		s.InputPipe().(io.Closer).Close()
		<-finished
	}()
	chord(input.KeyC, input.KeyLeftControl)
	select {
	case b := <-sent:
		if b != 3 || clipboard != "" {
			t.Fatalf("Ctrl+C sent %d and wrote %q to the clipboard", b, clipboard)
		}
	case <-time.After(time.Second):
		t.Fatal("Ctrl+C did not send a terminal interrupt")
	}

	s.writeOutput([]byte(strings.Repeat("history\r\n", s.Height()*3)))
	state.MoveMouse(startX, startY)
	frame()
	for range 2 {
		state.ScrollMouse(0, 0.2)
		frame()
	}
	if s.offset != 1 {
		t.Fatalf("scrollback offset after fractional wheel events = %d, want 1", s.offset)
	}
	chord(input.KeyPageUp, input.KeyLeftShift)
	if s.offset != s.Height() {
		t.Fatalf("scrollback offset after Shift+Page Up = %d, want %d", s.offset, s.Height())
	}
	chord(input.KeyPageDown, input.KeyLeftShift)
	state.ScrollMouse(0, -1)
	frame()
	if s.offset != 0 {
		t.Fatalf("scrollback offset after returning to live output = %d, want 0", s.offset)
	}
}

func TestSSHHeldKeys(t *testing.T) {
	c, m, runtime, world := mountRuntimeWorldSize(t, 1024, 700)
	tab := &connectionTab{frame: &frameTexture{}}
	m.tabs = append(m.tabs, tab)
	m.activateTab(tab)
	inputs := make(chan (<-chan []byte), 1)
	m.startSSHTerminal(store.Host{}, func(ctx context.Context, _ *sshTerminal, _ image.Point, in <-chan []byte) error {
		inputs <- in
		<-ctx.Done()
		return ctx.Err()
	})
	in := <-inputs
	tab.status.State = rdpclient.StateConnected
	if err := c.Content().SyncHTML(); err != nil {
		t.Fatal(err)
	}
	runtime.SyncScopes()
	if err := ui.SyncHTMLSystem("").Run(world); err != nil {
		t.Fatal(err)
	}
	if err := m.focusSessionInput(c); err != nil {
		t.Fatal(err)
	}
	state, _ := world.GetResource[*input.State]()
	send := func(event input.Event) {
		state.ApplyEvent(event)
		platform.DispatchTextInputKey(world, &input.Dispatch{Event: event})
	}
	frame := func() {
		t.Helper()
		if err := ui.UpdateSystem("").Run(world); err != nil {
			t.Fatal(err)
		}
		state.EndFrame()
	}
	down := func(key input.KeyCode) { send(input.Event{Kind: input.EventKeyDown, Key: key}) }
	up := func(key input.KeyCode) { send(input.Event{Kind: input.EventKeyUp, Key: key}) }
	down(input.KeyLeft)
	frame()
	down(input.KeyLeft)
	down(input.KeyLeft)
	up(input.KeyLeft)
	frame()
	frame() // An idle frame after release must not send another escape sequence.
	down(input.KeyLeftControl)
	down(input.KeyB)
	frame()
	down(input.KeyB)
	up(input.KeyLeftControl)
	up(input.KeyB)
	frame()
	for range 3 {
		down(input.KeyA)
		send(input.Event{Kind: input.EventTextInput, Text: "a"})
	}
	up(input.KeyA)
	for range 2 {
		down(input.KeyBackspace)
		send(input.Event{Kind: input.EventTextCommand, Command: input.TextCommandBackspace})
	}
	up(input.KeyBackspace)
	frame()
	send(input.Event{Kind: input.EventTextComposition, Composition: input.TextComposition{Active: true, Text: "ni"}})
	down(input.KeyLeft)
	down(input.KeyLeft)
	up(input.KeyLeft)
	send(input.Event{Kind: input.EventTextInput, Text: "你"})
	frame()

	expect := func(want string) {
		t.Helper()
		tab.ssh.SendText("marker")
		var got strings.Builder
		deadline := time.After(time.Second)
		for {
			select {
			case b := <-in:
				if string(b) == "marker" {
					if got.String() != want {
						t.Fatalf("SSH input = %q, want %q", got.String(), want)
					}
					return
				}
				got.Write(b)
			case <-deadline:
				t.Fatalf("SSH input did not reach marker, got %q", got.String())
			}
		}
	}
	expect("\x1b[D\x1b[D\x1b[D\x02\x02aaa\x7f\x7f你")

	for _, tc := range []struct{ output, want string }{
		{"", "\x1b[H\x1b[F"},
		{"\x1b[?1h", "\x1bOH\x1bOF"},
		{"\x1b[?1l", "\x1b[H\x1b[F"},
		{"\x1b[?1h\x1bc", "\x1b[H\x1b[F"},
	} {
		tab.ssh.writeOutput([]byte(tc.output))
		down(input.KeyHome)
		up(input.KeyHome)
		down(input.KeyEnd)
		up(input.KeyEnd)
		frame()
		expect(tc.want)
	}
}

func TestSSHMouseWheelFollowsMouseReporting(t *testing.T) {
	c, m, runtime := mountRuntimeSize(t, 1024, 700)
	tab := &connectionTab{frame: &frameTexture{}}
	m.tabs = append(m.tabs, tab)
	m.activateTab(tab)
	inputs := make(chan (<-chan []byte), 1)
	m.startSSHTerminal(store.Host{}, func(ctx context.Context, _ *sshTerminal, _ image.Point, in <-chan []byte) error {
		inputs <- in
		<-ctx.Done()
		return ctx.Err()
	})
	s := tab.ssh
	in := <-inputs
	tab.status.State = rdpclient.StateConnected
	m.renderSession()
	m.applySessionFrame(nil, 2*sshPadding+s.Width()*sshCellWidth, 2*sshPadding+s.Height()*sshCellHeight, 0)
	if err := c.Content().SyncHTML(); err != nil {
		t.Fatal(err)
	}
	bounds, ok := m.node("rdp-frame").Bounds()
	if !ok {
		t.Fatal("missing SSH frame")
	}
	scale, offsetX, offsetY, _ := fitSessionFrame(bounds, tab.frame.width, tab.frame.height)
	wheel := scene.InputEvent{
		Entity: c.Content().Root(), Kind: scene.InputEventWheel, Device: input.PointerDeviceMouse,
		X: bounds.X + offsetX + (sshPadding+3.75*sshCellWidth)*scale,
		Y: bounds.Y + offsetY + (sshPadding+2.5*sshCellHeight)*scale,
	}
	scroll := func(delta float32) {
		t.Helper()
		wheel.WheelY = delta
		if err := runtime.HandleInput(wheel); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(want string) {
		t.Helper()
		// The marker follows any mouse reports through the same input pipe.
		s.SendText("marker")
		var got strings.Builder
		for {
			select {
			case data := <-in:
				if string(data) == "marker" {
					if got.String() != want {
						t.Fatalf("SSH input = %q, want %q", got.String(), want)
					}
					return
				}
				got.Write(data)
			case <-time.After(time.Second):
				t.Fatalf("SSH input did not reach the marker, got %q", got.String())
			}
		}
	}

	s.writeOutput([]byte(strings.Repeat("history\r\n", 2*s.Height())))
	s.writeOutput([]byte("\x1b[?1000;1006h"))
	scroll(0.5)
	expect("")
	scroll(0.5)
	expect("\x1b[<64;4;3M")
	s.writeOutput([]byte("\x1b[?1049h\x1b[?1002h\x1b[?1000l"))
	scroll(-2)
	expect("\x1b[<65;4;3M\x1b[<65;4;3M")
	s.writeOutput([]byte("\x1b[?1002l\x1b[?1049l"))
	scroll(1)
	expect("")
	if s.offset != 3 {
		t.Fatalf("scrollback offset = %d, want 3", s.offset)
	}
}

func TestSSHScrollbackSettingAppliesToOpenSession(t *testing.T) {
	c, m, runtime := mountRuntimeSize(t, 1024, 700)
	h := store.Host{ID: store.NewID(), Name: "build", Protocol: store.SSH, Address: "localhost", Port: 22, User: "tester", Password: "login"}
	if err := m.vault.SaveHost(h); err != nil {
		t.Fatal(err)
	}
	tab := &connectionTab{selected: h.ID, frame: &frameTexture{}}
	m.tabs = append(m.tabs, tab)
	m.activateTab(tab)
	m.startSSHTerminal(h, func(ctx context.Context, _ *sshTerminal, _ image.Point, _ <-chan []byte) error {
		<-ctx.Done()
		return ctx.Err()
	})
	s := tab.ssh
	s.writeOutput([]byte(strings.Repeat("older\r\n", 5001) + strings.Repeat("recent\r\n", s.Height()+2)))
	if got := s.ScrollbackLen(); got != 5000 {
		t.Fatalf("SSH history length = %d, want 5000", got)
	}
	s.scroll(5000)

	htmlEvent := func(id string, kind htmlui.EventKind, value string) {
		t.Helper()
		if err := runtime.HandleHTMLEvent(htmlui.Event{Entity: c.Content().Root(), ID: id, Kind: kind, Value: value}); err != nil {
			t.Fatal(err)
		}
	}
	const field = "setting-ssh-scrollback"
	htmlEvent("nav-settings", htmlui.EventClick, "")
	if value, _ := attribute(c, field, "value"); value != "5000" {
		t.Fatalf("scrollback setting value = %q, want 5000", value)
	}
	htmlEvent(field, htmlui.EventInput, "5001")
	htmlEvent(field+"-save", htmlui.EventClick, "")
	if got := m.vault.Settings().SSHScrollbackLines; got != 5000 {
		t.Fatalf("out-of-range limit changed the setting to %d", got)
	}
	htmlEvent(field, htmlui.EventInput, "2")
	htmlEvent(field+"-save", htmlui.EventClick, "")
	if err := runtime.Update(1.0 / 60); err != nil {
		t.Fatal(err)
	}
	if got := m.vault.Settings().SSHScrollbackLines; got != 2 {
		t.Fatalf("saved SSH scrollback limit = %d, want 2", got)
	}
	if got := s.ScrollbackLen(); got != 2 || s.offset != 2 || s.ScrollbackCellAt(0, 0).Content != "r" {
		t.Fatalf("SSH scrollback after reducing its limit has %d rows at offset %d", got, s.offset)
	}
}

func TestSSHSelectScrollback(t *testing.T) {
	s := &sshTerminal{Emulator: newSSHEmulator(12, 2)}
	defer s.Emulator.Close()
	s.SetScrollbackSize(2)
	s.writeOutput([]byte("old\r\nlive\r\nlast"))
	s.scroll(1)
	s.selection = sshSelection{anchor: image.Pt(1, 0), end: image.Pt(2, 1)}
	const want = "ld\nli"
	if got := s.selectedText(); got != want {
		t.Fatalf("selected scrollback = %q, want %q", got, want)
	}
	s.writeOutput([]byte("\r\nmore"))
	if got := s.selectedText(); got != want || s.offset != 2 {
		t.Fatalf("selected scrollback after output = %q at offset %d, want %q at offset 2", got, s.offset, want)
	}
	s.selection = sshSelection{anchor: image.Pt(0, 1), end: image.Pt(2, 2)}
	s.writeOutput([]byte("\r\nnext"))
	if got := s.selectedText(); got != "live\nla" {
		t.Fatalf("selected scrollback after an older row expired = %q, want %q", got, "live\nla")
	}
	s.writeOutput([]byte("\r\nnew"))
	if got := s.selectedText(); got != "" {
		t.Fatalf("expired history kept a selection of %q", got)
	}
}

func TestSSHScrollbackKeepsVisibleRowDuringOutput(t *testing.T) {
	s := &sshTerminal{Emulator: newSSHEmulator(12, 2)}
	defer s.Emulator.Close()
	s.SetScrollbackSize(3)
	s.writeOutput([]byte("one\r\ntwo\r\nthree\r\nfour"))
	s.scroll(1)
	for _, step := range []struct {
		output, firstCell string
		offset            int
	}{
		{"five", "t", 2},
		{"six", "t", 3},
		{"seven", "t", 3},
		{"eight", "f", 3},
	} {
		s.writeOutput([]byte("\r\n" + step.output))
		history := s.historyRows()
		cell := s.screenCell(0, history-s.offset, history)
		if cell == nil || cell.Content != step.firstCell || s.offset != step.offset {
			t.Fatalf("after %q, top cell = %+v at offset %d, want %q at offset %d", step.output, cell, s.offset, step.firstCell, step.offset)
		}
	}
}

func TestSSHLoginPasswordPersists(t *testing.T) {
	host := &module.Host{RequestRender: func() {}}
	launcher := &platform.DesktopWindow{}
	defer launcher.Bind(host)()
	dir := t.TempDir()
	c, m, runtime, world := mountRuntimeWithVault(t, 1024, 700, host, dir)
	h := store.Host{ID: store.NewID(), Name: "build", Protocol: store.SSH, Address: "localhost", Port: 22, User: "tester", Password: "old"}
	if err := m.vault.SaveHost(h); err != nil {
		t.Fatal(err)
	}
	m.click(c, "edit:"+h.ID)
	if err := c.Content().SyncHTML(); err != nil {
		t.Fatal(err)
	}
	password, ok := c.Content().HTMLControl(c.Content().Root(), "field-ssh-password")
	if !ok || !c.Content().Focus(password) {
		t.Fatal("cannot focus the SSH password field")
	}
	const secret = "  p@sswørd  "
	state, _ := world.GetResource[*input.State]()
	state.PressKey(input.KeyLeftControl)
	state.PressKey(input.KeyA)
	if err := ui.UpdateSystem("").Run(world); err != nil {
		t.Fatal(err)
	}
	state.ReleaseKey(input.KeyA)
	state.ReleaseKey(input.KeyLeftControl)
	state.EndFrame()
	state.CommitText(secret)
	state.PressKey(input.KeyEnter)
	if err := ui.UpdateSystem("").Run(world); err != nil {
		t.Fatal(err)
	}
	if htmlui.ControlValue(world, password) != secret {
		t.Fatal("the password field did not accept the input verbatim")
	}
	var events ecs.MessageReader[htmlui.Event]
	for event := range events.All(world) {
		if err := runtime.HandleHTMLEvent(*event); err != nil {
			t.Fatal(err)
		}
	}
	if m.page != "hosts" {
		t.Fatal("pressing Enter in the SSH password field did not save the host")
	}
	if _, hidden := attribute(c, "toast", "hidden"); hidden {
		t.Fatal("saving the password did not show a confirmation")
	}
	if err := runtime.Close(); err != nil {
		t.Fatal(err)
	}

	c, m, _, world = mountRuntimeWithVault(t, 1024, 700, host, dir)
	hosts := m.vault.Snapshot().Hosts
	if len(hosts) != 1 || hosts[0].Password != secret || hosts[0].SSHKeyPath != "" {
		t.Fatal("the SSH password did not survive reopening the vault")
	}
	m.click(c, "edit:"+hosts[0].ID)
	if err := c.Content().SyncHTML(); err != nil {
		t.Fatal(err)
	}
	password, ok = c.Content().HTMLControl(c.Content().Root(), "field-ssh-password")
	if !ok || htmlui.ControlValue(world, password) != secret {
		t.Fatal("reopening the SSH host did not restore the password field")
	}
}

func TestSSHHostEditor(t *testing.T) {
	launcher := &platform.DesktopWindow{}
	host := &module.Host{RequestRender: func() {}}
	defer launcher.Bind(host)()
	c, m, _, _ := mountRuntimeWithVault(t, 1024, 700, host, t.TempDir())
	m.click(c, "add-host")
	m.input("field-password", "rdp-only")
	m.click(c, "protocol-ssh")
	for _, id := range []string{"rdp-credentials", "desktop-options", "ssh-unlock"} {
		if _, hidden := attribute(c, id, "hidden"); !hidden {
			t.Fatalf("%s visible", id)
		}
	}
	if m.fields["ssh-port"] != "22" {
		t.Fatal("incorrect default port")
	}
	m.input("field-name", "build")
	m.input("field-address", "[::1]")
	m.input("field-ssh-user", "tester")
	m.click(c, "edit-save")
	if len(m.vault.Snapshot().Hosts) != 0 {
		t.Fatal("saved without SSH credentials")
	}
	m.input("field-ssh-password", "login")
	m.input("field-ssh-key", "~/.ssh/id_ed25519")
	m.input("field-ssh-passphrase", "unlock")
	m.input("field-ssh-port", "2222")
	m.click(c, "edit-save")
	h := m.vault.Snapshot().Hosts[0]
	if h.Protocol != store.SSH || h.Endpoint() != "[::1]:2222" || h.User != "tester" || h.Password != "unlock" || h.SSHKeyPath != "~/.ssh/id_ed25519" || h.Clipboard || h.Width != 0 {
		t.Fatal("incorrect SSH record")
	}
	m.click(c, "edit:"+h.ID)
	if m.fields["ssh-passphrase"] != "unlock" || m.fields["ssh-password"] != "" {
		t.Fatal("private key passphrase leaked into login field")
	}
	m.input("field-ssh-key", "")
	m.input("field-ssh-password", "new-login")
	m.click(c, "edit-save")
	h, _ = m.findHost(h.ID)
	if h.Password != "new-login" || h.SSHKeyPath != "" || m.fields["ssh-password"] != "" || m.fields["ssh-passphrase"] != "" {
		t.Fatal("incorrect password update")
	}
	m.click(c, "connect:"+h.ID)
	if len(m.tabs) != 1 || m.page != "rdp" || m.selected != h.ID || m.ssh == nil {
		t.Fatal("incorrect SSH tab")
	}
}
