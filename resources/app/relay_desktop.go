package app

import (
	"bytes"
	"compress/flate"
	"context"
	"image"
	"io"
	"maps"
	"sync"

	"onrdp/internal/i18n"
	"onrdp/internal/rdpclient"
	"onrdp/internal/relay"
	"onrdp/internal/scrcpy"
)

type relayDesktop struct {
	ctx    context.Context
	cancel context.CancelFunc
	wake   func()
	input  chan relay.Input
	resize image.Point // last size requested by the window thread

	mu           sync.Mutex
	status       rdpclient.Snapshot
	frame        *image.RGBA
	dirty        image.Rectangle
	scratch      []byte
	regions      [1]rdpclient.Region
	clipboard    string
	hasClipboard bool
	android      *androidTabList // immutable once published to the UI thread
}

func openRelayDesktop(ctx context.Context, peer relay.Peer, id string, wake func(), prompt *jumpKeyPrompt) *relayDesktop {
	ctx, cancel := context.WithCancel(ctx)
	d := &relayDesktop{
		ctx: ctx, cancel: cancel, wake: wake, input: make(chan relay.Input, 128),
		status: rdpclient.Snapshot{State: rdpclient.StateConnecting},
	}
	go d.run(peer, id, prompt)
	return d
}

func (d *relayDesktop) run(peer relay.Peer, id string, prompt *jumpKeyPrompt) {
	defer prompt.request.Store(nil)
	defer d.cancel()
	err := d.receive(peer, id, prompt)
	if err == nil && d.ctx.Err() != nil {
		return
	}
	d.mu.Lock()
	d.status.State, d.status.Error = rdpclient.StateClosed, err
	d.mu.Unlock()
	d.wake()
}

func (d *relayDesktop) receive(peer relay.Peer, id string, prompt *jumpKeyPrompt) error {
	conn, err := peer.Open(d.ctx, id)
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(d.ctx, func() { conn.Close() })
	defer stop()
	go writeRelayInputs(d.ctx, conn, d.input)

	for {
		var update relay.Update
		if err := conn.Receive(&update, relay.MaxPacket); err != nil {
			return relay.ErrConnection
		}
		if update.State == "closed" {
			return relaySessionError(update.Error)
		}
		if update.JumpKey != nil {
			prompt.publish(*update.JumpKey, func(ok bool) { d.send(relay.Input{Kind: "jump-trust", Down: ok}) })
		}
		if err := d.apply(update); err != nil {
			return err
		}
		d.wake()
	}
}

func writeRelayInputs(ctx context.Context, conn *relay.Conn, inputs <-chan relay.Input) {
	for {
		select {
		case <-ctx.Done():
			return
		case event := <-inputs:
			if err := conn.Send(event); err != nil {
				conn.Close()
				return
			}
		}
	}
}

func relaySessionError(message string) error {
	if message == "" {
		return nil
	}
	return i18n.NewError("中转会话已结束（%s）", message)
}

func (d *relayDesktop) apply(update relay.Update) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if tabs := update.AndroidTabs; tabs != nil {
		next := &androidTabList{display: tabs.Active, errorText: tabs.Error}
		if d.android != nil {
			next.apps = d.android.apps
		}
		for _, display := range tabs.Displays {
			next.displays = append(next.displays, scrcpy.Display{ID: display.ID, App: display.App, TaskID: display.TaskID})
		}
		d.android = next
	}
	if app := update.AndroidApp; app != nil && d.android != nil {
		next := *d.android
		next.apps = maps.Clone(next.apps)
		if next.apps == nil {
			next.apps = make(map[string]scrcpy.AppInfo)
		}
		info := scrcpy.AppInfo{Label: app.Label}
		if len(app.Icon) == 48*48*4 {
			info.Icon = &image.RGBA{Pix: app.Icon, Stride: 48 * 4, Rect: image.Rect(0, 0, 48, 48)}
		}
		next.apps[app.Package] = info
		d.android = &next
	}
	if update.State == "connecting" {
		d.status.State = rdpclient.StateConnecting
	} else if update.State == "connected" {
		d.status.State = rdpclient.StateConnected
	}
	if update.Clipboard != nil {
		d.clipboard, d.hasClipboard = *update.Clipboard, true
	}
	tile := update.Frame
	if tile == nil {
		return nil
	}
	w, h := update.Width, update.Height
	if !relay.ValidSize(w, h) || tile.X < 0 || tile.Y < 0 || tile.Width <= 0 || tile.Height <= 0 ||
		tile.X > w || tile.Y > h || tile.Width > w-tile.X || tile.Height > h-tile.Y {
		return relay.ErrConnection
	}
	stride := tile.Width * 4
	length := stride * tile.Height
	if length > relay.FrameChunkBytes {
		return relay.ErrConnection
	}
	pixels := tile.Data
	if tile.Compressed {
		reader := flate.NewReader(bytes.NewReader(tile.Data))
		data, err := io.ReadAll(io.LimitReader(reader, int64(length)+1))
		reader.Close()
		if err != nil {
			return relay.ErrConnection
		}
		pixels = data
	}
	if len(pixels) != length {
		return relay.ErrConnection
	}
	if d.frame == nil || d.status.Width != w || d.status.Height != h || d.status.Generation != update.Generation {
		d.frame = image.NewRGBA(image.Rect(0, 0, w, h))
		d.status.Width, d.status.Height, d.status.Generation = w, h, update.Generation
		d.dirty = d.frame.Bounds()
	}
	for y := range tile.Height {
		offset := d.frame.PixOffset(tile.X, tile.Y+y)
		copy(d.frame.Pix[offset:offset+stride], pixels[y*stride:(y+1)*stride])
	}
	d.dirty = d.dirty.Union(image.Rect(tile.X, tile.Y, tile.X+tile.Width, tile.Y+tile.Height))
	d.status.State = rdpclient.StateConnected
	return nil
}

