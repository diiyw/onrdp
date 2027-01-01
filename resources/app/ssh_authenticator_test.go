package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
	"github.com/onix-engine/onix/module"
	"github.com/onix-engine/onix/scene"
	htmlui "github.com/onix-engine/onix/ui/html"
	"github.com/zalando/go-keyring"

	"onrdp/internal/authenticator"
	"onrdp/internal/platform"
	"onrdp/internal/rdpclient"
	"onrdp/internal/store"
)

func TestSSHAuthenticatorFromTransferQR(t *testing.T) {
	t.Run("version 1", func(t *testing.T) { testSSHAuthenticatorTransfer(t, false, 1) })
	t.Run("version 2", func(t *testing.T) { testSSHAuthenticatorTransfer(t, false, 2) })
}

func TestSSHAuthenticatorFromTransferLink(t *testing.T) {
	testSSHAuthenticatorTransfer(t, true, 2)
}

func TestChooseSavedSSHCredentials(t *testing.T) {
	keyring.MockInit()
	host := &module.Host{}
	window := &platform.DesktopWindow{}
	defer window.Bind(host)()
	c, m, runtime, world := mountRuntimeWorldSizeWithHost(t, 1024, 700, host)
	event := func(kind htmlui.EventKind, id, value string) {
		t.Helper()
		if err := runtime.HandleHTMLEvent(htmlui.Event{Entity: c.Content().Root(), ID: id, Kind: kind, Value: value}); err != nil {
			t.Fatal(err)
		}
	}
	m.edit(c, "")
	event(htmlui.EventClick, "protocol-ssh", "")
	if err := c.Content().SyncHTML(); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"ssh-key", "ssh-authenticator"} {
		field, fieldVisible := m.node("field-" + id).Bounds()
		button, buttonVisible := m.node(id + "-choose").Bounds()
		if !fieldVisible || !buttonVisible || field.X+field.Width > button.X || field.Y != button.Y {
			t.Fatalf("%s should sit next to its picker: input %+v, button %+v", id, field, button)
		}
	}
	event(htmlui.EventClick, "ssh-authenticator-choose", "")
	if _, hidden := attribute(c, "ssh-authenticator-empty", "hidden"); hidden {
		t.Fatal("the OTP picker should show its empty state before any imports")
	}
	event(htmlui.EventClick, "ssh-authenticator-choose", "")

	keyPath := filepath.Join(t.TempDir(), "remembered SSH key")
	source := store.Host{
		ID: store.NewID(), Name: "Build server", Protocol: store.SSH,
		Address: "build.example", Port: 22, User: "tester", SSHKeyPath: keyPath,
	}
	token, err := authenticator.Parse(transferLink(2))
	if err != nil {
		t.Fatal(err)
	}
	defer clear(token.Secret)
	if err := m.vault.SaveHostWithSSHAuthenticator(source, &token); err != nil {
		t.Fatal(err)
	}
	source, _ = m.findHost(source.ID)

	event(htmlui.EventInput, "field-name", "Alternate host")
	event(htmlui.EventInput, "field-address", "new.example")
	event(htmlui.EventInput, "field-ssh-user", "other-user")
	event(htmlui.EventClick, "ssh-key-choose", "")
	keyChoice := "ssh-key-path:" + keyPath
	if err := c.Content().SyncHTML(); err != nil {
		t.Fatal(err)
	}
	if !visible(m.node(keyChoice)) {
		t.Fatal("the key picker should show the saved path")
	}
	event(htmlui.EventClick, keyChoice, "")
	if control, ok := c.Content().HTMLControl(c.Content().Root(), "field-ssh-key"); !ok || htmlui.ControlValue(world, control) != keyPath {
		t.Fatal("choosing a key should fill the path input")
	}
	if _, hidden := attribute(c, "ssh-unlock", "hidden"); hidden {
		t.Fatal("choosing a key should show the passphrase field")
	}

	event(htmlui.EventClick, "ssh-authenticator-choose", "")
	choice := "ssh-authenticator-source:" + source.ID
	if err := c.Content().SyncHTML(); err != nil {
		t.Fatal(err)
	}
	if !visible(m.node(choice)) {
		t.Fatal("the OTP picker should show the host with an existing authenticator")
	}
	event(htmlui.EventClick, choice, "")
	control, ok := c.Content().HTMLControl(c.Content().Root(), "field-ssh-authenticator")
	if !ok || htmlui.ControlValue(world, control) != "" || m.sshAuthenticatorDraft != nil {
		t.Fatal("choosing an existing authenticator should stage only a reference")
	}
	targetID := m.draft.ID
	event(htmlui.EventClick, "ssh-authenticator-autofill", "")
	event(htmlui.EventClick, "edit-save", "")
	target, ok := m.findHost(targetID)
	if !ok || target.SSHKeyPath != keyPath || !target.SSHAutoFill || target.SSHAuthenticator == "" || target.SSHAuthenticator == source.SSHAuthenticator {
		t.Fatal("saving should persist the chosen path and a separate authenticator reference")
	}

	m.edit(c, "")
	event(htmlui.EventClick, "protocol-ssh", "")
	differentSecret, differentDigits := token, token
	differentSecret.Secret = []byte("different test secret")
	defer clear(differentSecret.Secret)
	differentDigits.Digits = 8
	for _, tc := range []struct {
		name  string
		token authenticator.Token
	}{
		{"Different secret", differentSecret},
		{"Different digits", differentDigits},
	} {
		h := store.Host{ID: store.NewID(), Name: tc.name, Protocol: store.SSH, Address: "other.example", Port: 22, User: "tester"}
		if err := m.vault.SaveHostWithSSHAuthenticator(h, &tc.token); err != nil {
			t.Fatal(err)
		}
	}
	event(htmlui.EventClick, "ssh-authenticator-choose", "")
	if err := c.Content().SyncHTML(); err != nil {
		t.Fatal(err)
	}
	targetChoice := "ssh-authenticator-source:" + target.ID
	if _, ok := attribute(c, choice, "id"); !ok {
		t.Fatal("the picker should show the authenticator under the first saved host")
	}
	if _, ok := attribute(c, targetChoice, "id"); ok {
		t.Fatal("the picker should omit the duplicate authenticator")
	}
	for _, h := range m.vault.Snapshot().Hosts {
		if h.ID == source.ID || h.ID == target.ID {
			continue
		}
		if _, ok := attribute(c, "ssh-authenticator-source:"+h.ID, "id"); !ok {
			t.Fatalf("the OTP picker should show %s as a separate authenticator", h.Name)
		}
	}

	if err := m.vault.DeleteHost(source.ID); err != nil {
		t.Fatal(err)
	}
	reused, err := store.LoadSSHAuthenticator(target.SSHAuthenticator)
	if err != nil || !bytes.Equal(reused.Secret, token.Secret) || reused.Algorithm != token.Algorithm || reused.Digits != token.Digits || reused.Period != token.Period {
		t.Fatal("the reused authenticator should survive deletion of the source host")
	}
	clear(reused.Secret)
	event(htmlui.EventClick, "ssh-authenticator-choose", "")
	event(htmlui.EventClick, "ssh-authenticator-choose", "")
	if err := c.Content().SyncHTML(); err != nil {
		t.Fatal(err)
	}
	if _, ok := attribute(c, choice, "id"); ok {
		t.Fatal("the picker should omit the deleted host")
	}
	if _, ok := attribute(c, targetChoice, "id"); !ok {
		t.Fatal("the reused authenticator should remain selectable after the first host is deleted")
	}
}

