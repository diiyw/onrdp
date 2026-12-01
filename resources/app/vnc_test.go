package app

import (
	"testing"

	"github.com/onix-engine/onix/module"
	"onrdp/internal/platform"
	"onrdp/internal/rdpclient"
	"onrdp/internal/store"
)

func TestVNCEditorAndSessionWindow(t *testing.T) {
	var session *platform.DesktopWindow
	window := &platform.DesktopWindow{OpenSession: func(w *platform.DesktopWindow) { session = w }}
	host := &module.Host{}
	defer window.Bind(host)()
	c, m, _, _ := mountRuntimeWithVault(t, 1024, 700, host, t.TempDir())
	m.click(c, "add-host")
	m.input("field-password", "rdp-only")
	m.click(c, "protocol-vnc")
	if m.fields["vnc-port"] != "5900" || m.fields["vnc-password"] != "" {
		t.Fatal("VNC should start with its default port and a blank password")
	}
	for _, id := range []string{"rdp-credentials", "rdp-port", "rdp-size-fields", "quality-help", "quality-custom"} {
		if _, hidden := attribute(c, id, "hidden"); !hidden {
			t.Fatalf("%s is visible for VNC", id)
		}
	}
	for _, id := range []string{"desktop-quality", "vnc-quality-help"} {
		if _, hidden := attribute(c, id, "hidden"); hidden {
			t.Fatalf("%s is hidden for VNC", id)
		}
	}
	if active, _ := attribute(c, "quality-high", "aria-pressed"); active != "true" {
		t.Fatal("VNC should default to high quality")
	}
	m.click(c, "quality-balanced")
	m.input("field-name", "VNC workstation")
	m.input("field-address", "[::1]")
	m.input("field-vnc-port", "65536")
	m.click(c, "edit-save")
	if m.page != "edit" || len(m.vault.Snapshot().Hosts) != 0 {
		t.Fatal("invalid port was saved")
	}
	m.input("field-vnc-port", "5900")
	m.click(c, "edit-save")
	hosts := m.vault.Snapshot().Hosts
	if len(hosts) != 1 {
		t.Fatal("VNC host was not saved")
	}
	record := hosts[0]
	if record.Protocol != store.VNC || record.Endpoint() != "[::1]:5900" || record.Password != "" || !record.Clipboard || record.Quality != string(rdpclient.QualityBalanced) {
		t.Fatal("saved VNC settings did not match the form")
	}

	m.click(c, "edit:"+record.ID)
	if active, _ := attribute(c, "quality-balanced", "aria-pressed"); active != "true" {
		t.Fatal("saved VNC quality should be selected when reopening the editor")
	}
	m.input("field-vnc-password", "vnc-only")
	m.click(c, "edit-save")
	record, _ = m.findHost(record.ID)
	if record.Password != "vnc-only" || m.fields["vnc-password"] != "" {
		t.Fatal("VNC password did not reach the vault or remained in the form")
	}
	m.click(c, "connect:"+record.ID)
	if session == nil || session.Host.Protocol != store.VNC || session.Host.Password != "" || session.Host.Quality != record.Quality {
		t.Fatal("VNC session window did not receive its protocol and quality with credentials cleared")
	}
}