func (d *relayDesktop) androidTabs() *androidTabList {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.android
}

func (d *relayDesktop) Status() rdpclient.Snapshot {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.status
}

func (d *relayDesktop) Flush() ([]rdpclient.Region, int, int, uint64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	status := d.status
	rect := d.dirty
	if rect.Empty() {
		return nil, status.Width, status.Height, status.Generation
	}
	stride := rect.Dx() * 4
	size := stride * rect.Dy()
	if cap(d.scratch) < size {
		d.scratch = make([]byte, size)
	}
	d.scratch = d.scratch[:size]
	for y := range rect.Dy() {
		offset := d.frame.PixOffset(rect.Min.X, rect.Min.Y+y)
		copy(d.scratch[y*stride:(y+1)*stride], d.frame.Pix[offset:offset+stride])
	}
	d.dirty = image.Rectangle{}
	d.regions[0] = rdpclient.Region{X: rect.Min.X, Y: rect.Min.Y, Width: rect.Dx(), Height: rect.Dy(), Pixels: d.scratch}
	return d.regions[:], status.Width, status.Height, status.Generation
}

func (d *relayDesktop) Close()                   { d.cancel() }
func (d *relayDesktop) Connect(rdpclient.Config) {}

func (d *relayDesktop) send(event relay.Input) {
	if d.ctx.Err() != nil {
		return
	}
	select {
	case d.input <- event:
	default:
		if event.Kind != "move" {
			d.cancel()
			d.mu.Lock()
			d.status.State, d.status.Error = rdpclient.StateClosed, relay.ErrConnection
			d.mu.Unlock()
			d.wake()
		}
	}
}

func (d *relayDesktop) KeyDown(key rdpclient.Key, repeat bool) {
	d.send(relay.Input{Kind: "key", Scan: key.Scancode, Extended: key.Extended, Repeat: repeat, Down: true})
}

func (d *relayDesktop) KeyUp(key rdpclient.Key) {
	d.send(relay.Input{Kind: "key", Scan: key.Scancode, Extended: key.Extended})
}

func (d *relayDesktop) SendSequence(keys []rdpclient.Key) {
	for _, key := range keys {
		d.KeyDown(key, false)
	}
	for i := len(keys) - 1; i >= 0; i-- {
		d.KeyUp(keys[i])
	}
}

func (d *relayDesktop) SendText(text string) {
	if len(text) <= relay.MaxTextBytes {
		d.send(relay.Input{Kind: "text", Text: text})
	}
}

func (d *relayDesktop) MouseMove(x, y int) { d.send(relay.Input{Kind: "move", X: x, Y: y}) }

func (d *relayDesktop) MouseButton(button int, down bool, x, y int) {
	d.send(relay.Input{Kind: "button", X: x, Y: y, Button: button, Down: down})
}

func (d *relayDesktop) Wheel(x, y, steps int, horizontal bool) {
	d.send(relay.Input{Kind: "wheel", X: x, Y: y, Steps: steps, Horizontal: horizontal})
}

func (d *relayDesktop) TakeClipboard() (string, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	text, ok := d.clipboard, d.hasClipboard
	d.clipboard, d.hasClipboard = "", false
	return text, ok
}

func (d *relayDesktop) SetClipboard(text string) {
	if len(text) <= relay.MaxTextBytes {
		d.send(relay.Input{Kind: "clipboard", Text: text})
	}
}

func (d *relayDesktop) ResizeDesktop(width, height int) {
	size := image.Pt(width, height)
	if d.resize == size {
		return
	}
	d.resize = size
	d.send(relay.Input{Kind: "resize", X: width, Y: height})
}
