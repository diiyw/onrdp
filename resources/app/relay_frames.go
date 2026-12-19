package app

import (
	"bytes"
	"compress/flate"
	"image"
	"image/jpeg"

	"onrdp/internal/rdpclient"
	"onrdp/internal/relay"
)

type relayTile struct {
	region              int
	x, y, width, height int
}

type relayFrameWriter struct {
	motion     *relayMotion
	tiles      []relayTile
	previous   *image.RGBA
	generation uint64
	packed     []byte
	compressed bytes.Buffer
	compressor *flate.Writer
}

func newRelayFrameWriter() *relayFrameWriter {
	writer := &relayFrameWriter{}
	writer.compressor, _ = flate.NewWriter(&writer.compressed, flate.BestSpeed)
	return writer
}

// Limit the extra comparison buffer to 64 MiB per session. Larger screens
// still benefit from binary transfer and image compression.
const maxComparedPixels = 4096 * 4096

func (w *relayFrameWriter) send(conn *relay.Conn, regions []rdpclient.Region, width, height int, generation uint64) error {
	return w.writeRegions(regions, width, height, generation, conn.SupportsBinaryTiles(), conn.SendTile)
}

func (w *relayFrameWriter) writeRegions(regions []rdpclient.Region, width, height int, generation uint64, binaryTiles bool, send func(relay.Update) error) error {
	update := relay.Update{Width: width, Height: height, Generation: generation}
	bounds := image.Rect(0, 0, width, height)
	reset := w.previous == nil || w.previous.Rect != bounds || generation != w.generation
	if reset {
		if w.motion != nil {
			w.motion.stop()
		}
		w.previous = nil
		if binaryTiles && width*height <= maxComparedPixels {
			w.previous = image.NewRGBA(bounds)
		}
		w.generation = generation
	}
	w.tiles = w.tiles[:0]
	for i, r := range regions {
		if !binaryTiles {
			// Preserve the original strip size for JSON-only viewers.
			rows := relay.FrameChunkBytes / (r.Width * 4)
			for y := 0; y < r.Height; y += rows {
				w.tiles = append(w.tiles, relayTile{i, 0, y, r.Width, min(rows, r.Height-y)})
			}
			continue
		}
		w.plan(i, r, reset)
	}
	if !reset && w.motion != nil {
		if handled, err := w.writeMotion(regions, send); handled {
			return err
		}
	}
	for i, t := range w.tiles {
		r := regions[t.region]
		tile := relay.Frame{X: r.X + t.x, Y: r.Y + t.y, Width: t.width, Height: t.height, More: binaryTiles && i+1 < len(w.tiles)}
		pixels := w.pack(r, t.x, t.y, t.width, t.height)
		w.encode(&tile, pixels, binaryTiles)
		update.Frame = &tile
		if err := send(update); err != nil {
			return err
		}
	}
	return nil
}

// RustDesk supplies complete frames. RDP and VNC can also report large
// rectangles containing only a few changed blocks. Join consecutive changed
// blocks in each band to avoid a separate compressed packet for each block.
func (w *relayFrameWriter) plan(index int, r rdpclient.Region, reset bool) {
	const block = 64
	for y := 0; y < r.Height; y += block {
		rows := min(block, r.Height-y)
		start := -1
		for x := 0; x < r.Width; x += block {
			n := min(block, r.Width-x)
			changed := reset || !w.unchanged(r, x, y, n, rows)
			if start >= 0 && (!changed || (x+n-start)*rows*4 > relay.FrameChunkBytes) {
				w.tiles = append(w.tiles, relayTile{index, start, y, x - start, rows})
				start = -1
			}
			if changed && start < 0 {
				start = x
			}
		}
		if start >= 0 {
			w.tiles = append(w.tiles, relayTile{index, start, y, r.Width - start, rows})
		}
	}
}

func (w *relayFrameWriter) unchanged(r rdpclient.Region, x, y, width, height int) bool {
	for row := y; row < y+height; row++ {
		src := (row*r.Width + x) * 4
		dst := w.previous.PixOffset(r.X+x, r.Y+row)
		if !bytes.Equal(r.Pixels[src:src+width*4], w.previous.Pix[dst:dst+width*4]) {
			return false
		}
	}
	return true
}

func (w *relayFrameWriter) pack(r rdpclient.Region, x, y, width, height int) []byte {
	length := width * height * 4
	data := r.Pixels[y*r.Width*4:][:length]
	if width != r.Width {
		if cap(w.packed) < length {
			w.packed = make([]byte, length)
		}
		data = w.packed[:length]
		for row := range height {
			offset := ((y+row)*r.Width + x) * 4
			copy(data[row*width*4:(row+1)*width*4], r.Pixels[offset:])
		}
	}
	if w.previous != nil {
		for row := range height {
			dst := w.previous.PixOffset(r.X+x, r.Y+y+row)
			copy(w.previous.Pix[dst:dst+width*4], data[row*width*4:])
		}
	}
	return data
}

func (w *relayFrameWriter) encode(tile *relay.Frame, pixels []byte, binaryTiles bool) {
	tile.Data = pixels
	if len(pixels) < 64 {
		return
	}
	w.compressed.Reset()
	if binaryTiles && photographic(pixels) {
		img := image.RGBA{Pix: pixels, Stride: tile.Width * 4, Rect: image.Rect(0, 0, tile.Width, tile.Height)}
		if img.Opaque() {
			err := jpeg.Encode(&w.compressed, &img, &jpeg.Options{Quality: 85})
			if err == nil && w.compressed.Len() < len(pixels) {
				tile.Data, tile.JPEG = w.compressed.Bytes(), true
				return
			}
			w.compressed.Reset()
		}
	}
	w.compressor.Reset(&w.compressed)
	_, _ = w.compressor.Write(pixels)
	_ = w.compressor.Close()
	if w.compressed.Len() < len(pixels) {
		tile.Data, tile.Compressed = w.compressed.Bytes(), true
	}
}

// Sample neighboring colors. Keep small edits and tiles dominated by flat
// colors (menus, text and other desktop UI) on the lossless path.
func photographic(pixels []byte) bool {
	if len(pixels) < 64*64*4 {
		return false
	}
	// A two-color pattern can have many edges but compresses particularly
	// well without loss. Estimate palette diversity with a small fixed table.
	var seen [256]bool
	colors, edges, samples := 0, 0, 0
	for i := 4; i < len(pixels); i += 17 * 4 {
		bucket := pixels[i] + 3*pixels[i+1] + 7*pixels[i+2]
		if !seen[bucket] {
			seen[bucket] = true
			colors++
		}
		dr := int(pixels[i]) - int(pixels[i-4])
		dg := int(pixels[i+1]) - int(pixels[i-3])
		db := int(pixels[i+2]) - int(pixels[i-2])
		if dr*dr+dg*dg+db*db > 64 {
			edges++
		}
		samples++
	}
	return colors >= 24 && edges*3 > samples
}
