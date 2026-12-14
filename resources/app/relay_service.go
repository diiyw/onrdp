package app

import (
	"bytes"
	"compress/flate"
	"context"
	"errors"
	"os"
	"time"

	"onrdp/internal/i18n"
	"onrdp/internal/rdpclient"
	"onrdp/internal/relay"
	"onrdp/internal/store"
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
	cfg := desktopConfig(h, settings)
	trust := make(chan bool, 1)
	cfg.Dial = relayJumpDialer(h.SSHJump, keyDir, conn, trust)
	cfg.Clipboard = relayClipboard(h, settings)
	switch h.Protocol {
	case store.RustDesk:
		client = newRustDeskClient(wake, h.RustDeskNetwork, h.RustDeskQuality)
	case store.Android:
		var err error
		client, err = newRelayAndroid(h, wake, cfg.Clipboard)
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

	ticker := time.NewTicker(time.Second / 30)
	defer ticker.Stop()
	writer := newRelayFrameWriter()
	defer writer.compressor.Close()
	android, _ := client.(*relayAndroid)
	state := rdpclient.StateIdle
	for {
		select {
		case <-ctx.Done():
			return
		case event := <-inputs:
			if event.Kind == "jump-trust" {
				select {
				case trust <- event.Down:
				default:
				}
				continue
			}
			applyRelayInput(client, event, cfg.Clipboard)
		case now := <-ticker.C:
			select {
			case <-pending:
			default:
				if android == nil || !android.pollDue(now) {
					continue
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
			if status.State != state {
				state = status.State
				message := "connecting"
				if state == rdpclient.StateConnected {
					message = "connected"
				}
				if err := conn.Send(relay.Update{State: message}); err != nil {
					return
				}
			}
			if clipboard, ok := client.TakeClipboard(); ok && len(clipboard) <= relay.MaxTextBytes {
				if err := conn.Send(relay.Update{Clipboard: &clipboard}); err != nil {
					return
				}
			}
			regions, w, h, generation := client.Flush()
			if len(regions) != 0 {
				if !relay.ValidSize(w, h) {
					_ = sendRelayClosed(conn, i18n.NewError("中转会话的画面尺寸超出限制"))
					return
				}
				if err := writer.send(conn, regions, w, h, generation); err != nil {
					return
				}
			}
			if android != nil && android.subscribed && android.syncInputFocus(conn) != nil {
				return
			}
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
	case "resize":
		if relay.ValidSize(event.X, event.Y) {
			client.ResizeDesktop(event.X, event.Y)
		}
	}
}

type relayFrameWriter struct {
	compressed bytes.Buffer
	compressor *flate.Writer
}

func newRelayFrameWriter() *relayFrameWriter {
	writer := &relayFrameWriter{}
	writer.compressor, _ = flate.NewWriter(&writer.compressed, flate.BestSpeed)
	return writer
}

func (w *relayFrameWriter) send(conn *relay.Conn, regions []rdpclient.Region, width, height int, generation uint64) error {
	update := relay.Update{Width: width, Height: height, Generation: generation}
	for _, region := range regions {
		stride := region.Width * 4
		rows := relay.FrameChunkBytes / stride
		for y := 0; y < region.Height; y += rows {
			height := min(rows, region.Height-y)
			data := region.Pixels[y*stride : (y+height)*stride]
			w.compressed.Reset()
			w.compressor.Reset(&w.compressed)
			_, _ = w.compressor.Write(data)
			_ = w.compressor.Close()
			tile := relay.Frame{X: region.X, Y: region.Y + y, Width: region.Width, Height: height, Data: data}
			if w.compressed.Len() < len(data) {
				tile.Data, tile.Compressed = w.compressed.Bytes(), true
			}
			update.Frame = &tile
			if err := conn.Send(update); err != nil {
				return err
			}
		}
	}
	return nil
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
