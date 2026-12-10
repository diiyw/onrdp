package app

import (
	"image"
	"strings"

	"github.com/charmbracelet/x/vt"
	"github.com/onix-engine/onix/input"
	"github.com/onix-engine/onix/scene"
	"onrdp/internal/rdpclient"
)

func (m *Mod) sshGridPosition(x, y float32) (float32, float32, bool) {
	bounds, ok := m.node("rdp-frame").Bounds()
	if !ok {
		return 0, 0, false
	}
	scale, offsetX, offsetY, ok := fitSessionFrame(bounds, m.frame.width, m.frame.height)
	if !ok {
		return 0, 0, false
	}
	x = ((x-bounds.X-offsetX)/scale - sshPadding) / sshCellWidth
	y = ((y-bounds.Y-offsetY)/scale - sshPadding) / sshCellHeight
	return x, y, true
}

func (m *Mod) sshSelectionPoint(x, y float32, clamp bool) (image.Point, bool) {
	x, y, ok := m.sshGridPosition(x, y)
	if !ok {
		return image.Point{}, false
	}
	s := m.ssh
	if !clamp && (x < 0 || y < 0 || x >= float32(s.Width()) || y >= float32(s.Height())) {
		return image.Point{}, false
	}
	history := s.historyRows()
	row := history - s.offset + min(max(int(y), 0), s.Height()-1)
	if x <= 0 || x >= float32(s.Width()) {
		return image.Pt(min(max(int(x), 0), s.Width()), row), true
	}
	// Snap to the nearest edge of a glyph, including both cells of wide text.
	start := s.glyphStart(int(x), row, history)
	end := start + 1
	if cell := s.screenCell(start, row, history); cell != nil {
		end = min(s.Width(), start+max(1, cell.Width))
	}
	if x >= float32(start+end)/2 {
		start = end
	}
	return image.Pt(start, row), true
}

func (m *Mod) sshPointer(event scene.InputEvent, blocked bool) {
	if m.confirm != "" || m.status.State != rdpclient.StateConnected {
		return
	}
	s := m.ssh
	selection := &s.selection
	if selection.dragging {
		switch event.Kind {
		case scene.InputEventMove, scene.InputEventRelease:
			if event.Kind == scene.InputEventRelease && event.Button != input.MouseLeft {
				return
			}
			if point, ok := m.sshSelectionPoint(event.X, event.Y, true); ok && point != selection.end {
				selection.end = point
				s.repaint = true
			}
			selection.dragging = event.Kind == scene.InputEventMove
			return
		case scene.InputEventCancel:
			selection.dragging = false
			return
		}
	}
	if m.sshCopyMenu {
		bounds, _ := m.node("ssh-copy-menu").Bounds()
		if containsPoint(bounds, event.X, event.Y) && event.Button != input.MouseRight {
			return
		}
		if event.Kind == scene.InputEventPress || event.Kind == scene.InputEventWheel {
			m.closeSSHCopyMenu()
		}
	}
	if blocked {
		return
	}
	switch event.Kind {
	case scene.InputEventWheel:
		if len(s.mouseModes) > 0 && s.offset == 0 && !selection.dragging {
			x, y, ok := m.sshGridPosition(event.X, event.Y)
			if ok && x >= 0 && y >= 0 && x < float32(s.Width()) && y < float32(s.Height()) {
				s.sendMouseWheel(int(x), int(y), event.WheelY)
			}
			return
		}
		if s.IsAltScreen() {
			return
		}
		delta := s.wheelRemainder + event.WheelY*3
		lines := int(delta)
		s.wheelRemainder = delta - float32(lines)
		if s.scroll(lines) && selection.dragging {
			if point, ok := m.sshSelectionPoint(event.X, event.Y, true); ok {
				selection.end = point
			}
		}
	case scene.InputEventPress:
		switch event.Button {
		case input.MouseLeft:
			s.clearSelection()
			m.focusInput = true
			if point, ok := m.sshSelectionPoint(event.X, event.Y, false); ok {
				*selection = sshSelection{anchor: point, end: point, dragging: true}
			}
		case input.MouseRight:
			m.openSSHCopyMenu(event.X, event.Y)
		}
	}
}

