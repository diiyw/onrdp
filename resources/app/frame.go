package app

import (
	"image"
	"strconv"
	"strings"

	"github.com/onix-engine/onix/graphics"
	"github.com/onix-engine/onix/input"
	htmlui "github.com/onix-engine/onix/ui/html"
	"golang.org/x/image/draw"

	"onrdp/internal/rdpclient"
)

// framePath is the address the page's <img> uses for the remote desktop. A
// version query distinguishes texture identities, so a resize can re-point the
// image without mutating a sprite the renderer already retained.
// The name has no slash or extension on purpose: the build-time resource
// scanner then leaves it alone, while the runtime provider resolves it.
const framePath = "rdp-frame"

// fitSessionFrame matches the centered object-fit:contain used by rdp-frame.
func fitSessionFrame(bounds htmlui.Rect, width, height int) (scale, offsetX, offsetY float32, ok bool) {
	if bounds.Width <= 0 || bounds.Height <= 0 || width <= 0 || height <= 0 {
		return 0, 0, 0, false
	}
	scale = min(bounds.Width/float32(width), bounds.Height/float32(height))
	drawnWidth, drawnHeight := float32(width)*scale, float32(height)*scale
	return scale, (bounds.Width - drawnWidth) * .5, (bounds.Height - drawnHeight) * .5, true
}

// Position the native IME in window coordinates, including letterboxing.
// Only the caret moves, so the OS keeps the current composition intact.
func (m *Mod) sessionCaretRect() (input.TextInputRect, bool) {
	if m.page != "rdp" || m.status.State != rdpclient.StateConnected || m.confirm != "" || m.picker != nil {
		return input.TextInputRect{}, false
	}
	bounds, ok := m.node("rdp-frame").Bounds()
	if !ok {
		return input.TextInputRect{}, false
	}
	scale, offsetX, offsetY, ok := fitSessionFrame(bounds, m.frame.width, m.frame.height)
	if !ok {
		return input.TextInputRect{}, false
	}
	var x, y, height float32
	switch {
	case m.ssh != nil:
		cursor := m.ssh.CursorPosition()
		x = float32(sshPadding+cursor.X*sshCellWidth) * scale
		y = float32(sshPadding+cursor.Y*sshCellHeight) * scale
		height = sshCellHeight * scale
	case m.isAndroid():
		rect := m.androidInputFocus()
		if rect.Empty() {
			return input.TextInputRect{}, false
		}
		x, y = float32(rect.Min.X)*scale, float32(rect.Min.Y)*scale
		height = float32(rect.Dy()) * scale
		if rect.Dx() > 1 {
			// Only the field bounds are known. Use the start of its first
			// line rather than covering an entire multiline editor.
			x += min(6, float32(rect.Dx())*scale/2)
			height = min(height, 24)
		} else if rect.Dy() == 1 {
			// A tap is a point in the middle of the line.
			height = min(18, float32(m.frame.height)*scale)
			y = min(max(0, y-height/2), float32(m.frame.height)*scale-height)
		}
	default:
		return input.TextInputRect{}, false
	}
	return input.TextInputRect{X: bounds.X + offsetX + x, Y: bounds.Y + offsetY + y, Width: 1, Height: max(1, height)}, true
}

// frameTexture owns the texture the page's image element displays, and doubles
// as the surface's image provider. Any other source falls through to the
// project provider, which keeps the bundled icons working.
type frameTexture struct {
	appIcons   map[string]*graphics.Texture
	previews   map[string]*graphics.Texture
	previous   htmlui.ImageProvider
	texture    *graphics.Texture
	buffer     []byte
	display    rdpclient.DisplayBuffer
	updates    [rdpclient.MaxFrameRegions]graphics.TextureRegionUpdate
	width      int
	height     int
	version    uint64
	generation uint64
	tabID      string
}

// ResolveHTMLImage satisfies the engine's HTML image provider contract. Width
// and height are the laid-out CSS size and are ignored: the texture keeps the
// remote framebuffer's resolution and the page scales it with object-fit.
func (f *frameTexture) ResolveHTMLImage(source string, width, height float32) (*graphics.Texture, bool) {
	path, _, _ := strings.Cut(source, "?")
	if path == framePath {
		return f.texture, f.texture != nil
	}
	if icon := f.appIcons[source]; icon != nil {
		return icon, true
	}
	if preview := f.previews[source]; preview != nil {
		return preview, true
	}
	if f.previous != nil {
		return f.previous.ResolveHTMLImage(source, width, height)
	}
	return nil, false
}

// Take a small, in-memory snapshot before a background tab drops its frame.
// The launcher owns these textures, even when a tab moves to another window.
func (f *frameTexture) capturePreview(frame *frameTexture) string {
	w, h := frame.width, frame.height
	if w < 1 || h < 1 || len(frame.buffer) != w*h*4 {
		return ""
	}
	src := &image.RGBA{Pix: frame.buffer, Stride: w * 4, Rect: image.Rect(0, 0, w, h)}
	scale := min(1, 320/float64(w), 168/float64(h))
	dst := image.NewRGBA(image.Rect(0, 0, max(1, int(float64(w)*scale)), max(1, int(float64(h)*scale))))
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
	if f.previews == nil {
		f.previews = make(map[string]*graphics.Texture)
	}
	source := "session-preview?tab=" + frame.tabID + "&v=" + strconv.FormatUint(frame.version, 10)
	f.previews[source] = graphics.TextureFromSharedImage(dst, graphics.TextureOptions{Usage: graphics.ResourceUsageDefault})
	return source
}

