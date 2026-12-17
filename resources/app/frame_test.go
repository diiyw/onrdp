package app

import (
	"bytes"
	"errors"
	"testing"

	"github.com/onix-engine/onix/render"
	"onrdp/internal/rdpclient"
)

// frameDriver consumes uploads synchronously just like the render contract.
// Its pixel copy also catches accidental reuse of borrowed Flush memory.
type frameDriver struct {
	render.Driver
	pixels    []byte
	width     int
	created   uint32
	destroyed int
	batches   int
	uploadErr error
}

func (d *frameDriver) CreateTexture(desc render.TextureDescriptor, pixels []byte) (render.TextureHandle, error) {
	d.width = desc.Width
	d.pixels = append(d.pixels[:0], pixels...)
	d.created++
	return render.NewHandle[render.TextureResource](d.created, 1), nil
}

func (d *frameDriver) UpdateTextures(updates []render.TextureUpdate) error {
	d.batches++
	if d.uploadErr != nil {
		return d.uploadErr
	}
	for _, update := range updates {
		r := update.Region
		for row := range r.Height {
			offset := ((r.Y+row)*d.width + r.X) * 4
			copy(d.pixels[offset:offset+r.Width*4], update.Pixels[row*r.Width*4:(row+1)*r.Width*4])
		}
	}
	return nil
}

func (d *frameDriver) DestroyTexture(render.TextureHandle) error {
	d.destroyed++
	return nil
}

func (d *frameDriver) Destroy() {}

func TestFrameUploadReusesMemoryAndConsumesBorrowedPixels(t *testing.T) {
	driver := &frameDriver{}
	device, err := render.NewDevice(driver)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(device.Destroy)
	f := &frameTexture{}
	defer f.Dispose()
	f.Apply(nil, 64, 64, 1)
	if handle, err := f.texture.RenderHandleFor(device); err != nil || !handle.Valid() {
		t.Fatalf("texture was not uploaded: %v", err)
	}
	var regions [rdpclient.MaxFrameRegions]rdpclient.Region
	var pixels [rdpclient.MaxFrameRegions][4]byte
	for i := range regions {
		pixels[i] = [4]byte{byte(i), 23, 42, 255}
		regions[i] = rdpclient.Region{X: i, Y: i, Width: 1, Height: 1, Pixels: pixels[i][:]}
	}
	texture := f.texture
	allocs := testing.AllocsPerRun(1000, func() {
		if f.Apply(regions[:], 64, 64, 1) {
			t.Fatal("update replaced the texture")
		}
	})
	if allocs != 0 {
		t.Fatalf("warm frame upload allocated %g objects", allocs)
	}
	if f.texture != texture || driver.created != 1 {
		t.Fatal("steady uploads created new textures")
	}
	for i, region := range regions {
		offset := (region.Y*64 + region.X) * 4
		if !bytes.Equal(f.buffer[offset:offset+4], pixels[i][:]) ||
			!bytes.Equal(driver.pixels[offset:offset+4], pixels[i][:]) {
			t.Fatal("update did not reach both shared CPU shadow and GPU")
		}
		clear(pixels[i][:]) // the next Flush may immediately reuse these bytes
		if f.buffer[offset+1] != 23 || driver.pixels[offset+1] != 23 {
			t.Fatal("texture retained borrowed pixels")
		}
	}
	for _, update := range f.updates {
		if update.Pixels != nil {
			t.Fatal("upload list retained expired framebuffer pixels")
		}
	}
	if driver.batches != 1001 { // AllocsPerRun includes one warm-up call
		t.Fatalf("uploads used %d batches, want 1001", driver.batches)
	}
}

func TestFrameRetriesFailedUploadFromSharedBuffer(t *testing.T) {
	driver := &frameDriver{uploadErr: errors.New("upload failed")}
	device, err := render.NewDevice(driver)
	if err != nil {
		t.Fatal(err)
	}
	defer device.Destroy()
	f := &frameTexture{}
	defer f.Dispose()
	f.Apply(nil, 2, 2, 1)
	if _, err := f.texture.RenderHandleFor(device); err != nil {
		t.Fatal(err)
	}
	source := f.Source()
	pixels := []byte{12, 34, 56, 255}
	region := rdpclient.Region{X: 1, Y: 1, Width: 1, Height: 1, Pixels: pixels}
	if !f.Apply([]rdpclient.Region{region}, 2, 2, 1) || f.Source() == source {
		t.Fatal("failed upload did not refresh the image source")
	}
	if _, err := f.texture.RenderHandleFor(device); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(driver.pixels[12:], pixels) {
		t.Fatal("recreated texture lost the failed update")
	}
}

func TestFrameResizeReleasesOldTextureAndOversizedPixels(t *testing.T) {
	driver := &frameDriver{}
	device, err := render.NewDevice(driver)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(device.Destroy)
	f := &frameTexture{}
	defer f.Dispose()
	f.Apply(nil, 64, 64, 1)
	if _, err := f.texture.RenderHandleFor(device); err != nil {
		t.Fatal(err)
	}
	old := f.texture
	f.Apply(nil, 8, 8, 2)
	if old.Valid() || driver.destroyed != 1 || cap(f.buffer) != 8*8*4 {
		t.Fatal("resize retained old texture or oversized framebuffer")
	}
}

func TestFrameIgnoresInvalidRegions(t *testing.T) {
	f := &frameTexture{}
	defer f.Dispose()
	invalid := []rdpclient.Region{
		{X: -1, Width: 1, Height: 1, Pixels: []byte{1, 2, 3, 4}},
		{X: 3, Width: 2, Height: 1, Pixels: make([]byte, 8)},
		{Width: 1, Height: 1, Pixels: []byte{1}},
	}
	f.Apply(invalid, 4, 4, 1)
	f.Apply(invalid, 4, 4, 1)
	if !bytes.Equal(f.buffer, make([]byte, 4*4*4)) {
		t.Fatal("invalid region changed framebuffer pixels")
	}
}
