package app

import (
	"context"
	"errors"
	"os"
	"time"

	"onrdp/internal/audio"
	"onrdp/internal/i18n"
	"onrdp/internal/rdpclient"
	"onrdp/internal/relay"
	"onrdp/internal/scrcpy"
	"onrdp/internal/store"
	"onrdp/internal/videoencoder"
)

func relayService(vault *store.Vault, keyDir string, desktop bool) relay.Service {
	supported := func(host store.Host) bool {
		switch host.Protocol {
		case "", "rdp", store.VNC:
			return true
		case store.SSH, store.Android:
			return desktop
		case store.RustDesk:
			return desktop && rustDeskSupported
		default:
			return false
		}
	}
	return relay.Service{
		List: func() relay.Catalog {
			book := vault.Snapshot()
			catalog := relay.Catalog{Groups: book.Groups}
			for _, h := range book.Hosts {
				if supported(h) {
					catalog.Hosts = append(catalog.Hosts, relay.Host{
						ID: h.ID, Name: h.Name, Protocol: h.Protocol, Address: h.Address, Group: h.Group,
						Port: h.Port, Width: h.Width, Height: h.Height,
						Clipboard: relayClipboard(h, book.Settings),
					})
				}
			}
			return catalog
		},
		Prepare: func(id string) (func(context.Context, *relay.Conn), bool) {
			book := vault.Snapshot()
			for _, h := range book.Hosts {
				if h.ID != id || !supported(h) {
					continue
				}
				return func(ctx context.Context, c *relay.Conn) {
					if h.Protocol == store.SSH {
						serveRelaySSH(ctx, c, h, keyDir, book.Settings)
					} else {
						serveRelayDesktop(ctx, c, h, keyDir, book.Settings)
					}
				}, true
			}
			return nil, false
		},
	}
}

func relayClipboard(h store.Host, settings store.Settings) bool {
	return settings.Clipboard && h.Protocol != store.RustDesk && (h.Clipboard || h.Protocol == store.Android)
}

