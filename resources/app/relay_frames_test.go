package app

import (
	"bytes"
	"image"
	"math/rand/v2"
	"testing"

	"onrdp/internal/rdpclient"
	"onrdp/internal/relay"
)

func TestRelayChangedBlocks(t *testing.T) {
	writer := newRelayFrameWriter()
	defer writer.compressor.Close()
	viewer := &relayDesktop{}
	// A non-aligned screen too wide for one packet per band.
	const width, height = 2117, 131
	r := rdpclient.Region{Width: width, Height: height, Pixels: make([]byte, width*height*4)}
	send := func(region rdpclient.Region, gen uint64) []image.Rectangle {
		t.Helper()
		var rectangles []image.Rectangle
		more := true
		err := writer.writeRegions([]rdpclient.Region{region}, width, height, gen, true, func(u relay.Update) error {
			f := u.Frame
			if !more || f.JPEG || f.PixelBytes(width, height) == 0 {
				t.Fatal("invalid tile or batch boundary")
			}
			more = f.More
			rectangles = append(rectangles, image.Rect(f.X, f.Y, f.X+f.Width, f.Y+f.Height))
			return viewer.apply(u)
		})
		if err != nil || len(rectangles) > 0 && more || !bytes.Equal(viewer.frame.Pix, r.Pixels) {
			t.Fatalf("screen mismatch: %v, tiles %v", err, rectangles)
		}
		return rectangles
	}
	if len(send(r, 1)) < 3 || len(send(r, 1)) != 0 {
		t.Fatal("expected a complete initial frame followed by no changes")
	}
	r.Pixels[(width*67+2)*4] = 1
	r.Pixels[(width*68+168)*4] = 2
	r.Pixels[len(r.Pixels)-1] = 3
	rects := send(r, 1)
	if len(rects) != 3 || rects[0] != image.Rect(0, 64, 64, 128) || rects[1] != image.Rect(128, 64, 192, 128) || rects[2] != image.Rect(2112, 128, width, height) {
		t.Fatalf("unexpected dirty blocks %v", rects)
	}
	// A packed partial update must also update the comparison buffer.
	patch := rdpclient.Region{X: 17, Y: 29, Width: 79, Height: 71, Pixels: bytes.Repeat([]byte{23}, 79*71*4)}
	for y := range patch.Height {
		dst := ((patch.Y+y)*width + patch.X) * 4
		copy(r.Pixels[dst:dst+patch.Width*4], patch.Pixels[y*patch.Width*4:])
	}
	send(patch, 1)
	if len(send(r, 1)) != 0 || len(send(r, 2)) == 0 {
		t.Fatal("wrong comparison state after partial update or generation change")
	}
}

func TestRelayImageCompression(t *testing.T) {
	writer := newRelayFrameWriter()
	defer writer.compressor.Close()
	rng := rand.New(rand.NewPCG(1, 2))
	const n = 128
	data := make([]byte, n*64*4)
	for i := 0; i < len(data); i += 4 {
		v := byte(rng.Uint32())
		data[i], data[i+1], data[i+2], data[i+3] = v, v, v, 255
	}
	encode := func(binaryTiles bool) relay.Frame {
		t.Helper()
		f := relay.Frame{Width: n, Height: 64}
		writer.encode(&f, data, binaryTiles)
		return f
	}
	d := &relayDesktop{}
	legacy := encode(false)
	if legacy.JPEG || !bytes.Equal(d.decodeTile(&legacy, n, 64), data) {
		t.Fatal("legacy pixels changed")
	}
	f := encode(true)
	if !f.JPEG || len(f.Data) >= len(data)/2 {
		t.Fatal("expected JPEG for a complex opaque tile")
	}
	u := relay.Update{Width: n, Height: 64, Frame: &f}
	if err := d.apply(u); err != nil {
		t.Fatal(err)
	}
	before := bytes.Clone(d.frame.Pix)
	total := 0
	for i, p := range before {
		total += max(int(p), int(data[i])) - min(int(p), int(data[i]))
	}
	if total > len(data)*10 {
		t.Fatal("excessive image error")
	}
	f.Width--
	if d.apply(u) == nil {
		t.Fatal("accepted mismatched JPEG dimensions")
	}
	f.Width++
	f.Data = f.Data[:len(f.Data)/2]
	if d.apply(u) == nil || !bytes.Equal(before, d.frame.Pix) {
		t.Fatal("truncated JPEG affected screen")
	}
	data[3] = 0
	if encode(true).JPEG {
		t.Fatal("discarded alpha")
	}
	for i := range data {
		data[i] = 255
	}
	if encode(true).JPEG {
		t.Fatal("flat UI should stay lossless")
	}
	for i := 0; i < len(data); i += 8 {
		data[i], data[i+1], data[i+2] = 0, 0, 0
	}
	if encode(true).JPEG {
		t.Fatal("a two-color pattern should stay lossless")
	}
}