func (s *sshTerminal) sendMouseWheel(x, y int, delta float32) {
	delta += s.mouseWheel
	steps := int(delta)
	s.mouseWheel = delta - float32(steps)
	button := vt.MouseWheelUp
	if steps < 0 {
		button = vt.MouseWheelDown
		steps = -steps
	}
	// Bound bursts from trackpads so one frame cannot fill the SSH input queue.
	for range min(steps, 20) {
		s.SendMouse(vt.MouseWheel{X: x, Y: y, Button: button})
	}
}

func (m *Mod) openSSHCopyMenu(x, y float32) {
	stage, visible := m.node("rdp-stage").Bounds()
	if !visible || !containsPoint(stage, x, y) {
		return
	}
	selection := m.ssh.selection
	canCopy := selection.anchor != selection.end && !selection.dragging && m.host != nil && m.host.SetClipboardText != nil
	canPaste := m.host != nil && (m.host.Context != nil || m.ssh.clipboard.enabled) && m.vault.Settings().Clipboard
	if !canCopy && !canPaste {
		return
	}
	m.hide("ssh-copy", !canCopy)
	m.hide("ssh-paste", !canPaste)
	rows := 1
	if canCopy && canPaste {
		rows++
	}
	m.placePopup("ssh-copy-menu", popupPoint{x, y}, compactMenuWidth, menuHeight(rows))
	m.hide("ssh-copy-menu", false)
	m.sshCopyMenu = true
}

func (m *Mod) closeSSHCopyMenu() {
	if m.sshCopyMenu {
		m.sshCopyMenu = false
		m.hide("ssh-copy-menu", true)
	}
}

func (m *Mod) copySSHSelection() {
	m.closeSSHCopyMenu()
	if m.ssh == nil || m.status.State != rdpclient.StateConnected || m.host == nil || m.host.SetClipboardText == nil {
		return
	}
	if text := m.ssh.selectedText(); text != "" {
		m.host.SetClipboardText(text, nil)
	}
}

func (m *Mod) sshCaretRect() (input.TextInputRect, bool) {
	if m.page != "rdp" || m.ssh == nil || m.status.State != rdpclient.StateConnected || m.confirm != "" || m.picker != nil {
		return input.TextInputRect{}, false
	}
	bounds, ok := m.node("rdp-frame").Bounds()
	if !ok {
		return input.TextInputRect{}, false
	}
	scale, offsetX, offsetY, ok := fitSessionFrame(bounds, m.frame.width, m.frame.height)
	if !ok {
		return input.TextInputRect{}, false
	}
	cursor := m.ssh.CursorPosition()
	return input.TextInputRect{
		X:      bounds.X + offsetX + float32(sshPadding+cursor.X*sshCellWidth)*scale,
		Y:      bounds.Y + offsetY + float32(sshPadding+cursor.Y*sshCellHeight)*scale,
		Width:  1,
		Height: sshCellHeight * scale,
	}, true
}

var sshKeys = map[input.KeyCode]rune{
	input.KeyEscape: vt.KeyEscape, input.KeyTab: vt.KeyTab, input.KeyKPEnter: vt.KeyEnter,
	input.KeyUp: vt.KeyUp, input.KeyDown: vt.KeyDown, input.KeyRight: vt.KeyRight, input.KeyLeft: vt.KeyLeft,
	input.KeyPageUp: vt.KeyPgUp, input.KeyPageDown: vt.KeyPgDown, input.KeyHome: vt.KeyHome, input.KeyEnd: vt.KeyEnd,
	input.KeyInsert: vt.KeyInsert, input.KeyDelete: vt.KeyDelete,
}

func (s *sshTerminal) sendKey(event vt.KeyPressEvent) {
	// vt encodes Home and End in normal cursor mode even after DECCKM is set.
	if s.appCursorKeys {
		switch event {
		case vt.KeyPressEvent{Code: vt.KeyHome}:
			s.SendText("\x1bOH")
			return
		case vt.KeyPressEvent{Code: vt.KeyEnd}:
			s.SendText("\x1bOF")
			return
		}
	}
	s.Emulator.SendKey(event)
}

type sshKeyPress struct {
	key  input.KeyCode
	mods input.Modifiers
}

