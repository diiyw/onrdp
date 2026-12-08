package app

import (
	"fmt"
	"strings"

	"github.com/onix-engine/onix/module"
	"github.com/onix-engine/onix/scene"
	htmlui "github.com/onix-engine/onix/ui/html"
)

const compactMenuWidth = 144

type popupPoint struct{ x, y float32 }

// Onix sends pointer taps before the corresponding HTML click, which carries no coordinates.
type popupTap struct {
	id string
	popupPoint
}

func (m *Mod) popupAnchor(c *module.Context, id string) popupPoint {
	if tap := m.popupTap; tap.id == id {
		return tap.popupPoint
	}
	button, _ := m.root.FindByID(id)
	bounds, _ := button.Bounds()
	point := popupPoint{bounds.X, bounds.Y + bounds.Height}
	if strings.HasPrefix(id, "close:") {
		content := c.Content()
		list, _ := content.HTMLNode(content.Root(), "tab-list")
		if area, ok := list.ScrollContainer(); ok {
			if scroll, ok := content.Get[scene.UIScroll](area); ok {
				point.x += scroll.Position[0]
			}
		}
	}
	return point
}

func menuHeight(rows int) float32 {
	return float32(rows*28 + 10) // Row height plus the menu padding and borders.
}

func (m *Mod) popupViewport() htmlui.Rect {
	shell, _ := m.node("shell").Bounds()
	if bar, ok := m.node("titlebar").Bounds(); ok {
		// The titlebar starts inside the shell's optional window frame.
		shell.Width -= 2 * (bar.X - shell.X)
		shell.Height -= 2 * (bar.Y - shell.Y)
		shell.X, shell.Y = bar.X, bar.Y
	}
	return shell
}

func (m *Mod) placePopup(id string, point popupPoint, width, height float32) {
	viewport := m.popupViewport()
	left := max(0, min(point.x-viewport.X, viewport.Width-width))
	top := max(0, min(point.y-viewport.Y, viewport.Height-height))
	m.node(id).SetAttribute("style", fmt.Sprintf("left:%gpx;top:%gpx;right:auto", left, top))
}
