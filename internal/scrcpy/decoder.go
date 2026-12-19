package scrcpy

import (
	"fmt"
	"image"
	"unsafe"
)

const maxVideoPacket = 32 << 20

type library struct {
	unload    func()
	abi       func() uint32
	open      func() uintptr
	openVideo func(int32, int32) uintptr
	decode    func(uintptr, *byte, int32, **byte, *int32, *int32, *int32) int32
	close     func(uintptr)
}

// Decoder is owned by a single video worker.
type Decoder struct {
	core     *library
	handle   uintptr
	hevc     int32
	software bool
}

// OpenDecoder only needs the bundled FFmpeg library. A relay viewer needs no ADB.
func OpenDecoder() (*Decoder, error) {
	return OpenVideoDecoder(false)
}

// OpenVideoDecoder shares FFmpeg hardware discovery with RustDesk. Libraries
// predating the optional HEVC entry point continue to support H.264.
func OpenVideoDecoder(hevc bool) (*Decoder, error) {
	t, err := decoderTools()
	if err != nil {
		return nil, err
	}
	return t.openDecoder(hevc)
}

func (t Tools) openDecoder(hevc bool) (*Decoder, error) {
	core, err := t.load()
	if err != nil {
		return nil, err
	}
	d := &Decoder{core: core}
	if hevc {
		d.hevc = 1
	}
	if err := d.Reset(); err != nil {
		core.unload()
		return nil, err
	}
	return d, nil
}

// Reset starts an independent display stream without retaining reference frames.
func (d *Decoder) Reset() error {
	var next uintptr
	if d.core.openVideo != nil {
		var software int32
		if d.software {
			software = 1
		}
		next = d.core.openVideo(d.hevc, software)
	} else if d.hevc == 0 && !d.software {
		next = d.core.open()
	}
	if next == 0 {
		return fmt.Errorf("FFmpeg could not open the video decoder")
	}
	if d.handle != 0 {
		d.core.close(d.handle)
	}
	d.handle = next
	return nil
}

// UseSoftware retries a stream once without a GPU device or stale references.
func (d *Decoder) UseSoftware() error {
	if d.software || d.core.openVideo == nil {
		return fmt.Errorf("no further decoder fallback")
	}
	d.software = true
	return d.Reset()
}

func (d *Decoder) Close() {
	d.core.close(d.handle)
	d.core.unload()
}

// Decode copies the frame into reusable Go storage. A nil Pix means FFmpeg is buffering.
func (d *Decoder) Decode(packet, previous []byte) (image.RGBA, string, error) {
	if len(packet) == 0 || len(packet) > maxVideoPacket {
		return image.RGBA{}, "", fmt.Errorf("invalid video packet length %d", len(packet))
	}
	var pixels *byte
	var width, height, stride int32
	code := d.core.decode(d.handle, &packet[0], int32(len(packet)), &pixels, &width, &height, &stride)
	if code == 0 {
		return image.RGBA{}, "", nil
	}
	backends := [...]string{"", "software", "VA-API", "D3D11VA", "VideoToolbox"}
	if code < 0 || code >= int32(len(backends)) {
		return image.RGBA{}, "", fmt.Errorf("FFmpeg decode error %d", code)
	}
	if pixels == nil || width <= 0 || height <= 0 || width > 65535 || height > 65535 || int64(width)*int64(height) > 8192*8192 || stride < width*4 || int64(stride)*int64(height) > 1<<30 {
		return image.RGBA{}, "", fmt.Errorf("invalid decoded frame %dx%d", width, height)
	}
	row := int(width) * 4
	data := unsafe.Slice(pixels, int(stride)*int(height))
	buf := previous
	length := row * int(height)
	if cap(buf) < length {
		buf = make([]byte, length)
	} else {
		buf = buf[:length]
	}
	if row == int(stride) {
		copy(buf, data)
	} else {
		for y := 0; y < int(height); y++ {
			copy(buf[y*row:(y+1)*row], data[y*int(stride):])
		}
	}
	return image.RGBA{Pix: buf, Stride: row, Rect: image.Rect(0, 0, int(width), int(height))}, backends[code], nil
}