func serveRelayDesktop(parent context.Context, conn *relay.Conn, h store.Host, keyDir string, settings store.Settings) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	pending := make(chan struct{}, 1)
	wake := func() {
		select {
		case pending <- struct{}{}:
		default:
		}
	}
	inputs := make(chan relay.Input, 64)
	go readRelayInputs(ctx, conn, inputs, cancel)
	var client remoteClient
	var video, rustVideo chan scrcpy.VideoPacket
	cfg := desktopConfig(h, settings)
	var sound chan []byte
	cfg.Audio.Disabled = !conn.SupportsAudio()
	if !cfg.Audio.Disabled {
		sound = make(chan []byte, 8)
		cfg.Audio.Forward = sound
		cfg.Audio.Control = audio.NewControl(false)
	}
	trust := make(chan bool, 1)
	cfg.Dial = relayJumpDialer(h.SSHJump, keyDir, conn, trust)
	cfg.Clipboard = relayClipboard(h, settings)
	switch h.Protocol {
	case store.RustDesk:
		client = newRustDeskClient(wake, h.RustDeskNetwork, h.RustDeskQuality)
		if source, ok := client.(interface {
			ForwardVideo(chan<- scrcpy.VideoPacket, bool, bool)
		}); ok && (conn.SupportsH264() || conn.SupportsHEVC()) {
			rustVideo = make(chan scrcpy.VideoPacket)
			source.ForwardVideo(rustVideo, conn.SupportsH264(), conn.SupportsHEVC())
		}
	case store.Android:
		var err error
		if conn.SupportsH264() {
			video = make(chan scrcpy.VideoPacket)
		}
		client, err = newRelayAndroid(h, wake, cfg, video)
		if err != nil {
			_ = sendRelayClosed(conn, err)
			return
		}
	default:
		client = rdpclient.New(wake)
	}
	defer client.Close()
	client.Connect(cfg)
	wake()

	android, _ := client.(*relayAndroid)
	selector, _ := client.(windowsSessionClient)
	var sentPrompt uint64
	var fallback chan struct{}
	if (h.Protocol == "" || h.Protocol == "rdp" || h.Protocol == store.VNC) && conn.SupportsH264() && conn.SupportsBinaryTiles() {
		fallback = make(chan struct{}, 1)
	}
	handleInput := func(event relay.Input) {
		if event.Kind == "audio-mute" && cfg.Audio.Control != nil {
			if cfg.Audio.Control.Muted() != event.Down {
				cfg.Audio.Control.Toggle()
			}
			return
		}
		if event.Kind == "video-fallback" && fallback != nil {
			select {
			case fallback <- struct{}{}:
			default:
			}
			return
		}
		if event.Kind == "jump-trust" {
			select {
			case trust <- event.Down:
			default:
			}
			return
		}
		applyRelayInput(client, event, cfg.Clipboard)
	}

	var tick <-chan time.Time
	var updates <-chan struct{}
	if android != nil {
		// Display switches replace the Android session and must be serialized
		// with video packets, toolbar polling and input.
		ticker := time.NewTicker(time.Second / 30)
		defer ticker.Stop()
		tick = ticker.C
	} else {
		// These clients synchronize their own input. Slow frame compression or
		// QUIC backpressure must not delay a key release or a mouse click.
		updates = pending
		done := make(chan struct{})
		go func(events <-chan relay.Input) {
			defer close(done)
			for {
				select {
				case <-ctx.Done():
					return
				case event := <-events:
					handleInput(event)
				}
			}
		}(inputs)
		inputs = nil
		defer func() { cancel(); <-done }()
	}
	var writer *relayFrameWriter
	var idle *time.Timer
	var idleDeadline <-chan time.Time
	if video == nil {
		writer = newRelayFrameWriter()
		defer writer.compressor.Close()
		if fallback != nil {
			writer.motion = &relayMotion{open: videoencoder.Open, send: conn.SendH264}
			defer writer.motion.stop()
			idle = time.NewTimer(time.Second)
			idle.Stop()
			defer idle.Stop()
		}
	}
	state := rdpclient.StateIdle
	var audioAvailable bool
	for {
		select {
		case <-ctx.Done():
			return
		case <-idleDeadline:
			idleDeadline = nil
			if err := writer.restoreTiles(conn.SendTile); err != nil {
				return
			}
			continue
		case <-fallback:
			idleDeadline = nil
			writer.motion.disabled = true
			if err := writer.restoreTiles(conn.SendTile); err != nil {
				return
			}
			continue
		case pcm := <-sound:
			if err := conn.SendAudio(pcm); err != nil {
				return
			}
			continue
		case packet := <-rustVideo:
			if err := conn.SendVideo(packet.Generation, packet.Data, packet.HEVC); err != nil {
				return
			}
			continue
		case packet := <-video:
			// Send immediately, independent of the pixel update timer.
			android.width, android.height = packet.Width, packet.Height
			android.mirror.retries = 0
			if err := conn.SendH264(android.generation, packet.Data); err != nil {
				return
			}
			continue
		case event := <-inputs:
			handleInput(event)
			continue
		case <-updates:
			// One pending signal coalesces all damage while a write is in flight.
		case now := <-tick:
			select {
			case <-pending:
			default:
				if !android.pollDue(now) {
					continue
				}
			}
		}
		if android != nil && android.subscribed {
			if err := android.syncToolbar(conn); err != nil {
				return
			}
		}
		status := client.Status()
		if status.State == rdpclient.StateClosed {
			_ = sendRelayClosed(conn, status.Error)
			return
		}
		if selector != nil {
			if p := selector.WindowsSessions(); p != nil && p.ID != sentPrompt {
				if !conn.SupportsWindowsSessions() {
					_ = sendRelayClosed(conn, i18n.NewError("请更新观看端以选择 Windows 会话"))
					return
				}
				if err := conn.Send(relay.Update{WindowsSessions: p}); err != nil {
					return
				}
				sentPrompt = p.ID
			}
		}
		if status.State != state || audioAvailable != status.AudioAvailable {
			audioAvailable = status.AudioAvailable
			state = status.State
			message := "connecting"
			if state == rdpclient.StateConnected {
				message = "connected"
			}
			if err := conn.Send(relay.Update{State: message, AudioAvailable: audioAvailable}); err != nil {
				return
			}
		}
		if clipboard, ok := client.TakeClipboard(); ok && len(clipboard) <= relay.MaxTextBytes {
			if err := conn.Send(relay.Update{Clipboard: &clipboard}); err != nil {
				return
			}
		}
		if writer != nil {
			regions, w, h, generation := client.Flush()
			if len(regions) != 0 {
				if !relay.ValidSize(w, h) {
					_ = sendRelayClosed(conn, i18n.NewError("中转会话的画面尺寸超出限制"))
					return
				}
				if err := writer.send(conn, regions, w, h, generation); err != nil {
					return
				}
				if writer.motion != nil && writer.motion.encoder != nil {
					// Retire idle GPU surfaces and refresh desktop text even
					// if the remote stops producing updates completely.
					idle.Reset(time.Until(writer.motion.lastLarge.Add(2 * time.Second)))
					idleDeadline = idle.C
				} else {
					idleDeadline = nil
				}
			}
		}
		if android != nil && android.subscribed && android.syncInputFocus(conn) != nil {
			return
		}
	}
}