func TestCopySSHHostWithAuthenticator(t *testing.T) {
	keyring.MockInit()
	c, m := mountFixture(t)
	source := store.Host{
		ID: "ssh", Name: "Build", Protocol: store.SSH, Address: "build.example", Port: 2222,
		User: "builder", SSHAutoFill: true, SSHAutoSubmit: true,
	}
	token, err := authenticator.Parse(transferLink(2))
	if err != nil {
		t.Fatal(err)
	}
	defer clear(token.Secret)
	if err := m.vault.SaveHostWithSSHAuthenticator(source, &token); err != nil {
		t.Fatal(err)
	}
	source, _ = m.findHost(source.ID)
	m.renderLists()
	m.click(c, "detail-copy")
	id := m.draft.ID
	m.click(c, "edit-save")
	saved, ok := m.findHost(id)
	if !ok || saved.SSHAuthenticator == "" || saved.SSHAuthenticator == source.SSHAuthenticator || !saved.SSHAutoFill || !saved.SSHAutoSubmit {
		t.Fatal("copy should retain SSH options and store an independent authenticator")
	}
	if err := m.vault.DeleteHost(id); err != nil {
		t.Fatal(err)
	}
	original, err := store.LoadSSHAuthenticator(source.SSHAuthenticator)
	if err != nil || !bytes.Equal(original.Secret, token.Secret) {
		t.Fatal("deleting a copy should leave the original authenticator intact")
	}
	clear(original.Secret)
}

