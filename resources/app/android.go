package app

import (
	"context"
	"image"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/onix-engine/onix/input"
	"github.com/onix-engine/onix/module"

	"onrdp/internal/audio"
	"onrdp/internal/i18n"
	"onrdp/internal/rdpclient"
	"onrdp/internal/relay"
	"onrdp/internal/scrcpy"
	"onrdp/internal/store"
)

type deviceScan struct {
	devices []scrcpy.Device
	err     error
}

type androidPicker struct {
	devices []scrcpy.Device
	err     error
	pending chan deviceScan
	cancel  context.CancelFunc
}

func (m *Mod) refreshAndroidDevices() {
	if m.window == nil || m.android.pending != nil {
		return
	}
	m.android = androidPicker{}
	tools, err := scrcpy.Resolve()
	if err != nil {
		m.android.err = err
		m.renderAndroidDevices()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	results := make(chan deviceScan, 1)
	m.android.pending, m.android.cancel = results, cancel
	m.renderAndroidDevices()
	wake := m.host.RequestRender
	go func() {
		devices, err := tools.Devices(ctx)
		cancel()
		results <- deviceScan{devices, err}
		wake()
	}()
}

func (m *Mod) syncAndroidDevices() {
	select {
	case result := <-m.android.pending:
		m.android = androidPicker{devices: result.devices, err: result.err}
		m.renderAndroidDevices()
	default:
	}
}

func (m *Mod) renderAndroidDevices() {
	list := m.node("android-devices")
	list.Clear()
	for _, device := range m.android.devices {
		label := device.Serial
		switch device.State {
		case "device":
		case "unauthorized":
			label += " · " + m.tr("请在设备上允许 USB 调试")
		case "offline":
			label += " · " + m.tr("离线")
		default:
			label += " · " + device.State
		}
		button := m.node("android-device-template").Clone()
		button.SetAttribute("id", "android-device:"+device.Serial)
		setNode(button, "device-name", device.Model)
		setNode(button, "device-serial", label)
		if device.State != "device" {
			button.SetAttribute("disabled", "")
		}
		list.Append(button)
	}
	message := ""
	switch {
	case m.android.pending != nil:
		message = m.tr("正在查找设备…")
	case m.android.err != nil:
		message = i18n.ErrorText(m.language, m.android.err)
	case len(m.android.devices) == 0:
		message = m.tr("未发现设备。请连接 USB 并允许调试，或输入无线调试地址。")
	}
	m.text("android-status", message)
	m.hide("android-status", message == "")
}

func (m *Mod) selectAndroidDevice(c *module.Context, serial string) {
	for _, device := range m.android.devices {
		if device.Serial != serial || device.State != "device" {
			continue
		}
		m.fields["adb"] = serial
		m.value(c, "field-adb", serial)
		if strings.TrimSpace(m.fields["name"]) == "" {
			m.fields["name"] = device.Model
			m.value(c, "field-name", device.Model)
		}
		// Network devices advertised by ADB can be reconnected by endpoint.
		// USB and mDNS serials must be passed to adb exactly as discovered.
		_, _, err := net.SplitHostPort(serial)
		m.draft.Wireless = err == nil
		m.renderHostProtocol()
		return
	}
}

func (m *Mod) androidVideoOptions() (scrcpy.VideoOptions, error) {
	parse := func(field string) (uint64, error) {
		value := strings.TrimSpace(m.fields[field])
		if value == "" {
			return 0, nil
		}
		return strconv.ParseUint(value, 10, 32)
	}
	bitRate, bitRateErr := parse("android-bitrate")
	fps, fpsErr := parse("android-fps")
	if bitRateErr != nil || fpsErr != nil {
		return scrcpy.VideoOptions{}, i18n.NewError("视频码率和帧率必须为非负整数")
	}
	return scrcpy.VideoOptions{BitRateKbps: uint32(bitRate), MaxFPS: uint32(fps)}, nil
}

// Each Android tab owns its decoder and display navigation.
type androidMirror struct {
	androidTabList
	tabsRevision  uint64
	tools         scrcpy.Tools
	audio         audio.Output
	forwardH264   chan<- scrcpy.VideoPacket
	host          store.Host
	run           *mirrorRun
	scan          chan displayScan
	cancelScan    context.CancelFunc
	scans         sync.WaitGroup
	nextScan      time.Time
	indexed       bool
	lastFocus     int
	retries       int
	retryAfter    time.Time
	starting      bool
	pinned        bool
	decoder       string
	history       []int
	exitError     error
	exits         map[int]*androidAppExit
	details       chan map[string]scrcpy.AppInfo
	cancelDetails context.CancelFunc
	retryDetails  map[string]time.Time
	apkQueue      []string
	apkNames      string
	apkResult     chan string
	cancelAPK     context.CancelFunc
	pixels        []byte
}

type mirrorRun struct {
	cancelledForSwitch bool // UI thread only
	display            int
	width, height      int
	touching           bool
	keysDown           map[input.KeyCode]uint32
	native             *scrcpy.Session
	onTap              func()
	beforeTap          []scrcpy.Display
	launchUntil        time.Time
}

type displayScan struct {
	display    int
	displays   []scrcpy.Display
	err        error
	connectErr error
}

func newAndroidMirror(h store.Host) (*androidMirror, error) {
	tools, err := scrcpy.Resolve()
	if err != nil {
		return nil, err
	}
	return &androidMirror{
		tools: tools, host: h, tabsRevision: 1,
		androidTabList: androidTabList{displays: []scrcpy.Display{{ID: 0}}},
	}, nil
}

func (m *Mod) startAndroid(h store.Host) {
	mirror, err := newAndroidMirror(h)
	if err != nil {
		m.finishAndroid(err)
		return
	}
	mirror.audio.Control = m.sound
	mirror.starting = true
	m.mirror = mirror
	m.openFiles(mirror.tools.Files(h.Address))
	m.status = rdpclient.Snapshot{State: rdpclient.StateConnecting}
	m.route("rdp")
	m.renderDisplays()
	m.mirror.refreshDisplays(m.target.wake)
}

func (m *Mod) finishAndroid(err error) {
	m.status = rdpclient.Snapshot{State: rdpclient.StateClosed, Error: err}
	if m.mirror != nil {
		m.closeFiles()
		m.mirror.close()
		m.mirror = nil
		m.renderToast()
	}
	m.dirty = true
}

// Complete the initial ADB scan even if the user has already switched tabs.
func (tab *connectionTab) startPendingMirror(clipboard bool, wake func()) {
	mirror := tab.mirror
	select {
	case result := <-mirror.scan:
		mirror.scan, mirror.cancelScan = nil, nil
		if result.connectErr != nil {
			tab.status = rdpclient.Snapshot{State: rdpclient.StateClosed, Error: result.connectErr}
			tab.closeFiles()
			mirror.close()
			tab.mirror = nil
			return
		}
		if result.err == nil {
			mirror.display = mirror.updateDisplays(result.displays)
		}
		mirror.startRun(clipboard, wake)
	default:
	}
}

func (m *Mod) startMirrorRun() {
	m.androidTap = image.Rectangle{}
	m.mirror.startRun(m.vault.Settings().Clipboard, m.target.wake)
	m.pressed = [3]bool{}
	m.status = rdpclient.Snapshot{State: rdpclient.StateConnecting}
	m.dirty = true
}

func (mirror *androidMirror) startRun(clipboard bool, wake func()) {
	mirror.retryAfter = time.Time{}
	run := &mirrorRun{display: mirror.display, keysDown: make(map[input.KeyCode]uint32)}
	if run.display == 0 {
		run.onTap = func() {
			home, _ := displayByID(mirror.displays, 0)
			if home.Home {
				mirror.pinned = false
				if time.Now().After(run.launchUntil) {
					run.beforeTap = mirror.displays
				}
				run.launchUntil = time.Now().Add(8 * time.Second)
			}
		}
	}
	mirror.run = run
	target := scrcpy.Target{
		Address: mirror.host.Address, Wireless: mirror.host.Wireless && !mirror.starting,
		DisplayID: run.display, Video: mirror.host.AndroidVideo, ForwardH264: mirror.forwardH264, Audio: mirror.audio,
	}
	mirror.starting = false
	run.native = mirror.tools.Start(target, clipboard, wake)
}

func (m *Mod) selectDisplay(id int) {
	tabs := m.androidTabs()
	if tabs == nil {
		return
	}
	if d, ok := displayByID(tabs.displays, id); id != 0 && (!ok || d.App == "") {
		return
	}
	if client, ok := m.client.(*relayDesktop); ok {
		m.releaseDesktopInput()
		client.send(relay.Input{Kind: "android-display", DisplayID: id})
		m.focusInput = true
		return
	}
	mirror := m.mirror
	if mirror == nil || mirror.starting {
		return
	}
	mirror.pinned = true
	m.focusInput = true
	if mirror.display == id && mirror.run == nil {
		mirror.retries = 0
		m.startMirrorRun()
	} else {
		m.switchAndroidDisplay(id)
	}
}

func (m *Mod) restartMirror() {
	mirror := m.mirror
	if mirror.starting {
		return
	}
	if mirror.run == nil {
		m.startMirrorRun()
		return
	}
	mirror.run.cancelledForSwitch = true
	if mirror.cancelScan != nil {
		mirror.cancelScan()
	}
	m.status.State = rdpclient.StateConnecting
	m.dirty = true
	mirror.run.native.Close()
}

func (mirror *androidMirror) refreshDisplays(wake func()) {
	if mirror == nil || mirror.scan != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	scan := make(chan displayScan, 1)
	mirror.scan, mirror.cancelScan = scan, cancel
	display := mirror.display
	connect := mirror.starting && mirror.host.Wireless
	var beforeTap []scrcpy.Display
	if run := mirror.run; run != nil && !run.cancelledForSwitch && time.Now().Before(run.launchUntil) {
		beforeTap = run.beforeTap
	}
	mirror.scans.Go(func() {
		defer cancel()
		result := displayScan{display: display}
		if connect {
			result.connectErr = mirror.tools.Connect(ctx, mirror.host.Address)
		}
		if result.connectErr == nil {
			if beforeTap != nil {
				result.displays, result.err = mirror.tools.DisplaysAfterLauncherTap(ctx, mirror.host.Address, beforeTap)
			} else {
				result.displays, result.err = mirror.tools.Displays(ctx, mirror.host.Address)
			}
			if result.err == nil {
				focus := mirror.tools.FocusedDisplay(ctx, mirror.host.Address)
				for i := range result.displays {
					result.displays[i].Focused = result.displays[i].ID == focus
				}
			}
		}
		scan <- result
		wake()
	})
}

func (m *Mod) syncMirror() {
	mirror := m.mirror
	if mirror.starting {
		m.startPendingMirror(m.vault.Settings().Clipboard, m.target.wake)
		if m.mirror == nil {
			m.dirty = true
			return
		}
		if mirror.starting {
			return
		}
		m.renderDisplays()
	}
	revision, deadline := mirror.tabsRevision, mirror.nextScan
	if next := mirror.pollDisplays(m.target.wake); next != mirror.display {
		m.switchAndroidDisplay(next)
	}
	if !mirror.retryAfter.IsZero() && !time.Now().Before(mirror.retryAfter) {
		m.startMirrorRun()
	}
	if mirror.nextScan != deadline && m.host.WakeAt != nil {
		m.host.WakeAt(mirror.nextScan)
	}
	mirror.syncAppDetails(m.target.wake)
	if revision != mirror.tabsRevision {
		m.renderDisplays()
		m.dirty = true
	}
	m.syncAndroidAPKs()
	run := mirror.run
	if run == nil {
		return
	}
	done, err := run.native.State()
	if done {
		if mirror.exits[run.display] != nil && !run.cancelledForSwitch {
			// Removing an app display can end the stream before adb replies.
			return
		}
		run.native.Wait()
		mirror.run = nil
		if run.cancelledForSwitch {
			m.startMirrorRun()
		} else if err != nil && run.display != 0 {
			if mirror.retries < 2 {
				mirror.retries++
				mirror.retryAfter = time.Now().Add(time.Duration(mirror.retries) * time.Second)
				m.status = rdpclient.Snapshot{State: rdpclient.StateConnecting}
			} else {
				m.status = rdpclient.Snapshot{State: rdpclient.StateClosed, Error: err}
				m.toolbar.collapsed = false
			}
			m.dirty = true
			m.mirror.refreshDisplays(m.target.wake)
			m.renderDisplays()
		} else if run.display != 0 {
			mirror.pinned = true
			m.switchAndroidDisplay(0)
		} else {
			m.finishAndroid(err)
		}
		return
	}
	if run.cancelledForSwitch {
		return
	}
	if text, ok := run.native.TakeClipboard(); ok && m.host.SetClipboardText != nil {
		m.host.SetClipboardText(text, nil)
	}
	if available := run.native.AudioAvailable(); available != m.status.AudioAvailable {
		m.status.AudioAvailable = available
		m.dirty = true
	}
	pixels, width, height, decoder := run.native.Frame(mirror.pixels)
	if pixels == nil {
		return
	}
	mirror.pixels = pixels
	m.status.Codec, m.status.Received = "H.264", run.native.Received()
	if mirror.decoder != decoder {
		mirror.decoder = decoder
		m.dirty = true
	}
	if width != run.width || height != run.height {
		m.dirty = true
		run.width, run.height = width, height
	}
	m.status.Width, m.status.Height = width, height
	region := rdpclient.Region{Width: width, Height: height, Pixels: pixels}
	m.applySessionFrame([]rdpclient.Region{region}, width, height, 0)
	if m.status.State != rdpclient.StateConnected {
		mirror.retries = 0
		m.status.State = rdpclient.StateConnected
		m.dirty = true
		// A wireless connection has an addressable ADB transport after startup.
		m.mirror.refreshDisplays(m.target.wake)
		m.renderDisplays()
	}
}

func (mirror *androidMirror) close() {
	if mirror.cancelAPK != nil {
		mirror.cancelAPK()
	}
	for _, exit := range mirror.exits {
		exit.cancel()
	}
	if mirror.cancelDetails != nil {
		mirror.cancelDetails()
	}
	if mirror.cancelScan != nil {
		mirror.cancelScan()
	}
	if mirror.run != nil {
		mirror.run.native.Close()
		mirror.run.native.Wait()
	}
	mirror.scans.Wait()
}