func (f *frameTexture) releasePreview(source string) {
	if tex := f.previews[source]; tex != nil {
		tex.Dispose()
		delete(f.previews, source)
	}
}

func (f *frameTexture) appIconSource(pkg string, pixels *image.RGBA) string {
	source := "android-app-icon?tab=" + f.tabID + "&pkg=" + pkg
	if f.appIcons == nil {
		f.appIcons = make(map[string]*graphics.Texture)
	}
	if f.appIcons[source] == nil {
		f.appIcons[source] = graphics.TextureFromImage(pixels, graphics.TextureOptions{Usage: graphics.ResourceUsageDefault})
	}
	return source
}

func (f *frameTexture) releaseAppIcons() {
	for _, icon := range f.appIcons {
		icon.Dispose()
	}
	clear(f.appIcons)
}

// Source is the image address for the current texture. It changes exactly when
// the texture object changes, never for in-place pixel updates.
func (f *frameTexture) Source() string {
	if f.tabID != "" {
		return framePath + "?tab=" + f.tabID + "&v=" + strconv.FormatUint(f.version, 10)
	}
	if f.version == 0 {
		return framePath
	}
	return framePath + "?v=" + strconv.FormatUint(f.version, 10)
}

// Apply publishes new framebuffer regions and reports whether the texture
// object was replaced, in which case the caller must re-point the image source.
func (f *frameTexture) Apply(regions []rdpclient.Region, width, height int, generation uint64) bool {
	if width <= 0 || height <= 0 {
		return false
	}
	newPixels := len(f.display.Pixels) > 0 && (len(f.buffer) == 0 || &f.display.Pixels[0] != &f.buffer[0])
	if f.texture == nil || newPixels || f.width != width || f.height != height || f.generation != generation {
		return f.rebuild(width, height, generation, regions)
	}
	if len(regions) == 0 {
		return false
	}
	previous := f.texture
	for len(regions) > 0 {
		count := min(len(regions), len(f.updates))
		updates := f.updates[:0]
		for _, region := range regions[:count] {
			if !validRegion(region, width, height) {
				continue
			}
			updates = append(updates, graphics.TextureRegionUpdate{
				X: region.X, Y: region.Y, Width: region.Width, Height: region.Height, Pixels: region.Pixels,
			})
		}
		// Onix consumes CPU and driver uploads before returning. No borrowed
		// pixels survive this call or grow a queue of historical frames.
		if err := f.texture.UpdateRegions(updates); err != nil {
			// Onix updates the shared CPU buffer before uploading. Recreate
			// the texture so the next draw retries the complete frame.
			f.releaseTexture()
			f.restoreTexture()
		}
		clear(updates)
		regions = regions[count:]
	}
	return f.texture != previous
}

func validRegion(region rdpclient.Region, width, height int) bool {
	return region.X >= 0 && region.Y >= 0 && region.Width > 0 && region.Height > 0 &&
		region.X <= width && region.Y <= height &&
		region.Width <= width-region.X && region.Height <= height-region.Y &&
		len(region.Pixels) == region.Width*region.Height*4
}

// rebuild replaces the texture after a resize or reconnect. A reactivated
// session is repainted by the server, but seeding the regions that arrived with
// the new generation avoids a black flash in the meantime.
func (f *frameTexture) rebuild(width, height int, generation uint64, regions []rdpclient.Region) bool {
	// Dispose the old texture before reusing its shared CPU pixels.
	f.releaseTexture()
	size := width * height * 4
	if len(f.display.Pixels) == size {
		// The window thread already filled the whole image. In particular,
		// reconnecting at the same size must not clear those pixels.
		f.buffer = f.display.Pixels
		regions = nil
	} else if cap(f.buffer) != size {
		f.buffer = make([]byte, size)
	} else {
		f.buffer = f.buffer[:size]
		clear(f.buffer)
	}
	for _, region := range regions {
		if !validRegion(region, width, height) {
			continue
		}
		rowBytes := region.Width * 4
		for row := 0; row < region.Height; row++ {
			dstOffset := ((region.Y+row)*width + region.X) * 4
			srcOffset := row * rowBytes
			copy(f.buffer[dstOffset:dstOffset+rowBytes], region.Pixels[srcOffset:srcOffset+rowBytes])
		}
	}
	f.width, f.height, f.generation = width, height, generation
	f.restoreTexture()
	return true
}

func (f *frameTexture) releaseTexture() {
	if f.texture != nil {
		f.texture.Dispose()
		f.texture = nil
	}
}

func (f *frameTexture) restoreTexture() {
	if f.texture != nil || len(f.buffer) == 0 {
		return
	}
	width, height := f.width, f.height
	f.texture = graphics.TextureFromSharedImage(&image.RGBA{
		Pix:    f.buffer,
		Stride: width * 4,
		Rect:   image.Rect(0, 0, width, height),
	}, graphics.TextureOptions{Usage: graphics.ResourceUsageDefault})
	f.version++
}

// Dispose releases the GPU texture when the module shuts down.
func (f *frameTexture) Dispose() {
	for source := range f.previews {
		f.releasePreview(source)
	}
	f.releaseAppIcons()
	f.dropFrame()
}

func (f *frameTexture) dropFrame() {
	f.releaseTexture()
	f.display = rdpclient.DisplayBuffer{}
	f.buffer = nil
	clear(f.updates[:])
	f.width, f.height, f.generation = 0, 0, 0
}
