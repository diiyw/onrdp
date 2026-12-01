package rdpclient

import (
	"encoding/binary"
	"fmt"
)

// X11 keysyms indexed by the PC set-1 scancodes used by the desktop input.
var vncKeysyms = [...]uint32{
	0x01: 0xff1b, // Escape
	0x02: '1', '2', '3', '4', '5', '6', '7', '8', '9', '0', '-', '=',
	0x0e: 0xff08, 0xff09, // BackSpace, Tab
	0x10: 'q', 'w', 'e', 'r', 't', 'y', 'u', 'i', 'o', 'p', '[', ']',
	0x1c: 0xff0d, 0xffe3, // Return, Control_L
	0x1e: 'a', 's', 'd', 'f', 'g', 'h', 'j', 'k', 'l', ';', '\'', '`',
	0x2a: 0xffe1, '\\', // Shift_L
	0x2c: 'z', 'x', 'c', 'v', 'b', 'n', 'm', ',', '.', '/',
	0x36: 0xffe2, 0xffaa, 0xffe9, ' ', 0xffe5, // Shift_R, KP_Multiply, Alt_L, space, Caps_Lock
	0x3b: 0xffbe, 0xffbf, 0xffc0, 0xffc1, 0xffc2, 0xffc3, 0xffc4, 0xffc5, 0xffc6, 0xffc7, // F1–F10
	0x45: 0xff7f, 0xff14, // Num_Lock, Scroll_Lock
	0x47: 0xffb7, 0xffb8, 0xffb9, 0xffad, // KP_7 through KP_9, KP_Subtract
	0x4b: 0xffb4, 0xffb5, 0xffb6, 0xffab, // KP_4 through KP_6, KP_Add
	0x4f: 0xffb1, 0xffb2, 0xffb3, 0xffb0, 0xffae, // KP_1 through KP_3, KP_0, KP_Decimal
	0x57: 0xffc8, 0xffc9, // F11, F12
}

var vncExtendedKeysyms = [...]uint32{
	0x1c: 0xff8d, 0xffe4, // KP_Enter, Control_R
	0x35: 0xffaf, 0x37: 0xff61, 0xffea, // KP_Divide, Print, Alt_R
	0x47: 0xff50, 0xff52, 0xff55, // Home, Up, Page_Up
	0x4b: 0xff51, 0x4d: 0xff53, // Left, Right
	0x4f: 0xff57, 0xff54, 0xff56, 0xff63, 0xffff, // End, Down, Page_Down, Insert, Delete
	0x5b: 0xffeb, 0xffec, 0xff67, // Super_L, Super_R, Menu
}

var vncShiftedKeysyms = [...]uint32{
	0x02: '!', '@', '#', '$', '%', '^', '&', '*', '(', ')', '_', '+',
	0x1a: '{', '}',
	0x27: ':', '"', '~',
	0x2b: '|',
	0x33: '<', '>', '?',
}

func (c *vncConnection) keysym(code uint16, extended bool) uint32 {
	if extended {
		if int(code) < len(vncExtendedKeysyms) {
			return vncExtendedKeysyms[code]
		}
		return 0
	}
	if int(code) >= len(vncKeysyms) {
		return 0
	}
	sym := vncKeysyms[code]
	shift := c.keys[Key{Scancode: 0x2a}] != 0 || c.keys[Key{Scancode: 0x36}] != 0
	if sym >= 'a' && sym <= 'z' {
		if shift != c.capsLock {
			sym -= 'a' - 'A'
		}
	} else if shift && int(code) < len(vncShiftedKeysyms) && vncShiftedKeysyms[code] != 0 {
		sym = vncShiftedKeysyms[code]
	}
	return sym
}

func (s *vncSession) SendKey(key Key, down, _ bool) error {
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	c := s.active
	if c == nil {
		return nil
	}
	sym := c.keys[key]
	switch {
	case down && sym == 0:
		sym = c.keysym(key.Scancode, key.Extended)
		if sym == 0 {
			return nil
		}
		c.keys[key] = sym
		if sym == 0xffe5 { // Caps_Lock
			c.capsLock = !c.capsLock
		}
	case !down:
		delete(c.keys, key)
	}
	if sym != 0 {
		c.enqueue(appendVNCKey(nil, sym, down))
	}
	return nil
}

func appendVNCKey(message []byte, sym uint32, down bool) []byte {
	var pressed byte
	if down {
		pressed = 1
	}
	return binary.BigEndian.AppendUint32(append(message, 4, pressed, 0, 0), sym)
}

func (s *vncSession) SendText(text string) {
	var message []byte
	for _, r := range text {
		var sym uint32
		switch {
		case r == '\n':
			sym = 0xff0d // Return
		case r == '\t':
			sym = 0xff09 // Tab
		case r < ' ' || (r >= 0x7f && r < 0xa0):
			continue
		case r <= 0xff:
			sym = uint32(r)
		default:
			sym = 0x01000000 | uint32(r)
		}
		message = appendVNCKey(message, sym, true)
		message = appendVNCKey(message, sym, false)
	}
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	if s.active != nil && len(message) > 0 {
		s.active.enqueue(message)
	}
}

func (s *vncSession) SendMouse(x, y int, flags uint16) error {
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	c := s.active
	if c == nil {
		return nil
	}
	switch flags &^ pduDown {
	case pduButton1:
		c.buttons = setVNCButton(c.buttons, 1, flags&pduDown != 0)
	case pduButton2: // Right
		c.buttons = setVNCButton(c.buttons, 4, flags&pduDown != 0)
	case pduButton3: // Middle
		c.buttons = setVNCButton(c.buttons, 2, flags&pduDown != 0)
	}
	c.enqueue(appendVNCPointer(nil, c.buttons, x, y))
	return nil
}

func setVNCButton(mask, bit byte, down bool) byte {
	if down {
		return mask | bit
	}
	return mask &^ bit
}

func appendVNCPointer(message []byte, buttons byte, x, y int) []byte {
	message = binary.BigEndian.AppendUint16(append(message, 5, buttons), uint16(x))
	return binary.BigEndian.AppendUint16(message, uint16(y))
}

func (s *vncSession) SendMouseWheel(x, y, notches int, horizontal bool) error {
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	c := s.active
	if c == nil {
		return nil
	}
	button := byte(1 << 3) // Up
	steps := clamp(notches, -64, 64)
	if horizontal {
		button = 1 << 6 // Right
		if steps < 0 {
			button = 1 << 5 // Left
		}
	} else if steps < 0 {
		button = 1 << 4 // Down
	}
	var message []byte
	for range max(steps, -steps) {
		message = appendVNCPointer(message, c.buttons|button, x, y)
		message = appendVNCPointer(message, c.buttons, x, y)
	}
	if len(message) != 0 {
		c.enqueue(message)
	}
	return nil
}

func (s *vncSession) SetClipboard(text string) error {
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	c := s.active
	if c == nil || !c.clipboard {
		return nil
	}
	if len(text) > maxVNCText {
		return fmt.Errorf("VNC: clipboard text exceeds 1 MiB")
	}
	message := make([]byte, 8, 8+len(text))
	message[0] = 6 // ClientCutText
	for _, r := range text {
		switch {
		case r == '\r':
			continue
		case r <= 0xff:
			message = append(message, byte(r))
		default:
			message = append(message, '?')
		}
	}
	binary.BigEndian.PutUint32(message[4:8], uint32(len(message)-8))
	c.enqueue(message)
	return nil
}