func (m *Mod) recordSSHKey(key input.KeyCode, state *input.State) {
	if m.page != "rdp" || m.ssh == nil || m.confirm != "" || m.picker != nil ||
		m.status.State != rdpclient.StateConnected || state.Composing() {
		return
	}
	var mods input.Modifiers
	if state.KeyHeld(input.KeyLeftControl) || state.KeyHeld(input.KeyRightControl) {
		mods |= input.ModifierControl
	}
	if state.KeyHeld(input.KeyLeftSuper) || state.KeyHeld(input.KeyRightSuper) {
		mods |= input.ModifierSuper
	}
	if state.KeyHeld(input.KeyLeftShift) || state.KeyHeld(input.KeyRightShift) {
		mods |= input.ModifierShift
	}
	if state.KeyHeld(input.KeyLeftAlt) || state.KeyHeld(input.KeyRightAlt) {
		mods |= input.ModifierAlt
	}
	m.ssh.keyPresses = append(m.ssh.keyPresses, sshKeyPress{key, mods})
}

func (m *Mod) sshKeys(state *input.State) bool {
	s := m.ssh
	if s == nil {
		return true
	}
	presses := s.keyPresses
	s.keyPresses = s.keyPresses[:0]
	if m.confirm != "" || m.picker != nil || m.status.State != rdpclient.StateConnected {
		return true
	}
	// Clicking the terminal can clear the input control until the module
	// restores focus later in this frame, after native dispatch has run.
	if len(presses) == 0 {
		for _, key := range rdpclient.Keycodes() {
			if state.KeyPressed(key) && !state.KeyPressedDuringComposition(key) {
				presses = append(presses, sshKeyPress{key, state.KeyModifiers(key)})
			}
		}
	}
	skipText := false
	for _, press := range presses {
		key, mods := press.key, press.mods
		if key == input.KeyC && (mods == input.ModifierControl|input.ModifierShift || mods == input.ModifierSuper) {
			if state.KeyPressed(key) {
				m.copySSHSelection()
			}
			return true
		}
		if key == input.KeyEscape && m.sshCopyMenu {
			m.closeSSHCopyMenu()
			continue
		}
		if mods == input.ModifierShift && !s.IsAltScreen() && (key == input.KeyPageUp || key == input.KeyPageDown) {
			m.closeSSHCopyMenu()
			lines := max(1, s.Height()-1)
			if key == input.KeyPageDown {
				lines = -lines
			}
			s.scroll(lines)
			continue
		}
		if key == input.KeyV && (mods == input.ModifierControl|input.ModifierShift || mods == input.ModifierSuper) {
			if state.KeyPressed(key) {
				m.pasteSSHClipboard()
			}
			return true
		}
		event := vt.KeyPressEvent{Code: sshKeys[key]}
		switch {
		case key >= input.KeyF1 && key <= input.KeyF12:
			event.Code = vt.KeyF1 + rune(key-input.KeyF1)
		case mods&input.ModifierControl != 0 && key >= input.KeySpace && key <= input.KeyRightBracket:
			event.Mod, event.Code = vt.ModCtrl, rune(key)
			if key >= input.KeyA && key <= input.KeyZ {
				event.Code = 'a' + rune(key-input.KeyA)
			}
		}
		if event.Code != 0 {
			m.closeSSHCopyMenu()
			s.clearSelection()
			s.offset, s.repaint = 0, true
			s.sendKey(event)
			if event.Mod == vt.ModCtrl {
				skipText = true
			}
		}
	}
	if skipText {
		return true
	}
	for _, edit := range state.TextEdits() {
		if edit.DuringComposition {
			continue
		}
		m.closeSSHCopyMenu()
		s.clearSelection()
		s.offset, s.repaint = 0, true
		switch edit.Command {
		case input.TextCommandEnter:
			s.SendKey(vt.KeyPressEvent{Code: vt.KeyEnter})
		case input.TextCommandBackspace:
			s.SendKey(vt.KeyPressEvent{Code: vt.KeyBackspace})
		default:
			s.SendText(strings.ReplaceAll(edit.Text, "\n", "\r"))
		}
	}
	return true
}
