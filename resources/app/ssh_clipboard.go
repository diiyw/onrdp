package app

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
	"golang.design/x/clipboard"

	"onrdp/internal/rdpclient"
)

const (
	sshPasteMode           = ansi.DECMode(5522)
	sshClipboardChunk      = 4096
	sshPasteLifetime       = 10 * time.Second
	sshPasteImageMax       = 64 << 20
	sshClipboardRequestMax = 16 << 10
)

type sshClipboard struct {
	enabled  bool
	allowed  func() bool
	pending  *sshClipboardSnapshot
	cancel   context.CancelFunc
	offer    *sshClipboardSnapshot
	timer    *time.Timer
	password string
	expires  time.Time
}

type sshClipboardSnapshot struct {
	text  []byte
	image []byte
}

func (snapshot *sshClipboardSnapshot) listing() []byte {
	if snapshot == nil {
		return nil
	}
	var formats []string
	if snapshot.text != nil {
		formats = append(formats, "text/plain")
	}
	if len(snapshot.image) > 0 {
		formats = append(formats, "image/png")
	}
	return []byte(strings.Join(formats, " "))
}

type sshClipboardItem struct {
	mime string
	data []byte
}

type sshClipboardReply struct {
	id       string
	metadata string
	items    []sshClipboardItem
}

func (s *sshTerminal) installClipboardHandlers(allowed func() bool) {
	s.clipboard.allowed = allowed
	s.SetCallbacks(vt.Callbacks{
		EnableMode: func(mode ansi.Mode) {
			if mode == sshPasteMode {
				s.clipboard.enabled = true
			}
		},
		DisableMode: func(mode ansi.Mode) {
			if mode == sshPasteMode {
				s.resetClipboardMode()
			}
		},
	})
	s.RegisterEscHandler('c', func() bool {
		s.resetClipboardMode()
		return false
	})
	s.RegisterCsiHandler(ansi.Command(0, '!', 'p'), func(ansi.Params) bool {
		s.resetClipboardMode()
		return false
	})
	s.RegisterCsiHandler(ansi.Command('?', '$', 'p'), func(params ansi.Params) bool {
		mode, _, _ := params.Param(0, 0)
		if mode != int(sshPasteMode) {
			return false
		}
		setting := ansi.ModeReset
		if s.clipboard.enabled {
			setting = ansi.ModeSet
		}
		s.queueInput(sshInput{data: []byte(ansi.ReportMode(sshPasteMode, setting))})
		return true
	})
	s.RegisterOscHandler(5522, s.handleClipboardRequest)
}

func (s *sshTerminal) resetClipboardMode() {
	s.clipboard.enabled = false
	s.clearClipboardPaste()
}

func (s *sshTerminal) clearClipboardPaste() {
	if s.clipboard.cancel != nil {
		s.clipboard.cancel()
		s.clipboard.cancel = nil
	}
	s.clipboard.pending = nil
	if s.clipboard.timer != nil {
		s.clipboard.timer.Stop()
		s.clipboard.timer = nil
	}
	s.clipboard.offer = nil
	s.clipboard.password = ""
	s.clipboard.expires = time.Time{}
}

func (m *Mod) pasteSSHClipboard() {
	m.closeSSHCopyMenu()
	s := m.ssh
	if s == nil || m.status.State != rdpclient.StateConnected || m.confirm != "" ||
		m.picker != nil || !m.vault.Settings().Clipboard || m.host == nil {
		return
	}
	var text string
	var hasText bool
	if m.host.Context != nil {
		text, hasText = m.host.Context.ClipboardText()
	}
	if !s.clipboard.enabled && !hasText {
		return
	}
	s.clearSelection()
	s.offset, s.repaint = 0, true
	if !s.clipboard.enabled {
		s.Paste(strings.ReplaceAll(text, "\x1b", ""))
		return
	}

	s.clearClipboardPaste()
	ctx, cancel := context.WithTimeout(s.ctx, time.Second)
	snapshot := &sshClipboardSnapshot{}
	if hasText {
		snapshot.text = []byte(text)
	}
	s.clipboard.pending, s.clipboard.cancel = snapshot, cancel
	go func() {
		defer cancel()
		if clipboard.Init() == nil {
			// Onix provides text on its window thread. The native clipboard
			// backend also covers text when the window has no text reader.
			if snapshot.text == nil {
				snapshot.text, _ = clipboard.Read(ctx, clipboard.FmtText)
			}
			if data, err := clipboard.Read(ctx, clipboard.FmtImage); err == nil && len(data) <= sshPasteImageMax {
				snapshot.image = data
			}
		}
		s.post(sshEvent{paste: snapshot})
	}()
}

