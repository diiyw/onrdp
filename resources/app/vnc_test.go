package app

import (
	"testing"

	"github.com/onix-engine/onix/module"
	"onrdp/internal/platform"
	"onrdp/internal/rdpclient"
	"onrdp/internal/store"
)

func TestVNCEditorAndTab(t *testing.T) {
	window := &platform.DesktopWindow{}
	host := &module.Host{}
	defer window.Bind(host)()
	c, m, _, _ := mountRuntimeWithVault(t, 1024, 700, host, t.TempDir())
	m.click(c, "add-host")
	m.input("field-password", "rdp-only")
	m.click(c, "protocol-vnc")
	if m.fields["vnc-port"] != "5900" || m.fields["vnc-password"] != "" {
		t.Fatal("VNC should start with its default port and a blank password")
	}
	for _, id := range []string{"rdp-credentials", "rdp-port", "rdp-size-fields", "rdp-graphics", "rdp-effects", "quality-help", "quality-custom"} {
		if _, hidden := attribute(c, id, "hidden"); !hidden {
			t.Fatalf("%s is visible for VNC", id)
		}
	}
	for _, id := range []string{"desktop-quality", "vnc-quality-help", "vnc-encoding", "vnc-updates"} {
		if _, hidden := attribute(c, id, "hidden"); hidden {
			t.Fatalf("%s is hidden for VNC", id)
		}
	}
	if active, _ := attribute(c, "quality-high", "aria-pressed"); active != "true" {
		t.Fatal("VNC should default to high quality")
	}
	m.click(c, "quality-balanced")
	m.click(c, "vnc-encoding-raw")
	m.input("field-name", "VNC workstation")
	m.input("field-address", "[::1]")
	m.input("field-vnc-port", "65536")
	m.click(c, "edit-save")
	if m.page != "edit" || len(m.vault.Snapshot().Hosts) != 0 {
		t.Fatal("invalid port was saved")
	}
	m.input("field-vnc-port", "5900")
	m.input("field-vnc-update-rate", "121")
	m.click(c, "edit-save")
	if m.page != "edit" || len(m.vault.Snapshot().Hosts) != 0 {
		t.Fatal("invalid VNC update rate was saved")
	}
	m.input("field-vnc-update-rate", "30")
	m.click(c, "edit-save")
	hosts := m.vault.Snapshot().Hosts
	if len(hosts) != 1 {
		t.Fatal("VNC host was not saved")
	}
	record := hosts[0]
	if record.Protocol != store.VNC || record.Endpoint() != "[::1]:5900" || record.Password != "" || !record.Clipboard || record.Quality != string(rdpclient.QualityBalanced) {
		t.Fatal("saved VNC settings did not match the form")
	}
	if !record.VNCPreferRaw || record.VNCUpdateRate != 30 {
		t.Fatal("VNC encoding and update rate were not saved")
	}

	m.click(c, "edit:"+record.ID)
	if active, _ := attribute(c, "quality-balanced", "aria-pressed"); active != "true" {
		t.Fatal("saved VNC quality should be selected when reopening the editor")
	}
	if active, _ := attribute(c, "vnc-encoding-raw", "aria-pressed"); active != "true" || m.fields["vnc-update-rate"] != "30" {
		t.Fatal("reopening host did not restore VNC encoding and update rate")
	}
	m.input("field-vnc-password", "vnc-only")
	m.click(c, "edit-save")
	record, _ = m.findHost(record.ID)
	if record.Password != "vnc-only" || m.fields["vnc-password"] != "" {
		t.Fatal("VNC password did not reach the vault or remained in the form")
	}
	m.click(c, "connect:"+record.ID)
	if len(m.tabs) != 1 || m.page != "rdp" || m.selected != record.ID || m.sessionQuality != rdpclient.QualityBalanced {
		t.Fatal("incorrect VNC tab or quality")
	}
	client := &clipboardConfigClient{remoteClient: m.client}
	m.client = client
	m.connect(record)
	if !client.config.VNCPreferRaw || client.config.VNCUpdateRate != 30 {
		t.Fatal("connection did not receive the saved VNC encoding and update rate")
	}
}