func readRelayInputs(ctx context.Context, conn *relay.Conn, inputs chan<- relay.Input, cancel context.CancelFunc) {
	defer cancel()
	for {
		var event relay.Input
		if err := conn.Receive(&event, relay.MaxPacket); err != nil {
			return
		}
		select {
		case inputs <- event:
		case <-ctx.Done():
			return
		}
	}
}

func applyRelayInput(client remoteClient, event relay.Input, clipboard bool) {
	switch event.Kind {
	case "windows-session":
		if selector, ok := client.(windowsSessionClient); ok {
			selector.SelectWindowsSession(event.PromptID, event.Text)
		}
	case "move", "button", "wheel":
		status := client.Status()
		if status.Width <= 0 || status.Height <= 0 {
			return
		}
		x := min(max(event.X, 0), status.Width-1)
		y := min(max(event.Y, 0), status.Height-1)
		switch event.Kind {
		case "move":
			client.MouseMove(x, y)
		case "button":
			if event.Button >= 0 && event.Button < 3 {
				client.MouseButton(event.Button, event.Down, x, y)
			}
		case "wheel":
			client.Wheel(x, y, min(max(event.Steps, -20), 20), event.Horizontal)
		}
	case "key":
		key := rdpclient.Key{Scancode: event.Scan, Extended: event.Extended}
		if event.Scan == 0 || event.Scan > 0xff {
			return
		}
		if event.Down {
			client.KeyDown(key, event.Repeat)
		} else {
			client.KeyUp(key)
		}
	case "text":
		client.SendText(event.Text)
	case "clipboard":
		if clipboard {
			client.SetClipboard(event.Text)
		}
	case "android-focus", "android-tabs", "android-display", "android-close-app", "android-button":
		if android, ok := client.(*relayAndroid); ok {
			android.toolbarInput(event)
		}
	case "video-fallback":
		if source, ok := client.(interface{ DisableVideo() }); ok {
			source.DisableVideo()
		}
	case "resize":
		if relay.ValidSize(event.X, event.Y) {
			client.ResizeDesktop(event.X, event.Y)
		}
	}
}

func sendRelayClosed(conn *relay.Conn, err error) error {
	// Keep paths to private keys and the host-key store on the relay.
	var fileErr *os.PathError
	if errors.As(err, &fileErr) {
		err = fileErr.Err
	}
	update := relay.Update{State: "closed"}
	if err != nil {
		update.Error = err.Error()
	}
	return conn.Send(update)
}
