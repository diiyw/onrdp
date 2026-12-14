package scrcpy

import (
	"image"
	"testing"
)

func TestFocusRect(t *testing.T) {
	for _, tc := range []struct {
		line string
		want image.Rectangle
	}{
		{"900 1600 120 1340 121 1380", image.Rect(60, 670, 61, 690)},
		{"900 1600 30 1210 860 1490", image.Rect(15, 605, 430, 745)},
		{"900 1600 899 1599 900 1600", image.Rect(449, 799, 450, 800)},
		{"1600 900 15 80 35 91", image.Rectangle{}},
		{"900 1600 0 0 0 0", image.Rectangle{}},
		{"900 1600 -1 42 40 180", image.Rectangle{}},
		{"900 1600 80 42 70 180", image.Rectangle{}},
		{"900 1600 40 42 901 100", image.Rectangle{}},
		{"Error: automation unavailable", image.Rectangle{}},
	} {
		if got := focusRect(tc.line, 450, 800); got != tc.want {
			t.Errorf("focusRect(%q) = %v, want %v", tc.line, got, tc.want)
		}
	}
}