func (s *sshTerminal) offerClipboardPaste(snapshot *sshClipboardSnapshot) {
	if snapshot != s.clipboard.pending {
		return
	}
	s.clearClipboardPaste()
	if !s.clipboard.enabled || !s.clipboard.allowed() {
		return
	}
	listing := snapshot.listing()
	if len(listing) == 0 {
		return
	}
	s.clipboard.offer = snapshot
	s.clipboard.password = base64.StdEncoding.EncodeToString([]byte(rand.Text()))
	s.clipboard.expires = time.Now().Add(sshPasteLifetime)
	s.clipboard.timer = time.AfterFunc(sshPasteLifetime, func() {
		s.post(sshEvent{expirePaste: snapshot})
	})
	s.queueInput(sshInput{clipboard: &sshClipboardReply{
		metadata: ":pw=" + s.clipboard.password,
		items:    []sshClipboardItem{{mime: ".", data: listing}},
	}})
}

func (s *sshTerminal) handleClipboardRequest(data []byte) bool {
	// Only the formats saved by an explicit paste action can leave the window.
	if len(data) > sshClipboardRequestMax {
		return true
	}
	requestBody, valid := strings.CutPrefix(string(data), "5522;")
	if !valid {
		return true
	}
	metadata, payload, _ := strings.Cut(requestBody, ";")
	var kind, password, name, location, id string
	for field := range strings.SplitSeq(metadata, ":") {
		key, value, _ := strings.Cut(field, "=")
		switch key {
		case "type":
			kind = value
		case "pw":
			password = value
		case "name":
			name = value
		case "loc":
			location = value
		case "id":
			id = strings.Map(sshClipboardIDRune, value)
		}
	}
	if kind == "write" {
		s.queueInput(sshInput{data: []byte(sshClipboardPacket("write", "EPERM", id, ""))})
		return true
	}
	if kind != "read" {
		return true
	}
	request, valid := decodeSSHClipboardField(payload)
	if !valid || len(request) == 0 {
		return true
	}
	if location != "" && location != "clipboard" {
		s.queueInput(sshInput{data: []byte(sshClipboardPacket("read", "ENOSYS", id, ""))})
		return true
	}
	if string(request) == "." {
		reply := &sshClipboardReply{id: id, items: []sshClipboardItem{{mime: "."}}}
		if s.clipboard.allowed() && time.Now().Before(s.clipboard.expires) {
			reply.items[0].data = s.clipboard.offer.listing()
		}
		s.queueInput(sshInput{clipboard: reply})
		return true
	}
	label, valid := decodeSSHClipboardField(name)
	if !s.clipboard.enabled || !s.clipboard.allowed() || !time.Now().Before(s.clipboard.expires) ||
		password == "" || password != s.clipboard.password || !valid || !utf8.Valid(label) || strings.TrimSpace(string(label)) == "" {
		s.queueInput(sshInput{data: []byte(sshClipboardPacket("read", "EPERM", id, ""))})
		return true
	}

	offer := s.clipboard.offer
	s.clearClipboardPaste()
	reply := &sshClipboardReply{id: id}
	var sentText, sentImage bool
	for _, mime := range strings.Fields(string(request)) {
		switch mime {
		case "text/plain":
			if offer.text != nil && !sentText {
				reply.items = append(reply.items, sshClipboardItem{mime: mime, data: offer.text})
				sentText = true
			}
		case "image/png":
			if len(offer.image) > 0 && !sentImage {
				reply.items = append(reply.items, sshClipboardItem{mime: mime, data: offer.image})
				sentImage = true
			}
		}
	}
	s.queueInput(sshInput{clipboard: reply})
	return true
}

func decodeSSHClipboardField(encoded string) ([]byte, bool) {
	if strings.ContainsAny(encoded, "\r\n") {
		return nil, false
	}
	data, err := base64.StdEncoding.Strict().DecodeString(encoded)
	return data, err == nil
}

func sshClipboardIDRune(r rune) rune {
	if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_+.", r) {
		return r
	}
	return -1
}

func sshClipboardPacket(kind, status, id, metadata string) string {
	if id != "" {
		metadata = ":id=" + id + metadata
	}
	return "\x1b]5522;type=" + kind + ":status=" + status + metadata + "\x1b\\"
}

func (reply *sshClipboardReply) send(send func([]byte) bool) bool {
	if !send([]byte(sshClipboardPacket("read", "OK", reply.id, reply.metadata))) {
		return false
	}
	for _, item := range reply.items {
		prefix := reply.metadata + ":mime=" + base64.StdEncoding.EncodeToString([]byte(item.mime)) + ";"
		data := item.data
		for {
			n := min(sshClipboardChunk, len(data))
			payload := base64.StdEncoding.EncodeToString(data[:n])
			if !send([]byte(sshClipboardPacket("read", "DATA", reply.id, prefix+payload))) {
				return false
			}
			data = data[n:]
			if len(data) == 0 {
				break
			}
		}
	}
	return send([]byte(sshClipboardPacket("read", "DONE", reply.id, reply.metadata)))
}
