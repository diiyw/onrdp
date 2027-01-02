//go:build linux || darwin

package app

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onix-engine/onix/input"
	"github.com/onix-engine/onix/module"
	"github.com/onix-engine/onix/scene"
	"github.com/onix-engine/onix/ui"
	htmlui "github.com/onix-engine/onix/ui/html"
	"onrdp/internal/platform"
	"onrdp/internal/rdpclient"
	"onrdp/internal/relay"
	"onrdp/internal/scrcpy"
	"onrdp/internal/store"
)

func TestDroppedAPKsInstallOnWindowDevice(t *testing.T) {
	c, m, rt, _ := mountRuntimeWorldSizeWithHost(t, 900, 700, &module.Host{RequestRender: func() {}})
	drop := func(path string) {
		t.Helper()
		if err := rt.HandleInput(scene.InputEvent{Kind: scene.InputEventFilesDropped, File: path}); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	adb := filepath.Join(dir, "adb")
	const mock = `#!/bin/sh
[ "$#" = 5 ] && [ "$1" = "-s" ] && [ "$2" = "test-device" ] && [ "$3" = install ] && [ "$4" = "-r" ] || exit 2
printf '%s\n' "$5" >> "$APK_LOG"
case "$5" in *.APK) echo 'INSTALL_FAILED_TEST' >&2; exit 1 ;; esac
`
	if err := os.WriteFile(adb, []byte(mock), 0700); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "installed")
	t.Setenv("APK_LOG", log)
	bad, good := filepath.Join(dir, "first.APK"), filepath.Join(dir, "测试 app.apk")
	for _, path := range []string{bad, good} {
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	drop(good) // Outside a mirror window.
	m.mirror = &androidMirror{tools: scrcpy.Tools{ADB: adb}, host: store.Host{Address: "test-device"}}
	drop(bad)
	drop(filepath.Join(dir, "notes.txt"))
	drop(good)
	m.syncAndroidAPKs()
	if !m.toastUntil.IsZero() {
		t.Fatal("installation progress should have no timeout")
	}
	root, err := c.Content().HTMLRoot(c.Content().Root())
	if err != nil {
		t.Fatal(err)
	}
	toast, ok := root.FindByID("toast")
	if !ok {
		t.Fatal("missing toast")
	}
	expireToast := func() {
		t.Helper()
		m.toastUntil = time.Now().Add(-time.Second)
		if err := m.Update(c, module.Tick{Delta: .1}); err != nil {
			t.Fatal(err)
		}
	}
	m.showToast("temporary")
	expireToast()
	progress, _ := toast.Serialize()
	if _, hidden := toast.Attribute("hidden"); hidden || !strings.Contains(progress, "正在安装") ||
		!strings.Contains(progress, filepath.Base(good)) || strings.Contains(progress, "temporary") {
		t.Fatalf("progress after a separate toast expired: %q", progress)
	}
	m.mirror.scans.Wait()
	m.syncAndroidAPKs()
	result, _ := toast.Serialize()
	if _, hidden := toast.Attribute("hidden"); hidden || !m.toastUntil.After(time.Now()) || strings.Contains(result, "正在安装") {
		t.Fatalf("expected a temporary result to replace progress: %q", result)
	}
	if !strings.Contains(result, "INSTALL_FAILED_TEST") || !strings.Contains(result, m.tr("已安装 %s", filepath.Base(good))) {
		t.Fatalf("install results: %q", result)
	}
	expireToast()
	if _, hidden := toast.Attribute("hidden"); !hidden {
		t.Fatal("install result did not disappear")
	}
	got, err := os.ReadFile(log)
	if err != nil || string(got) != bad+"\n"+good+"\n" {
		t.Fatalf("installed paths %q, error %v", got, err)
	}
}

type androidDeviceFixture struct {
	keys                 <-chan []byte
	touches              <-chan [31]byte
	streams              <-chan net.Conn
	audio                <-chan net.Conn
	exited, videoArgsLog string
}

func (d androidDeviceFixture) expectKey(t *testing.T, name string, code uint32) {
	t.Helper()
	for _, action := range []byte{0, 1} {
		select {
		case packet := <-d.keys:
			if len(packet) != 14 || packet[0] != 0 || packet[1] != action || binary.BigEndian.Uint32(packet[2:6]) != code {
				t.Fatalf("%s action %d: packet %x", name, action, packet)
			}
		case <-time.After(time.Second):
			t.Fatalf("%s did not send action %d", name, action)
		}
	}
}

func startAndroidDeviceFixture(t *testing.T) androidDeviceFixture {
	t.Helper()
	dir := t.TempDir()
	writeTool := func(name, script string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	keys := make(chan []byte, 12)
	touches := make(chan [31]byte, 1)
	streams := make(chan net.Conn, 20)
	sounds := make(chan net.Conn, 20)
	opened := filepath.Join(dir, "opened")
	t.Setenv("MIRROR_TEST_PORT", strconv.Itoa(listener.Addr().(*net.TCPAddr).Port))
	go func() {
		for {
			video, err := listener.Accept()
			if err != nil {
				return
			}
			video.Write([]byte{0})
			sound, err := listener.Accept()
			if err != nil {
				video.Close()
				return
			}
			control, err := listener.Accept()
			if err != nil {
				video.Close()
				sound.Close()
				return
			}
			sounds <- sound
			// One scrcpy H.264 access unit for the fixture decoder.
			video.Write(append([]byte("h264"),
				0x80, 0, 0, 0, 0, 0, 0, 2, 0, 0, 0, 2, // session dimensions
				0x20, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 42))
			streams <- video
			for {
				packet := make([]byte, 14)
				if _, err := io.ReadFull(control, packet[:1]); err != nil {
					break
				}
				if packet[0] == 2 {
					var touch [31]byte
					if _, err := io.ReadFull(control, touch[:]); err != nil {
						break
					}
					select {
					case touches <- touch:
					default:
					}
					if touch[0] == 1 {
						if err := os.WriteFile(opened, nil, 0600); err != nil {
							t.Error(err)
						}
					}
					continue
				}
				if packet[0] == 1 {
					packet = packet[:5]
				}
				if _, err := io.ReadFull(control, packet[1:]); err != nil {
					break
				}
				if packet[0] == 1 || packet[0] == 9 {
					n := binary.BigEndian.Uint32(packet[len(packet)-4:])
					payload := make([]byte, n)
					if _, err := io.ReadFull(control, payload); err != nil {
						break
					}
					packet = append(packet, payload...)
				}
				keys <- packet
			}
			video.Close()
			control.Close()
			sound.Close()
		}
	}()
	t.Setenv("MIRROR_TEST_OPEN", opened)
	exited := filepath.Join(dir, "exited")
	t.Setenv("MIRROR_TEST_EXIT", exited)
	videoArgsLog := filepath.Join(dir, "video-args")
	t.Setenv("MIRROR_TEST_VIDEO_ARGS", videoArgsLog)
	writeTool("adb", `case "$*" in
"devices -l")
    echo 'List of devices attached'
    echo '10.0.0.1:5555 device model:My_Phone transport_id:1'
    echo 'other unauthorized' ;;
"-s 10.0.0.1:5555 shell cmd display get-displays")
    echo 'Displays:'
    echo 'Display id 0: DisplayInfo{"Built-in screen", displayId 0}'
    echo 'Display id 7: DisplayInfo{"other app", displayId 7}'
    if [ -e "$MIRROR_TEST_OPEN" ]; then echo 'Display id 15: DisplayInfo{"mumuscreen012", displayId 15, type INTERNAL}'; fi
    echo 'Display id 14: DisplayInfo{"scrcpy", displayId 14, FLAG_PRIVATE, type VIRTUAL}' ;;
"-s 10.0.0.1:5555 shell cmd activity stack list")
    echo "RootTask id=1 displayId=0 userId=0"
    echo " configuration={mActivityType=home info}"
    echo " taskId=2: launcher visible=true topActivity=ComponentInfo{launcher/Home}"
    if [ ! -e "$MIRROR_TEST_EXIT.other" ]; then
        echo "RootTask id=77 displayId=7 userId=0"
        echo " configuration={mActivityType=standard info}"
        echo " taskId=77: other.app visible=${MIRROR_TEST_OTHER_VISIBLE:-true} topActivity=ComponentInfo{other.app/Main}"
    fi
    if [ -e "$MIRROR_TEST_OPEN" ] && [ ! -e "$MIRROR_TEST_EXIT" ]; then
        display=14
        if [ -e "$MIRROR_TEST_OPEN.moved" ]; then display=15; fi
        echo "RootTask id=81 displayId=$display userId=0"
        echo " configuration={mActivityType=standard info}"
        echo " taskId=81: example.app visible=true topActivity=ComponentInfo{example.app/Main}"
    fi ;;
"-s 10.0.0.1:5555 shell cmd activity display move-stack 81 15")
    touch "$MIRROR_TEST_OPEN.moved" ;;
"-s 10.0.0.1:5555 shell cmd activity stack remove 81")
    if [ -e "$MIRROR_TEST_EXIT.reject" ]; then echo 'remove denied'; exit 1; fi
    touch "$MIRROR_TEST_EXIT" ;;
"-s 10.0.0.1:5555 shell cmd activity stack remove 77")
    touch "$MIRROR_TEST_EXIT.other" ;;
*'dumpsys input'*)
    if [ -e "$MIRROR_TEST_OPEN.moved" ] && [ ! -e "$MIRROR_TEST_EXIT" ]; then
        echo '  FocusedDisplayId: 15'
    elif [ -e "$MIRROR_TEST_EXIT" ]; then
        echo '  FocusedDisplayId: 7'
    else
        echo '  FocusedDisplayId: 0'
    fi ;;
*'app_process / onrdp.InputFocus '*)
    size=$(printf '%s' "$*" | sed -n 's/^head -c \([0-9]*\) .*/\1/p')
    head -c "$size" >/dev/null || exit 1
    echo ready
    while true; do
        case "$(head -c 1 | od -An -tu1 | tr -d ' ')" in
        1) echo '900 900 450 0 451 900' ;;
        2) set -- $(head -c 4 | od -An -tu1)
           length=$(( (($1 * 256 + $2) * 256 + $3) * 256 + $4 ))
           if [ -n "$MIRROR_TEST_COMMIT" ]; then
               head -c "$length" >> "$MIRROR_TEST_COMMIT"
               echo ok
           else
               head -c "$length" >/dev/null
               echo unsupported
           fi ;;
        *) break ;;
        esac
    done ;;
*'app_process / onrdp.AppInfo '*)
    cat > /dev/null
    echo '{"package":"example.app","label":"Example"}'
    echo '{"package":"other.app","label":"Other"}' ;;
"connect 10.0.0.1:5555"|*' push '*|*' forward --remove '*|*' shell rm '*) exit 0 ;;
*' forward tcp:0 '*)
    if [ -e "$MIRROR_TEST_OPEN" ] && [ ! -e "$MIRROR_TEST_OPEN.retry" ]; then
        touch "$MIRROR_TEST_OPEN.retry"
        exit 1
    fi
    echo "$MIRROR_TEST_PORT" ;;
*'com.genymobile.scrcpy.Server 5.0.1 '*display_id=0*|*'com.genymobile.scrcpy.Server 5.0.1 '*display_id=7*|*'com.genymobile.scrcpy.Server 5.0.1 '*display_id=15*)
    printf '%s\n' "$*" >> "$MIRROR_TEST_VIDEO_ARGS"
    exec sleep 60 ;;
*) exit 1 ;;
esac
`)
	buildTestMirrorLibrary(t, dir)
	t.Setenv("ADB", "")
	return androidDeviceFixture{keys: keys, touches: touches, streams: streams, audio: sounds, exited: exited, videoArgsLog: videoArgsLog}
}

func TestAndroidDevicePickerAndSession(t *testing.T) {
	device := startAndroidDeviceFixture(t)
	wake := make(chan struct{}, 8)
	host := &module.Host{RequestRender: func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}}
	launcherWindow := &platform.DesktopWindow{}
	unbind := launcherWindow.Bind(host)
	vault := t.TempDir()
	c, m, childRuntime, world := mountRuntimeWithVault(t, 1024, 700, host, vault)
	unbind()
	m.click(c, "add-host")
	if _, hidden := attribute(c, "android-video", "hidden"); !hidden {
		t.Fatal("Android video settings are visible for RDP")
	}
	m.click(c, "protocol-android")
	wait := func(check func() bool, tick func()) {
		t.Helper()
		deadline := time.After(8 * time.Second)
		for !check() {
			select {
			case <-wake:
				tick()
			case <-deadline:
				t.Fatal("timed out waiting for Android session")
			}
		}
	}
	wait(func() bool { return m.android.pending == nil }, m.syncAndroidDevices)
	m.click(c, "android-device:other")
	if m.fields["adb"] != "" {
		t.Fatal("unauthorized device selected")
	}
	m.click(c, "android-device:10.0.0.1:5555")
	m.input("field-group", "Lab")
	m.input("field-android-bitrate", "2147484")
	m.input("field-android-fps", "30")
	m.click(c, "edit-save")
	if m.page != "edit" || len(m.vault.Snapshot().Hosts) != 0 {
		t.Fatal("an overflowing Android bitrate was saved")
	}
	m.input("field-android-bitrate", "2500")
	m.input("field-android-fps", "-1")
	m.click(c, "edit-save")
	if m.page != "edit" || len(m.vault.Snapshot().Hosts) != 0 {
		t.Fatal("a negative Android frame rate was saved")
	}
	m.input("field-android-fps", "30")
	m.click(c, "edit-save")
	records := m.vault.Snapshot().Hosts
	if m.page != "hosts" || len(records) != 1 {
		t.Fatal("Android device was not saved")
	}
	h := records[0]
	if h.Name != "My Phone" || h.Protocol != store.Android || h.Address != "10.0.0.1:5555" || !h.Wireless || h.Password != "" || h.Group != "Lab" {
		t.Fatalf("saved host %+v", h)
	}
	if want := (scrcpy.VideoOptions{BitRateKbps: 2500, MaxFPS: 30}); h.AndroidVideo != want {
		t.Fatalf("saved Android video settings = %+v, want %+v", h.AndroidVideo, want)
	}
	m.click(c, "edit:"+h.ID)
	if m.fields["adb"] != h.Address {
		t.Fatal("address lost on edit")
	}
	for id, want := range map[string]string{"field-android-bitrate": "2500", "field-android-fps": "30"} {
		control, ok := c.Content().HTMLControl(c.Content().Root(), id)
		if !ok || htmlui.ControlValue(world, control) != want {
			t.Errorf("%s did not restore %q", id, want)
		}
	}
	m.click(c, "edit-cancel")

	settings := m.vault.Settings()
	settings.Clipboard = false
	if err := m.vault.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	m.click(c, "connect:"+h.ID)
	if m.page != "rdp" || len(m.tabs) != 1 {
		t.Fatal("missing Android tab")
	}
	host.WakeAt = func(deadline time.Time) {
		timer := time.AfterFunc(time.Until(deadline), host.RequestRender)
		t.Cleanup(func() { timer.Stop() })
	}
	wait(func() bool {
		return m.status.State == rdpclient.StateConnected && m.mirror.indexed && len(m.mirror.displays) == 2
	}, m.syncMirror)
	if m.page != "rdp" || m.frame.width != 2 || m.frame.height != 2 || m.mirror.decoder != "VA-API" {
		t.Fatal("Android tab failed to show the decoded frame")
	}
	if err := c.Content().SyncHTML(); err != nil {
		t.Fatal(err)
	}
	childRuntime.SyncScopes()
	if err := ui.SyncHTMLSystem("").Run(world); err != nil {
		t.Fatal(err)
	}
	// Drive the focused text field through candidate cancellation and commit.
	state, _ := world.GetResource[*input.State]()
	frame := func() {
		t.Helper()
		if err := childRuntime.Update(1.0 / 60); err != nil {
			t.Fatal(err)
		}
		if err := ui.UpdateSystem("").Run(world); err != nil {
			t.Fatal(err)
		}
		state.EndFrame()
	}
	frame()
	host.ToggleFullscreen = func() { t.Fatal("IME key toggled fullscreen") }
	m.fullscreen = true
	state.ApplyTextComposition(input.TextComposition{Active: true, Text: "ni"})
	state.PressKey(input.KeyEscape)
	state.ApplyTextComposition(input.TextComposition{})
	frame()
	state.ReleaseKey(input.KeyEscape)
	frame()
	// Once composition ends, the same key must reach Android as Back.
	state.PressKey(input.KeyEscape)
	frame()
	state.ReleaseKey(input.KeyEscape)
	frame()
	device.expectKey(t, "fullscreen Escape", 4)
	state.ApplyTextComposition(input.TextComposition{Active: true, Text: "nihao"})
	frame()
	wait(func() bool { return m.androidInputFocus() == image.Rect(1, 0, 2, 2) }, m.syncMirror)
	state.PressKey(input.KeyEnter)
	state.CommitText("你好")
	state.CommitText(" OnRDP🙂")
	frame()
	state.ReleaseKey(input.KeyEnter)
	frame()
	state.CommitText("abc")
	frame()
	for _, want := range []struct {
		kind   byte
		header int
		text   string
	}{{9, 14, "你好 OnRDP🙂"}, {1, 5, "abc"}} {
		select {
		case packet := <-device.keys:
			if packet[0] != want.kind || string(packet[want.header:]) != want.text || (want.kind == 9 && packet[9] != 1) {
				t.Fatalf("unexpected input packet %x, want type %d and %q", packet, want.kind, want.text)
			}
		case <-time.After(time.Second):
			t.Fatalf("missing input packet for %q", want.text)
		}
	}
	m.fullscreen = false
	// A rotation changes frame dimensions on the same connection.
	video := <-device.streams
	for _, size := range [][2]int{{4, 2}, {2, 4}} {
		if _, err := video.Write([]byte{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, byte(size[0])}); err != nil {
			t.Fatal(err)
		}
		wait(func() bool { return m.frame.width == size[0] && m.frame.height == size[1] }, m.syncMirror)
	}
	// Discovery must also wake an idle session without another video frame.
	m.mirror.run.MouseButton(0, true, 1, 1)
	m.mirror.run.MouseButton(0, false, 1, 1)
	wait(func() bool { return m.status.State == rdpclient.StateConnected && m.mirror.run.display == 15 }, m.syncMirror)
	desktop := &connectionTab{selected: "desktop", frame: &frameTexture{}}
	m.tabs = append(m.tabs, desktop)
	m.click(c, "tab:desktop")
	if m.connectionTab != desktop {
		t.Fatal("desktop tab did not activate")
	}
	m.click(c, "tab:"+h.ID)
	if selected, _ := attribute(c, "display:15", "aria-selected"); m.mirror == nil || m.mirror.display != 15 || selected != "true" {
		t.Fatal("returning to the Android host did not preserve its selected app display")
	}
	m.closeTab(desktop.selected)
	m.click(c, "tab:"+h.ID)
	wait(func() bool { return m.status.State == rdpclient.StateConnected && m.mirror.run.display == 0 }, m.syncMirror)
	m.click(c, "display:7")
	wait(func() bool { return m.status.State == rdpclient.StateConnected && m.mirror.run.display == 7 }, m.syncMirror)
	old := m.mirror.run
	m.click(c, "display:15")
	wait(func() bool { return m.mirror.run != old && m.status.State == rdpclient.StateConnected }, m.syncMirror)
	if done, _ := old.native.State(); !done || m.mirror.run.display != 15 {
		t.Fatal("app tab did not replace the previous display stream")
	}
	m.click(c, "rdp-keys-toggle")
	if !m.toolbar.keys {
		t.Fatal("Android button panel did not open")
	}
	for _, button := range []struct {
		id   string
		code uint32
	}{{"android-back", 4}, {"android-key:home", 3}, {"android-key:recents", 187},
		{"android-key:volume-down", 25}, {"android-key:volume-up", 24}, {"android-key:power", 26}} {
		m.click(c, button.id)
		device.expectKey(t, button.id, button.code)
	}
	m.click(c, "display:15")
	_, runWindowFrame := launcherFrames(t, childRuntime, world)
	windowFrame := func() {
		t.Helper()
		runWindowFrame()
		if err := c.Content().SyncHTML(); err != nil {
			t.Fatal(err)
		}
	}
	clickButton := func(id string) {
		t.Helper()
		windowFrame()
		node, _ := m.root.FindByID(id)
		bounds, ok := node.Bounds()
		if !ok || bounds.Width <= 0 || bounds.Height <= 0 {
			t.Fatalf("%s has no visible bounds", id)
		}
		x, y := float64(bounds.X+bounds.Width/2), float64(bounds.Y+bounds.Height/2)
		state.PressMouse(input.MouseLeft, x, y)
		windowFrame()
		if m.pressed != [3]bool{} {
			t.Fatalf("clicking %s forwarded a press to Android", id)
		}
		state.ReleaseMouse(input.MouseLeft, x, y)
		windowFrame()
		windowFrame()
	}
	closeID := "close:" + h.ID
	appClose := "close-app:15:81:example.app"
	clickButton("display:7")
	wait(func() bool { return m.status.State == rdpclient.StateConnected && m.mirror.display == 7 }, m.syncMirror)
	clickButton("display:15")
	wait(func() bool { return m.status.State == rdpclient.StateConnected && m.mirror.display == 15 }, m.syncMirror)
	if label, _ := attribute(c, "display:15", "aria-label"); label != "Example" {
		t.Fatalf("app tab label = %q", label)
	}
	before := m.mirror.run
	m.click(c, "close-app:7:78:other.app")
	if len(m.mirror.exits) != 0 {
		t.Fatal("stale close button targeted a replacement task")
	}
	clickButton("close-app:7:77:other.app")
	wait(func() bool {
		_, visible := m.root.FindByID("display:7")
		return !visible && len(m.mirror.exits) == 0
	}, m.syncMirror)
	if m.mirror.run != before || m.mirror.display != 15 || m.confirm != "" {
		t.Fatal("closing a background app interrupted the active tab")
	}
	if err := os.Remove(device.exited + ".other"); err != nil { // Reopen it on the device.
		t.Fatal(err)
	}
	wait(func() bool {
		_, reopened := m.root.FindByID("display:7")
		return reopened
	}, m.syncMirror)
	if err := os.WriteFile(device.exited+".reject", nil, 0600); err != nil {
		t.Fatal(err)
	}
	clickButton(appClose)
	wait(func() bool { return len(m.mirror.exits) == 0 }, m.syncMirror)
	if _, ok := m.root.FindByID(appClose); !ok || m.mirror.display != 15 || m.mirror.exitError == nil {
		t.Fatal("failed task removal lost the open application")
	}
	if err := os.Remove(device.exited + ".reject"); err != nil {
		t.Fatal(err)
	}
	m.click(c, appClose)
	pending := m.mirror.exits[15]
	m.click(c, appClose)
	if pending == nil || m.mirror.exits[15] != pending || m.confirm != "" {
		t.Fatal("repeated app close should remove its task only once, without confirmation")
	}
	m.mirror.run.native.Close()
	m.mirror.run.native.Wait()
	wait(func() bool {
		return m.mirror.run != nil && m.mirror.run.display == 0 && m.status.State == rdpclient.StateConnected
	}, m.syncMirror)
	if _, err := os.Stat(device.exited); err != nil {
		t.Fatal("closing the app tab did not remove its task")
	}
	if _, exists := m.root.FindByID("display:15"); exists {
		t.Fatal("empty virtual display still has a tab")
	}
	args, err := os.ReadFile(device.videoArgsLog)
	if err != nil {
		t.Fatal(err)
	}
	launches := strings.Split(strings.TrimSpace(string(args)), "\n")
	for _, launch := range launches {
		if !strings.Contains(launch, " video_bit_rate=2500000 max_fps=30") {
			t.Fatalf("Android video settings missing from server arguments: %s", launch)
		}
	}
	m.click(c, "edit:"+h.ID)
	m.input("field-android-bitrate", "")
	m.input("field-android-fps", "0")
	m.click(c, "edit-save")
	m.click(c, "tab:"+h.ID)
	old = m.mirror.run
	m.click(c, "rdp-reconnect")
	wait(func() bool { return m.mirror.run != old && m.status.State == rdpclient.StateConnected }, m.syncMirror)
	for until := time.Now().Add(time.Second); ; {
		args, err := os.ReadFile(device.videoArgsLog)
		if err != nil {
			t.Fatal(err)
		}
		current := strings.Split(strings.TrimSpace(string(args)), "\n")
		if len(current) > len(launches) {
			last := current[len(current)-1]
			if !strings.Contains(last, " video_bit_rate=") && !strings.Contains(last, " max_fps=") {
				break
			}
		}
		if time.Now().After(until) {
			t.Fatalf("scrcpy did not restart with default video settings: %s", args)
		}
		time.Sleep(5 * time.Millisecond)
	}
	m.click(c, "display:7")
	wait(func() bool { return m.status.State == rdpclient.StateConnected && m.mirror.run.display == 7 }, m.syncMirror)
	clickButton(closeID)
	if m.page != "hosts" || len(m.tabs) != 0 {
		t.Fatal("disconnect did not close the Android tab")
	}
	if _, err := os.Stat(device.exited + ".other"); !os.IsNotExist(err) {
		t.Fatalf("disconnect should leave the Android app open, stat error = %v", err)
	}

}

func startAndroidRelay(t *testing.T, service relay.Service) (string, string) {
	t.Helper()
	port, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := port.LocalAddr().String()
	port.Close()
	identity, err := relay.IdentityFromSecret(relay.NewSecret())
	if err != nil {
		t.Fatal(err)
	}
	server, err := relay.Listen(address, identity, service)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.Close)
	return address, identity.Key()
}

