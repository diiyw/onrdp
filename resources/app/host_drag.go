package app

import (
	"fmt"
	"strings"

	"github.com/onix-engine/onix/input"
	"github.com/onix-engine/onix/module"
	"github.com/onix-engine/onix/scene"

	"onrdp/internal/store"
)

type hostDrag struct {
	source      module.HTMLNode
	target      module.HTMLNode
	id, group   string
	name, icon  string
	suppressTap string
	x, y        float32
	active      bool
}

func (m *Mod) hostDragPointer(c *module.Context, event module.Input) bool {
	pointer := event.Event
	if pointer.Device != input.PointerDeviceMouse {
		return false
	}
	drag := &m.hostDrag
	switch pointer.Kind {
	case scene.InputEventPress:
		if pointer.Button != input.MouseLeft {
			return false
		}
		m.cancelHostDrag()
		drag.suppressTap = ""
		id, ok := strings.CutPrefix(event.HTMLID, "connect:")
		if !ok || m.page != "hosts" || m.relayBrowser.visible || m.sidebarCollapsed || m.confirm != "" || m.groupEdit != nil {
			return false
		}
		host, ok := m.findHost(id)
		if ok {
			drag.source, _ = m.root.FindByID(event.HTMLID)
			drag.id, drag.group, drag.x, drag.y = id, host.Group, pointer.X, pointer.Y
			drag.name, drag.icon = host.Name, "desktop"
			if host.Protocol == store.Android {
				drag.icon = "device-mobile"
			}
		}
	case scene.InputEventMove, scene.InputEventRelease:
		if drag.id == "" || pointer.Button != input.MouseLeft {
			return false
		}
		const dragDistance = 5
		dx, dy := pointer.X-drag.x, pointer.Y-drag.y
		if !drag.active && dx*dx+dy*dy < dragDistance*dragDistance {
			if pointer.Kind == scene.InputEventRelease {
				m.cancelHostDrag()
			}
			return false
		}
		if !drag.active {
			drag.active = true
			m.node("shell").SetAttribute("data-host-dragging", "true")
			drag.source.SetAttribute("data-dragging", "true")
			m.hide("ungroup-drop", drag.group == "")
			m.lastRowClick = rowClick{}
			m.text("host-drag-name", drag.name)
			setThemedIcon(m.root, "host-drag-device", drag.icon)
			m.hide("host-drag-preview", false)
		}
		group, target, allowed := m.hostDropTarget(c, pointer.X, pointer.Y)
		if pointer.Kind == scene.InputEventRelease {
			id := drag.id
			m.cancelHostDrag()
			if allowed {
				changed, err := m.vault.MoveHostToGroup(id, group)
				m.toast(err)
				if changed {
					m.selectLibraryHost(id)
					delete(m.collapsedGroups, group)
					delete(m.collapsedSearchGroups, group)
					m.listDirty = true
				}
			}
		} else {
			const previewOffset = 12
			m.node("host-drag-preview").SetAttribute("style", fmt.Sprintf("left:%.2fpx;top:%.2fpx", pointer.X+previewOffset, pointer.Y+previewOffset))
			if target != drag.target {
				drag.target.RemoveAttribute("data-drop-target")
				target.SetAttribute("data-drop-target", "true")
				drag.target = target
			}
			m.dirty = true
		}
		return true
	case scene.InputEventCancel:
		m.cancelHostDrag()
	case scene.InputEventTap:
		if drag.suppressTap != "" && event.HTMLID == drag.suppressTap {
			drag.suppressTap = ""
			return true
		}
	}
	return false
}

func (m *Mod) cancelHostDrag() {
	drag := &m.hostDrag
	suppressTap := drag.suppressTap
	if drag.active {
		m.node("shell").RemoveAttribute("data-host-dragging")
		drag.source.RemoveAttribute("data-dragging")
		drag.target.RemoveAttribute("data-drop-target")
		m.hide("ungroup-drop", true)
		m.hide("host-drag-preview", true)
		suppressTap = "connect:" + drag.id
		m.dirty = true
	}
	*drag = hostDrag{suppressTap: suppressTap}
}

func (m *Mod) hostDropTarget(c *module.Context, x, y float32) (string, module.HTMLNode, bool) {
	ungroup := m.node("ungroup-drop")
	if bounds, ok := ungroup.Bounds(); ok && containsPoint(bounds, x, y) {
		return "", ungroup, m.hostDrag.group != ""
	}
	viewport, _ := m.node("library-scroll").Bounds()
	if !containsPoint(viewport, x, y) {
		return "", module.HTMLNode{}, false
	}
	content := c.Content()
	list, _ := content.HTMLNode(content.Root(), "library-scroll")
	if area, ok := list.ScrollContainer(); ok {
		if scroll, ok := content.Get[scene.UIScroll](area); ok {
			y -= scroll.Position[1]
		}
	}
	for name, row := range m.groupRows {
		if bounds, ok := row.Bounds(); ok && containsPoint(bounds, x, y) {
			if name == m.hostDrag.group {
				return "", module.HTMLNode{}, false
			}
			return name, row, true
		}
	}
	if m.hostDrag.group != "" {
		return "", ungroup, true
	}
	return "", module.HTMLNode{}, false
}