func TestSSHCustomOTPPrompts(t *testing.T) {
	keyring.MockInit()
	c, m, runtime, world := mountRuntimeWorldSize(t, 1024, 700)
	event := func(kind htmlui.EventKind, id, value string) {
		t.Helper()
		if err := runtime.HandleHTMLEvent(htmlui.Event{Entity: c.Content().Root(), ID: id, Kind: kind, Value: value}); err != nil {
			t.Fatal(err)
		}
	}
	const prompts = "Authentication token>\n[ENTER YOUR MFA CODE]:"
	event(htmlui.EventClick, "nav-settings", "")
	event(htmlui.EventClick, "pref:security", "")
	event(htmlui.EventInput, "setting-ssh-otp-prompts", prompts)
	event(htmlui.EventClick, "setting-ssh-otp-save", "")
	event(htmlui.EventClick, "nav-home", "")
	event(htmlui.EventClick, "nav-settings", "")
	event(htmlui.EventClick, "pref:security", "")
	control, ok := c.Content().HTMLControl(c.Content().Root(), "setting-ssh-otp-prompts")
	if !ok || htmlui.ControlValue(world, control) != prompts || m.vault.Settings().SSHOTPPrompts != prompts {
		t.Fatal("the settings editor should restore the saved prompts")
	}

	token, err := authenticator.Parse(transferLink(2))
	if err != nil {
		t.Fatal(err)
	}
	h := store.Host{ID: store.NewID(), Name: "SSH test", Protocol: store.SSH, Address: "localhost", Port: 22, User: "tester", SSHAutoFill: true}
	if err := m.vault.SaveHostWithSSHAuthenticator(h, &token); err != nil {
		t.Fatal(err)
	}
	h, _ = m.findHost(h.ID)
	request := &sshChallenge{
		prompts: []string{"Enter your MFA code again:", "Enter your MFA code:"}, echoes: []bool{false, false},
		replies: make(chan []string, 1),
	}
	tab := &connectionTab{
		ssh:   &sshTerminal{endpoint: h.Endpoint(), challenge: request, authenticatorRef: h.SSHAuthenticator, autoFill: h.SSHAutoFill},
		frame: &frameTexture{}, status: rdpclient.Snapshot{State: rdpclient.StateConnecting},
	}
	m.activateTab(tab)
	m.syncSSHAuthDialog(c)
	if err := c.Content().SyncHTML(); err != nil {
		t.Fatal(err)
	}
	if control, ok := c.Content().HTMLControl(c.Content().Root(), sshAnswerID(0)); !ok || htmlui.ControlValue(world, control) != "" {
		t.Fatal("a partial match should leave the input blank")
	}
	if control, ok := c.Content().HTMLControl(c.Content().Root(), sshAnswerID(1)); !ok || len(htmlui.ControlValue(world, control)) != 6 {
		t.Fatal("a configured prompt should receive the generated code")
	}
	event(htmlui.EventClick, "confirm-cancel", "")
}