func TestAndroidRelayVideoModes(t *testing.T) {
	for _, mode := range []string{"H264", "legacy"} {
		t.Run(mode, func(t *testing.T) {
			device := startAndroidDeviceFixture(t)
			if mode == "H264" {
				// The relay must work even without a local decoder.
				t.Setenv("ONRDP_SCRCPY_LIBRARY", filepath.Join(filepath.Dir(os.Getenv("ONRDP_SCRCPY_LIBRARY")), "missing"))
			}
			host := store.Host{Protocol: store.Android, Address: "10.0.0.1:5555"}
			address, key := startAndroidRelay(t, relay.Service{
				Prepare: func(string) (func(context.Context, *relay.Conn), bool) {
					return func(ctx context.Context, conn *relay.Conn) {
						serveRelayDesktop(ctx, conn, host, "", store.Settings{})
					}, true
				},
			})
			peer, err := relay.NewPeer(address, key)
			if err != nil {
				t.Fatal(err)
			}
			conn, err := peer.OpenDesktop(t.Context(), "phone", mode == "H264")
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			timeout := time.AfterFunc(5*time.Second, conn.Close)
			defer timeout.Stop()
			receive := func() relay.Update {
				t.Helper()
				for {
					var u relay.Update
					if err := conn.ReceiveDesktop(&u); err != nil || u.State == "closed" {
						t.Fatalf("receive video: %v %s", err, u.Error)
					}
					if u.Frame != nil || u.Video != nil {
						return u
					}
				}
			}
			u := receive()
			if mode == "legacy" {
				if u.Frame == nil || u.Width != 2 || u.Height != 2 {
					t.Fatal("legacy viewer did not receive a pixel frame")
				}
				return
			}
			if !bytes.Equal(u.Video, []byte{42}) {
				t.Fatal("expected the original video packet")
			}
			sound := <-device.audio
			if _, err := sound.Write([]byte{0, 'r', 'a', 'w', 0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 4, 9, 8, 7, 6}); err != nil {
				t.Fatal(err)
			}
			for {
				var packet relay.Update
				if err := conn.ReceiveDesktop(&packet); err != nil {
					t.Fatal(err)
				}
				if packet.Audio != nil {
					if !bytes.Equal(packet.Audio, []byte{9, 8, 7, 6}) {
						t.Fatalf("corrupt audio %x", packet.Audio)
					}
					break
				}
			}
			sound.Close() // Losing audio must leave video and touch control usable.
			video := <-device.streams
			// Start a new orientation, send codec configuration, a key frame
			// and an inter frame. No access unit may be skipped or overwritten.
			_, err = video.Write([]byte{
				0x80, 0, 0, 0, 0, 0, 0, 4, 0, 0, 0, 2,
				0x40, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 2, 7, 8,
				0x20, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 5,
				0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 1,
			})
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(receive().Video, []byte{7, 8, 5}) || !bytes.Equal(receive().Video, []byte{1}) {
				t.Fatal("out-of-order or corrupted H.264 access units")
			}
			if err := conn.Send(relay.Input{Kind: "button", Down: true, X: 3, Y: 1}); err != nil {
				t.Fatal(err)
			}
			select {
			case touch := <-device.touches:
				if binary.BigEndian.Uint32(touch[9:]) != 3 || binary.BigEndian.Uint16(touch[17:]) != 4 || binary.BigEndian.Uint16(touch[19:]) != 2 {
					t.Fatalf("incorrect touch after resize: %x", touch)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("touch did not reach device")
			}
		})
	}
}

func TestRelayedAndroidAppTabs(t *testing.T) {
	device := startAndroidDeviceFixture(t)
	commits := filepath.Join(t.TempDir(), "commits")
	t.Setenv("MIRROR_TEST_COMMIT", commits)
	t.Setenv("MIRROR_TEST_OTHER_VISIBLE", "false")
	c, m, runtime, world := mountRuntimeWorldSize(t, 640, 700)
	state, frame := launcherFrames(t, runtime, world)
	host := store.Host{ID: "phone", Name: "My Phone", Protocol: store.Android, Address: "10.0.0.1:5555", Wireless: true}
	if err := m.vault.SaveHost(host); err != nil {
		t.Fatal(err)
	}
	address, key := startAndroidRelay(t, relayService(m.vault, t.TempDir(), true))
	m.click(c, "nav-relay")
	m.input("relay-address", address)
	m.input("relay-key", key)
	m.click(c, "relay-connect")
	wait := func(label string, ready func() bool) {
		t.Helper()
		for until := time.Now().Add(6 * time.Second); !ready(); {
			if time.Now().After(until) {
				t.Fatalf("timed out waiting for %s (status %+v, tabs %+v)", label, m.status, m.relayTabs)
			}
			time.Sleep(time.Millisecond)
			frame()
		}
	}
	wait("shared hosts", func() bool { return m.relayBrowser.visible })
	m.click(c, "connect:relay/phone")
	defer m.closeTab("relay/phone")
	wait("app tab", func() bool {
		label, _ := attribute(c, "display:7", "aria-label")
		return label == "Other" && m.status.State == rdpclient.StateConnected
	})
	if _, hidden := attribute(c, "android-tabs", "hidden"); hidden || m.mirror != nil {
		t.Fatal("remote apps must be visible on the client without a local mirror")
	}
	waitDisplay := func(id int, after uint64) {
		t.Helper()
		want := "display_id=" + strconv.Itoa(id) + " "
		wait("scrcpy on display "+strconv.Itoa(id), func() bool {
			if m.relayTabs == nil || m.relayTabs.display != id || m.status.State != rdpclient.StateConnected || m.status.Generation <= after {
				return false
			}
			// The fixture can send a frame before the adb subprocess logs its arguments.
			data, err := os.ReadFile(device.videoArgsLog)
			if err != nil {
				return false
			}
			log := strings.TrimSpace(string(data))
			return strings.Contains(log[strings.LastIndexByte(log, '\n')+1:], want)
		})
	}
	m.client.(*relayDesktop).send(relay.Input{Kind: "android-focus"})
	wait("focus on a static frame", func() bool {
		return m.androidInputFocus() == image.Rect(1, 0, 2, 2)
	})
	// The relay host inserts Unicode directly. No paste packet may precede
	// the next ASCII key, even when the client submits consecutive commits.
	m.client.SendText("写一个")
	m.client.SendText("文件🙂")
	m.client.SendText("abc")
	select {
	case packet := <-device.keys:
		if len(packet) < 5 || packet[0] != 1 || string(packet[5:]) != "abc" {
			t.Fatalf("unexpected clipboard or key packet %x", packet)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("relay input stalled")
	}
	if data, err := os.ReadFile(commits); err != nil || string(data) != "写一个文件🙂" {
		t.Fatalf("unexpected editor commits %q: %v", data, err)
	}
	clickDisplay := func(id int) {
		t.Helper()
		frame()
		button, _ := m.root.FindByID("display:" + strconv.Itoa(id))
		bounds, visible := button.Bounds()
		if !visible || bounds.Width <= 0 {
			t.Fatalf("relayed app tab %d has no layout bounds", id)
		}
		generation := m.status.Generation
		x, y := float64(bounds.X+bounds.Width/2), float64(bounds.Y+bounds.Height/2)
		state.PressMouse(input.MouseLeft, x, y)
		frame()
		state.ReleaseMouse(input.MouseLeft, x, y)
		frame()
		waitDisplay(id, generation)
	}
	clickDisplay(7)
	if !m.androidInputFocus().Empty() {
		t.Fatal("relayed focus survived a display switch")
	}
	if selected, _ := attribute(c, "display:7", "aria-selected"); selected != "true" {
		t.Fatal("remote selection did not highlight the app tab")
	}
	m.click(c, "rdp-keys-toggle")
	m.click(c, "android-key:recents")
	for _, action := range []byte{0, 1} {
		select {
		case packet := <-device.keys:
			if packet[0] != 0 || packet[1] != action || binary.BigEndian.Uint32(packet[2:6]) != androidButtonCodes["recents"] {
				t.Fatalf("unexpected recents packet %x", packet)
			}
		case <-time.After(time.Second):
			t.Fatal("recents did not reach the device")
		}
	}
	generation := m.status.Generation
	m.click(c, "tab:relay/phone")
	waitDisplay(0, generation)
	generation = m.status.Generation
	m.client.MouseButton(0, true, 1, 1)
	m.client.MouseButton(0, false, 1, 1)
	waitDisplay(15, generation)
	if label, _ := attribute(c, "display:7", "aria-label"); label != "Other" {
		t.Fatal("opening a second display lost the inactive app tab")
	}
	clickDisplay(7)
	clickDisplay(15)
	generation = m.status.Generation
	m.click(c, "close-app:15:81:example.app")
	waitDisplay(0, generation)
	if _, ok := m.root.FindByID("display:15"); ok {
		t.Fatal("closed app still appears in the toolbar")
	}
}

func buildTestMirrorLibrary(t *testing.T, dir string) {
	t.Helper()
	source := filepath.Join(dir, "mirror.c")
	const fixture = `#include <stdint.h>
#include <stdlib.h>
#include <string.h>

uint32_t onrdp_scrcpy_abi(void) { return 2; }
void *onrdp_scrcpy_open(void) {return malloc(1);}
int32_t onrdp_scrcpy_decode(void *session, unsigned char *data, int32_t len,
                            unsigned char **pixels,int32_t *w,int32_t *h,int32_t *stride) {
    static unsigned char rgba[32];
    if(len != 1 || (data[0] != 42 && data[0] != 4 && data[0] != 2))return -1;
    *pixels=rgba;*w=data[0]==4?4:2;*h=data[0]==2?4:2;*stride=*w*4;
    return 2;
}
void onrdp_scrcpy_close(void *session) {free(session);}
`
	if err := os.WriteFile(source, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	suffix := ".so"
	if runtime.GOOS == "darwin" {
		suffix = ".dylib"
	}
	path := filepath.Join(dir, "libonrdp-scrcpy"+suffix)
	if output, err := exec.Command("cc", "-shared", "-fPIC", "-o", path, source).CombinedOutput(); err != nil {
		t.Fatalf("build scrcpy test library: %v\n%s", err, output)
	}
	t.Setenv("ONRDP_SCRCPY_LIBRARY", path)
}

func TestAndroidDisplayNavigation(t *testing.T) {
	home := scrcpy.Display{ID: 0, TasksKnown: true}
	first := scrcpy.Display{ID: 15, TasksKnown: true, App: "example.first", TaskID: 18}
	next := scrcpy.Display{ID: 21, TasksKnown: true, App: "example.next", TaskID: 23}
	empty := scrcpy.Display{ID: 21, TasksKnown: true}
	mirror := androidMirror{}
	if id := mirror.updateDisplays([]scrcpy.Display{home, first}); id != 0 {
		t.Fatal("pre-existing display stole focus")
	}
	mirror.display, mirror.history = 15, []int{0}
	if id := mirror.updateDisplays([]scrcpy.Display{home, first, empty}); id != 15 {
		t.Fatal("empty display stole focus")
	}
	if id := mirror.updateDisplays([]scrcpy.Display{home, first, next}); id != 21 {
		t.Fatal("did not follow the app opening on a new display")
	}
	mirror.display, mirror.history = 21, []int{0, 15}
	mirror.pinned = true
	if id := mirror.updateDisplays([]scrcpy.Display{home, first, {ID: 21}}); id != 21 || mirror.displays[2].App != next.App {
		t.Fatal("a failed task scan lost the active app tab")
	}
	if id := mirror.updateDisplays([]scrcpy.Display{home, first, empty}); id != 15 {
		t.Fatal("did not return to the previous app after exit")
	}
	if id := mirror.updateDisplays([]scrcpy.Display{home}); id != 0 {
		t.Fatal("did not skip a removed previous display")
	}
}

func TestAndroidFollowsNewAppWithLauncherFocus(t *testing.T) {
	home := scrcpy.Display{ID: 0, Focused: true, TasksKnown: true}
	app := scrcpy.Display{ID: 15, TasksKnown: true}
	mirror := androidMirror{}
	scan := func(want int, displays ...scrcpy.Display) {
		t.Helper()
		if got := mirror.updateDisplays(displays); got != want {
			t.Fatalf("selected %d, want %d for %+v", got, want, displays)
		}
		mirror.display = want
	}
	scan(0, home)
	scan(0, home, app) // MuMu preallocates an empty display.
	app.App = "example.app"
	app.Inactive = true
	scan(0, home, app) // The tab is selectable before the display is active.
	app.Inactive = false
	scan(15, home, app)
	home.Focused = false // One scan has no global focus information.
	scan(15, home, app)
	home.Focused = true
	scan(15, home, app)
	scan(0, home)
	app.ID = 18
	scan(18, home, app) // Display and task appear together.
}

func TestAndroidFollowsFocusAcrossExistingDisplays(t *testing.T) {
	home, app := scrcpy.Display{ID: 0}, scrcpy.Display{ID: 15, App: "example.app", Focused: true}
	mirror := androidMirror{}
	scan := func(want int) {
		t.Helper()
		got := mirror.updateDisplays([]scrcpy.Display{home, app})
		if got != want {
			t.Fatalf("proposed display %d, want %d", got, want)
		}
		mirror.display = got
	}
	scan(0) // The host tab opens the built-in screen.
	home.Focused, app.Focused = true, false
	scan(0)
	mirror.pinned = true
	home.Focused, app.Focused = false, true
	scan(0)
	if id := mirror.updateDisplays([]scrcpy.Display{app}); id != 15 || mirror.pinned {
		t.Fatal("disappearing pinned screen did not recover to the active display")
	}
}
