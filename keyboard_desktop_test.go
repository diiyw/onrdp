//go:build !android && !ios && !onix_drm

package main

import (
	"testing"

	"github.com/onix-engine/onix/input"
	"onrdp/internal/rdpclient"
)

func TestWindowsSessionKeyScancodes(t *testing.T) {
	for _, test := range []struct {
		code input.KeyCode
		want rdpclient.Key
	}{
		{0xba, rdpclient.Key{Scancode: 0x27}},                 // ; :
		{0xbb, rdpclient.Key{Scancode: 0x0d}},                 // = +
		{0xbc, rdpclient.Key{Scancode: 0x33}},                 // , <
		{0xbd, rdpclient.Key{Scancode: 0x0c}},                 // - _
		{0xbe, rdpclient.Key{Scancode: 0x34}},                 // . >
		{0xbf, rdpclient.Key{Scancode: 0x35}},                 // / ?
		{0xc0, rdpclient.Key{Scancode: 0x29}},                 // ` ~
		{0xdb, rdpclient.Key{Scancode: 0x1a}},                 // [ {
		{0xdc, rdpclient.Key{Scancode: 0x2b}},                 // \ |
		{0xdd, rdpclient.Key{Scancode: 0x1b}},                 // ] }
		{0xde, rdpclient.Key{Scancode: 0x28}},                 // ' "
		{0x60, rdpclient.Key{Scancode: 0x52}},                 // Keypad 0
		{0x69, rdpclient.Key{Scancode: 0x49}},                 // Keypad 9
		{0x6e, rdpclient.Key{Scancode: 0x53}},                 // Keypad decimal
		{0x6f, rdpclient.Key{Scancode: 0x35, Extended: true}}, // Keypad divide
		{input.KeyA, rdpclient.Key{Scancode: 0x1e}},
		{input.KeyNum0, rdpclient.Key{Scancode: 0x0b}},
		{input.KeyLeftShift, rdpclient.Key{Scancode: 0x2a}},
	} {
		got, ok := rdpclient.Scancode(desktopSessionKey("windows", test.code))
		if !ok || got != test.want {
			t.Errorf("Windows key %#x forwards %+v, %t; want %+v", test.code, got, ok, test.want)
		}
	}
	// VK_NUMPAD0 and the canonical grave accent key share the same value.
	for _, goos := range []string{"linux", "darwin"} {
		if got := desktopSessionKey(goos, input.KeyGraveAccent); got != input.KeyGraveAccent {
			t.Errorf("%s grave accent mapped to %#x", goos, got)
		}
	}
}
