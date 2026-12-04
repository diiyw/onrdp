package app

import (
	"context"
	"errors"
	"fmt"
	"image"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/vt"
	"github.com/onix-engine/onix/input"
	"github.com/onix-engine/onix/module"
	"onrdp/internal/i18n"
	"onrdp/internal/mcpserver"
	"onrdp/internal/rdpclient"
	"onrdp/internal/store"
)

type mcpApp struct {
	mod   *Mod
	vault *store.Vault
	wake  func()
	queue chan func(*module.Context)
}

// Session and terminal state belong to the app loop. HTTP handlers queue work
// there, then encode the captured image on their own goroutine.
func onAppLoop[T any](ctx context.Context, app *mcpApp, action func(*module.Context) (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	type result struct {
		value T
		err   error
	}
	reply := make(chan result, 1)
	var zero T
	select {
	case <-ctx.Done():
		return zero, ctx.Err()
	case app.queue <- func(c *module.Context) {
		if ctx.Err() == nil {
			value, err := action(c)
			reply <- result{value, err}
		}
	}:
		app.wake()
	default:
		return zero, errors.New("OnRDP is busy")
	}
	select {
	case <-ctx.Done():
		return zero, ctx.Err()
	case r := <-reply:
		return r.value, r.err
	}
}

func (a *mcpApp) Hosts() []mcpserver.Host {
	hosts := a.vault.Snapshot().Hosts
	result := make([]mcpserver.Host, 0, len(hosts))
	for _, host := range hosts {
		protocol := host.Protocol
		if protocol == "" {
			protocol = "rdp"
		}
		result = append(result, mcpserver.Host{
			ID: host.ID, Name: host.Name, Protocol: protocol, Address: host.Address,
			Group: host.Group, Port: host.Port,
		})
	}
	return result
}

func (a *mcpApp) Connect(ctx context.Context, id string) (mcpserver.Connection, error) {
	return onAppLoop(ctx, a, func(c *module.Context) (mcpserver.Connection, error) {
		m := a.mod
		_, ok := m.findHost(id)
		if !ok {
			return mcpserver.Connection{}, errors.New("saved host not found")
		}
		tab := m.tabFor(id)
		if tab == nil || tab.mcpStatus().State == rdpclient.StateClosed {
			if tab != nil && tab.detached != nil {
				tab.reconnectRequested = true
				tab.target.wake()
				return mcpserver.Connection{HostID: id, State: "connecting"}, nil
			}
			if m.confirm != "" {
				return mcpserver.Connection{}, errors.New("OnRDP is waiting for confirmation")
			}
			if m.page == "edit" {
				m.clearSecrets(c)
			}
			if tab == nil {
				m.openHost(id)
				tab = m.tabFor(id)
				if tab == nil {
					return mcpserver.Connection{}, errors.New("host protocol is unavailable on this platform")
				}
			} else {
				m.activateTab(tab)
				m.retryConnection()
			}
		}
		state := "disconnected"
		switch tab.mcpStatus().State {
		case rdpclient.StateConnecting:
			state = "connecting"
		case rdpclient.StateConnected:
			state = "connected"
		}
		return mcpserver.Connection{HostID: id, State: state}, nil
	})
}

func (tab *connectionTab) mcpStatus() rdpclient.Snapshot {
	if tab.client != nil {
		return tab.client.Status()
	}
	if tab.mirror != nil && tab.mirror.run != nil {
		run := tab.mirror.run
		if run.cancelledForSwitch || run == tab.mirror.exitRun {
			return rdpclient.Snapshot{State: rdpclient.StateConnecting}
		}
		if done, err := run.native.State(); done {
			return rdpclient.Snapshot{State: rdpclient.StateClosed, Error: err}
		}
		width, height := run.native.FrameSize()
		if width > 0 && height > 0 {
			return rdpclient.Snapshot{State: rdpclient.StateConnected, Width: width, Height: height}
		}
		return rdpclient.Snapshot{State: rdpclient.StateConnecting}
	}
	return tab.status
}

func (tab *connectionTab) mcpMirror() *mirrorRun {
	if tab.mirror == nil || tab.mirror.run == nil {
		return nil
	}
	run := tab.mirror.run
	done, _ := run.native.State()
	if done || run.cancelledForSwitch {
		return nil
	}
	return run
}

func (a *mcpApp) connectedTab(id string) (*connectionTab, rdpclient.Snapshot, error) {
	tab := a.mod.tabFor(id)
	if tab == nil {
		return nil, rdpclient.Snapshot{}, errors.New("open a session with connect_host first")
	}
	status := tab.mcpStatus()
	if status.State != rdpclient.StateConnected {
		if status.Error != nil {
			return nil, status, fmt.Errorf("host is not connected: %s", i18n.ErrorText("en", status.Error))
		}
		return nil, status, errors.New("host is not connected yet")
	}
	return tab, status, nil
}

func (a *mcpApp) Keyboard(ctx context.Context, args mcpserver.KeyboardArgs) error {
	keys, err := parseMCPKeys(args.Keys)
	if err != nil {
		return err
	}
	_, err = onAppLoop(ctx, a, func(*module.Context) (struct{}, error) {
		tab, _, err := a.connectedTab(args.HostID)
		if err != nil {
			return struct{}{}, err
		}
		return struct{}{}, tab.sendMCPKeyboard(args.Text, keys)
	})
	return err
}

func (a *mcpApp) Click(ctx context.Context, args mcpserver.ClickArgs) error {
	var button input.MouseButton
	switch args.Button {
	case "", "left":
		button = input.MouseLeft
	case "right":
		button = input.MouseRight
	case "middle":
		button = input.MouseMiddle
	default:
		return errors.New("button must be left, right, or middle")
	}
	_, err := onAppLoop(ctx, a, func(*module.Context) (struct{}, error) {
		tab, status, err := a.connectedTab(args.HostID)
		if err != nil {
			return struct{}{}, err
		}
		width, height := status.Width, status.Height
		if tab.ssh != nil {
			width = sshPadding*2 + tab.ssh.Width()*sshCellWidth
			height = sshPadding*2 + tab.ssh.Height()*sshCellHeight
		}
		if args.X < 0 || args.Y < 0 || args.X >= width || args.Y >= height {
			return struct{}{}, fmt.Errorf("coordinates outside the %d×%d screen", width, height)
		}
		return struct{}{}, tab.clickMCP(button, args.X, args.Y, width, height)
	})
	return err
}

func (tab *connectionTab) clickMCP(button input.MouseButton, x, y, width, height int) error {
	switch {
	case tab.client != nil:
		tab.client.MouseButton(int(button), true, x, y)
		tab.client.MouseButton(int(button), false, x, y)
	case tab.ssh != nil:
		x, y = x-sshPadding, y-sshPadding
		if x < 0 || y < 0 || x >= tab.ssh.Width()*sshCellWidth || y >= tab.ssh.Height()*sshCellHeight {
			return errors.New("coordinates outside the SSH terminal cells")
		}
		mouse := vt.MouseClick{X: x / sshCellWidth, Y: y / sshCellHeight, Button: vt.MouseLeft}
		switch button {
		case input.MouseRight:
			mouse.Button = vt.MouseRight
		case input.MouseMiddle:
			mouse.Button = vt.MouseMiddle
		}
		tab.ssh.SendMouse(mouse)
		tab.ssh.SendMouse(vt.MouseRelease(mouse))
	case tab.mirror != nil:
		run := tab.mcpMirror()
		if run == nil {
			return errors.New("Android display is unavailable")
		}
		run.mouseButton(int(button), true, x, y, width, height)
		run.mouseButton(int(button), false, x, y, width, height)
	}
	return nil
}

func (a *mcpApp) Screenshot(ctx context.Context, id string) (*image.NRGBA, error) {
	return onAppLoop(ctx, a, func(*module.Context) (*image.NRGBA, error) {
		tab, _, err := a.connectedTab(id)
		if err != nil {
			return nil, err
		}
		var frame *image.NRGBA
		switch {
		case tab.ssh != nil:
			screen, err := tab.ssh.render()
			if err != nil {
				return nil, err
			}
			frame = &image.NRGBA{Pix: slices.Clone(screen.Pix), Stride: screen.Stride, Rect: screen.Rect}
		case tab.mirror != nil:
			if run := tab.mcpMirror(); run != nil {
				frame = run.native.Screenshot(tab.mirror.pixels)
			}
		default:
			if client, ok := tab.client.(interface{ Screenshot() *image.NRGBA }); ok {
				frame = client.Screenshot()
			}
		}
		if frame == nil {
			return nil, errors.New("no frame available yet")
		}
		return frame, nil
	})
}

var mcpNamedKeys = map[string]input.KeyCode{
	"enter": input.KeyEnter, "tab": input.KeyTab, "escape": input.KeyEscape, "esc": input.KeyEscape,
	"backspace": input.KeyBackspace, "delete": input.KeyDelete, "insert": input.KeyInsert,
	"up": input.KeyUp, "down": input.KeyDown, "left": input.KeyLeft, "right": input.KeyRight,
	"home": input.KeyHome, "end": input.KeyEnd, "pageup": input.KeyPageUp, "pagedown": input.KeyPageDown,
	"space": input.KeySpace, "ctrl": input.KeyLeftControl, "control": input.KeyLeftControl, "alt": input.KeyLeftAlt,
	"shift": input.KeyLeftShift, "super": input.KeyLeftSuper, "win": input.KeyLeftSuper, "meta": input.KeyLeftSuper,
}

func parseMCPKeys(names []string) ([]input.KeyCode, error) {
	keys := make([]input.KeyCode, 0, len(names))
	for _, name := range names {
		normalized := strings.ToLower(strings.TrimSpace(name))
		code, ok := mcpNamedKeys[normalized]
		switch {
		case ok:
		case len(normalized) == 1 && normalized[0] >= 'a' && normalized[0] <= 'z':
			code = input.KeyA + input.KeyCode(normalized[0]-'a')
		case len(normalized) == 1 && normalized[0] >= '0' && normalized[0] <= '9':
			code = input.KeyNum0 + input.KeyCode(normalized[0]-'0')
		case strings.HasPrefix(normalized, "f"):
			number, err := strconv.Atoi(normalized[1:])
			if err != nil || number < 1 || number > 12 {
				return nil, fmt.Errorf("unknown key %q", name)
			}
			code = input.KeyF1 + input.KeyCode(number-1)
		default:
			return nil, fmt.Errorf("unknown key %q", name)
		}
		if slices.Contains(keys, code) {
			return nil, fmt.Errorf("duplicate key %q", name)
		}
		keys = append(keys, code)
	}
	return keys, nil
}

func (tab *connectionTab) sendMCPKeyboard(text string, keys []input.KeyCode) error {
	switch {
	case tab.ssh != nil:
		return tab.ssh.sendMCPKeyboard(text, keys)
	case tab.mirror != nil:
		run := tab.mcpMirror()
		if run == nil {
			return errors.New("Android display is unavailable")
		}
		if text != "" {
			run.native.TypeText(text)
			return nil
		}
		var meta uint32
		for _, key := range keys {
			switch key {
			case input.KeyLeftControl:
				meta |= 0x1000
			case input.KeyLeftAlt:
				meta |= 2
			case input.KeyLeftShift:
				meta |= 1
			case input.KeyLeftSuper:
				meta |= 0x10000
			}
		}
		for _, key := range keys {
			run.native.Key(androidChordKey(key), meta, true)
		}
		for _, key := range slices.Backward(keys) {
			run.native.Key(androidChordKey(key), meta, false)
		}
	case tab.client != nil:
		if text != "" {
			tab.client.SendText(text)
		} else {
			chord := make([]rdpclient.Key, 0, len(keys))
			for _, key := range keys {
				code, _ := rdpclient.Scancode(key)
				chord = append(chord, code)
			}
			tab.client.SendSequence(chord)
		}
	}
	return nil
}

func (s *sshTerminal) sendMCPKeyboard(text string, keys []input.KeyCode) error {
	var event vt.KeyPressEvent
	for _, key := range keys {
		var code rune
		switch {
		case key == input.KeyLeftControl:
			event.Mod |= vt.ModCtrl
		case key == input.KeyLeftAlt:
			event.Mod |= vt.ModAlt
		case key == input.KeyLeftShift:
			event.Mod |= vt.ModShift
		case key == input.KeyLeftSuper:
			return errors.New("SSH does not support the Super key")
		case key == input.KeyEnter:
			code = vt.KeyEnter
		case key == input.KeyBackspace:
			code = vt.KeyBackspace
		case key >= input.KeyF1 && key <= input.KeyF12:
			code = vt.KeyF1 + rune(key-input.KeyF1)
		case key >= input.KeyA && key <= input.KeyZ:
			code = 'a' + rune(key-input.KeyA)
		case key == input.KeySpace || key >= input.KeyNum0 && key <= input.KeyNum9:
			code = rune(key)
		default:
			code = sshKeys[key]
		}
		if code != 0 {
			if event.Code != 0 {
				return errors.New("SSH accepts one key plus modifiers")
			}
			event.Code = code
		}
	}
	if text == "" && event.Code == 0 {
		return errors.New("SSH requires a key in addition to any modifiers")
	}
	s.clearSelection()
	s.offset, s.repaint = 0, true
	if text != "" {
		s.SendText(strings.ReplaceAll(text, "\n", "\r"))
	} else {
		s.SendKey(event)
	}
	if s.wake != nil {
		s.wake()
	}
	return nil
}
