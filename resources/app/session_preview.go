package app

import (
	"slices"
	"time"

	"github.com/onix-engine/onix/module"
	"onrdp/internal/platform"
	"onrdp/internal/rdpclient"
)

const (
	sessionPreviewPath = "session-preview-"
	previewInterval    = time.Second / 15
	previewMaxEdge     = 512
)

type sessionPreview struct {
	frameTexture
	lastRevision uint64
}

func (m *Mod) sessionFrame() platform.SessionFrame {
	if !m.frameReady || m.status.State != rdpclient.StateConnected {
		return platform.SessionFrame{}
	}
	return platform.SessionFrame{
		Pixels: m.frame.buffer, Width: m.frame.width, Height: m.frame.height, Revision: m.frame.revision,
	}
}

func (m *Mod) updateSessionPreviews(c *module.Context) {
	now := time.Now()
	if now.Before(m.nextPreview) {
		return
	}
	if m.sessionLauncher() {
		if len(m.sessionWindows) == 0 {
			return
		}
		for _, session := range m.sessionWindows {
			var frame platform.SessionFrame
			if session.ReadFrame != nil && !session.Closing {
				// The Windows loop skips minimized windows. Pull pending pixels
				// with their window's render device active, then restore ours.
				refresh := session.Minimized != nil && session.Minimized()
				frame = session.ReadFrame(refresh)
				if refresh {
					m.host.Context.ActivateRender()
				}
			}
			if session.State != rdpclient.StateConnected {
				frame = platform.SessionFrame{}
			}
			m.updateSessionPreview(session.ID, frame)
		}
	} else if m.connected && m.client != nil {
		m.updateSessionFrame(c)
		m.updateSessionPreview(m.selected, m.sessionFrame())
	} else {
		return
	}
	m.nextPreview = now.Add(previewInterval)
	if m.host != nil && m.host.WakeAt != nil {
		m.host.WakeAt(m.nextPreview)
	}
}

func (m *Mod) pruneSessionPreviews() {
	for id, preview := range m.frame.previews {
		keep := m.connected && id == m.selected
		if m.sessionLauncher() {
			keep = slices.ContainsFunc(m.sessionWindows, func(session *platform.DesktopWindow) bool {
				return session.ID == id && session.State == rdpclient.StateConnected && !session.Closing
			})
		}
		if !keep {
			preview.Dispose()
			delete(m.frame.previews, id)
		}
	}
}

func (m *Mod) updateSessionPreview(id string, frame platform.SessionFrame) {
	if len(frame.Pixels) == 0 {
		m.clearSessionPreview(id)
		return
	}
	preview := m.frame.previews[id]
	if preview == nil {
		preview = &sessionPreview{frameTexture: frameTexture{version: frame.Revision - 1}}
		if m.frame.previews == nil {
			m.frame.previews = make(map[string]*sessionPreview)
		}
		m.frame.previews[id] = preview
	}
	if preview.lastRevision == frame.Revision {
		return
	}
	preview.lastRevision = frame.Revision
	if preview.update(frame) {
		m.refreshPreviewImage(id)
	}
	if m.host != nil && m.host.RequestRender != nil {
		m.host.RequestRender()
	}
}

func (p *sessionPreview) update(frame platform.SessionFrame) bool {
	width, height := frame.Width, frame.Height
	if edge := max(width, height); edge > previewMaxEdge {
		width, height = max(1, width*previewMaxEdge/edge), max(1, height*previewMaxEdge/edge)
	}
	if width == frame.Width && height == frame.Height {
		region := rdpclient.Region{Width: width, Height: height, Pixels: frame.Pixels}
		return p.Apply([]rdpclient.Region{region}, width, height, 0)
	}

	// Write into the thumbnail's CPU shadow and upload the same pixels.
	resized := p.Apply(nil, width, height, 0)
	for y := range height {
		row := (y * frame.Height / height) * frame.Width * 4
		for x := range width {
			from := row + (x*frame.Width/width)*4
			to := (y*width + x) * 4
			copy(p.buffer[to:to+4], frame.Pixels[from:from+4])
		}
	}
	region := rdpclient.Region{Width: width, Height: height, Pixels: p.buffer}
	p.Apply([]rdpclient.Region{region}, width, height, 0)
	return resized
}

func (m *Mod) clearSessionPreview(id string) {
	if preview := m.frame.previews[id]; preview != nil {
		preview.Dispose()
		delete(m.frame.previews, id)
		m.refreshPreviewImage(id)
	}
}

func (m *Mod) refreshPreviewImage(id string) {
	if image, ok := m.root.FindByID("preview:" + id); ok {
		m.setPreviewImage(image, id)
	}
}

func (m *Mod) setPreviewImage(image module.HTMLNode, id string) {
	preview := m.frame.previews[id]
	if preview != nil {
		image.SetAttribute("src", preview.source(sessionPreviewPath+id))
	} else {
		image.RemoveAttribute("src")
	}
	image.SetHidden(preview == nil)
}