func TestSSHChallengeAutoSubmit(t *testing.T) {
	keyring.MockInit()
	_, m, _, _ := mountRuntimeWorldSize(t, 1024, 700)
	token, err := authenticator.Parse(transferLink(2))
	if err != nil {
		t.Fatal(err)
	}
	h := store.Host{ID: store.NewID(), Name: "SSH test", Protocol: store.SSH, Address: "localhost", Port: 22, User: "tester"}
	if err := m.vault.SaveHostWithSSHAuthenticator(h, &token); err != nil {
		t.Fatal(err)
	}
	h, _ = m.findHost(h.ID)

	const customPrompt = "Enter your MFA code:"
	for _, tc := range []struct {
		name       string
		prompts    []string
		ref        string
		autoSubmit bool
		wantAuto   bool
		wantError  bool
	}{
		{name: "disabled", prompts: []string{"[OTP Code]:"}, ref: h.SSHAuthenticator},
		{name: "OTP only", prompts: []string{"[OTP Code]:"}, ref: h.SSHAuthenticator, autoSubmit: true, wantAuto: true},
		{name: "custom OTP prompt", prompts: []string{customPrompt}, ref: h.SSHAuthenticator, autoSubmit: true, wantAuto: true},
		{name: "password and OTP", prompts: []string{"Password:", "[OTP Code]:"}, ref: h.SSHAuthenticator, autoSubmit: true},
		{name: "password only", prompts: []string{"Password:"}, ref: h.SSHAuthenticator, autoSubmit: true},
		{name: "missing credential", prompts: []string{"[OTP Code]:"}, ref: store.NewID(), autoSubmit: true, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			s := &sshTerminal{ctx: ctx, events: make(chan sshEvent, 1), authenticatorRef: tc.ref, autoSubmit: tc.autoSubmit}
			type response struct {
				answers []string
				err     error
			}
			replies := make(chan response, 1)
			request := func() {
				answers, err := s.requestChallenge(ctx, "", "", tc.prompts, make([]bool, len(tc.prompts)), customPrompt)
				replies <- response{answers, err}
			}
			go request()
			if tc.wantAuto {
				select {
				case reply := <-replies:
					now := time.Now()
					current, _ := token.Code(now)
					previous, _ := token.Code(now.Add(-time.Duration(token.Period) * time.Second))
					if reply.err != nil || len(reply.answers) != 1 || (reply.answers[0] != current && reply.answers[0] != previous) {
						t.Fatal("the server should receive the current code")
					}
				case <-s.events:
					t.Fatal("automatic submission should skip the dialog")
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				go request() // The next challenge should be available for manual entry.
			}
			select {
			case event := <-s.events:
				if event.challenge == nil || (event.challenge.codeError != nil) != tc.wantError {
					t.Fatal("the dialog should receive the challenge and any code generation error")
				}
				event.challenge.replies <- make([]string, len(tc.prompts))
				if reply := <-replies; reply.err != nil || len(reply.answers) != len(tc.prompts) {
					t.Fatal("the manual reply should be sent to the server in full")
				}
			case <-replies:
				t.Fatal("the server received an automatic reply for a manual challenge")
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		})
	}
}

func testSSHAuthenticatorTransfer(t *testing.T, paste bool, version byte) {
	t.Helper()
	keyring.MockInit()
	host := &module.Host{}
	window := &platform.DesktopWindow{}
	defer window.Bind(host)()
	c, m, runtime, world := mountRuntimeWorldSizeWithHost(t, 1024, 700, host)
	event := func(kind htmlui.EventKind, id, value string) {
		t.Helper()
		if err := runtime.HandleHTMLEvent(htmlui.Event{Entity: c.Content().Root(), ID: id, Kind: kind, Value: value}); err != nil {
			t.Fatal(err)
		}
	}
	m.edit(c, "")
	event(htmlui.EventClick, "protocol-ssh", "")
	event(htmlui.EventInput, "field-name", "Build server")
	event(htmlui.EventInput, "field-address", "localhost")
	event(htmlui.EventInput, "field-ssh-user", "tester")
	event(htmlui.EventInput, "field-ssh-password", "test-only")
	link := transferLink(version)
	if paste {
		event(htmlui.EventInput, "field-ssh-authenticator", link)
	} else {
		if err := runtime.HandleInput(scene.InputEvent{Kind: scene.InputEventFilesDropped, File: writeTransferQR(t, link)}); err != nil {
			t.Fatal(err)
		}
		if m.sshAuthenticatorDraft == nil {
			t.Fatal("QR import should stage the token")
		}
	}
	if m.draft.SSHAutoFill || m.draft.SSHAutoSubmit {
		t.Fatal("import should stage the token with both options off")
	}
	if _, hidden := attribute(c, "ssh-authenticator-pending", "hidden"); hidden || len(m.vault.Snapshot().Hosts) != 0 {
		t.Fatal("the form should show that authenticator changes are waiting for Save")
	}
	event(htmlui.EventClick, "ssh-authenticator-autofill", "")
	event(htmlui.EventClick, "ssh-authenticator-autosubmit", "")
	if err := c.Content().SyncHTML(); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"ssh-authenticator-autofill", "ssh-authenticator-autosubmit"} {
		button, buttonVisible := m.node(id).Bounds()
		label, labelVisible := m.node(id + "-label").Bounds()
		if !buttonVisible || !labelVisible || label.X+label.Width > button.X+button.Width {
			t.Fatalf("%s label %+v should fit inside its button %+v", id, label, button)
		}
	}
	event(htmlui.EventClick, "edit-save", "")
	hosts := m.vault.Snapshot().Hosts
	if len(hosts) != 1 || hosts[0].SSHAuthenticator == "" || !hosts[0].SSHAutoFill || !hosts[0].SSHAutoSubmit {
		t.Fatal("saving should persist the authenticator reference and both options")
	}
	h := hosts[0]
	token, err := store.LoadSSHAuthenticator(h.SSHAuthenticator)
	if err != nil || string(token.Secret) != "12345678901234567890" {
		t.Fatal("the system credential store should contain the imported token")
	}

	otpPrompt := "Verification code:"
	if paste {
		otpPrompt = "[OTP Code]:"
	}
	request := &sshChallenge{
		prompts: []string{"Password:", otpPrompt}, echoes: []bool{false, false},
		replies: make(chan []string, 1),
	}
	tab := &connectionTab{
		ssh:   &sshTerminal{endpoint: h.Endpoint(), challenge: request, authenticatorRef: h.SSHAuthenticator, autoFill: h.SSHAutoFill},
		frame: &frameTexture{}, status: rdpclient.Snapshot{State: rdpclient.StateConnecting},
	}
	m.activateTab(tab)
	m.syncSSHAuthDialog(c)
	if err := c.Content().SyncHTML(); err != nil {
		t.Fatal(err)
	}
	control, ok := c.Content().HTMLControl(c.Content().Root(), sshAnswerID(1))
	if !ok || len(htmlui.ControlValue(world, control)) != 6 {
		t.Fatal("the visible verification dialog should contain a filled code")
	}
	if len(request.replies) != 0 {
		t.Fatal("autofill should wait for submission")
	}
	event(htmlui.EventInput, sshAnswerID(0), "test-only")
	event(htmlui.EventSubmit, sshAnswerID(1), "")
	answers := <-request.replies
	current, err := token.Code(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	previous, _ := token.Code(time.Now().Add(-30 * time.Second))
	if len(answers) != 2 || answers[0] != "test-only" || (answers[1] != current && answers[1] != previous) {
		t.Fatal("submit should return the password and the generated code in prompt order")
	}
	if m.sshAuthDialog != nil || m.confirm != "" {
		t.Fatal("submission should clear the authentication form")
	}
	m.route("hosts")
	dir, key, err := platform.Storage()
	if err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(dir, key)
	clear(key)
	if err != nil {
		t.Fatal(err)
	}
	m.vault = reopened
	m.edit(c, h.ID)
	if checked, _ := attribute(c, "ssh-authenticator-autosubmit", "aria-checked"); checked != "true" {
		t.Fatal("reopening the host should restore the auto-submit checkbox")
	}
	if _, hidden := attribute(c, "ssh-authenticator-saved", "hidden"); hidden {
		t.Fatal("reopening the saved host should show that the authenticator is saved")
	}
	if value, _ := attribute(c, "field-ssh-authenticator", "placeholder"); value != m.tr("留空保留现有验证器") {
		t.Fatal("the saved host should explain what an empty authenticator field means")
	}
	if field, ok := c.Content().HTMLControl(c.Content().Root(), "field-ssh-authenticator"); !ok || htmlui.ControlValue(world, field) != "" {
		t.Fatal("reopening the host should leave the secret input empty")
	}
	event(htmlui.EventInput, "field-name", "Renamed build server")
	event(htmlui.EventClick, "edit-save", "")
	if updated, _ := m.findHost(h.ID); updated.Name != "Renamed build server" ||
		updated.SSHAuthenticator != h.SSHAuthenticator || !updated.SSHAutoFill || !updated.SSHAutoSubmit {
		t.Fatal("saving an unrelated host edit should retain the authenticator and both options")
	}
	m.edit(c, h.ID)
	event(htmlui.EventClick, "ssh-authenticator-remove", "")
	event(htmlui.EventClick, "edit-save", "")
	if h, _ := m.findHost(h.ID); h.SSHAuthenticator != "" || h.SSHAutoFill || h.SSHAutoSubmit {
		t.Fatal("removing the authenticator should also clear both options")
	}
	if _, err := store.LoadSSHAuthenticator(h.SSHAuthenticator); err == nil {
		t.Fatal("removing the authenticator should erase it from the credential store")
	}
}

func transferLink(version byte) string {
	// One Google transfer entry with the public RFC 6238 test secret.
	account := []byte("\x0a\x1412345678901234567890\x12\x06tester\x20\x01\x28\x01\x30\x02")
	payload := append([]byte{0x0a, byte(len(account))}, account...)
	payload = append(payload, 0x10, version, 0x18, 1, 0x20, 0)
	return "otpauth-migration://offline?data=" + url.QueryEscape(base64.StdEncoding.EncodeToString(payload))
}

func writeTransferQR(t *testing.T, link string) string {
	t.Helper()
	matrix, err := qrcode.NewQRCodeWriter().EncodeWithoutHint(link, gozxing.BarcodeFormat_QR_CODE, 300, 300)
	if err != nil {
		t.Fatal(err)
	}
	picture := image.NewGray(image.Rect(0, 0, matrix.GetWidth(), matrix.GetHeight()))
	for y := range matrix.GetHeight() {
		for x := range matrix.GetWidth() {
			if !matrix.Get(x, y) {
				picture.SetGray(x, y, color.Gray{Y: 255})
			}
		}
	}
	path := filepath.Join(t.TempDir(), "transfer.png")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(file, picture); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}
