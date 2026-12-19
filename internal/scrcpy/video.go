package scrcpy

import (
	"fmt"
	"image"
)

// VideoDecoders belongs to one RustDesk session. Only advertise codecs whose
// local decoder opened successfully. No Android tools or ADB are required.
type VideoDecoders struct {
	AVC, HEVC  *Decoder
	active     *Decoder
	generation uint64
}

func OpenVideoDecoders() *VideoDecoders {
	v := &VideoDecoders{}
	v.AVC, _ = OpenVideoDecoder(false)
	v.HEVC, _ = OpenVideoDecoder(true)
	return v
}

func (v *VideoDecoders) Close() {
	for _, d := range []*Decoder{v.AVC, v.HEVC} {
		if d != nil {
			d.Close()
		}
	}
}

func (v *VideoDecoders) Decode(packet VideoPacket, previous []byte) (image.RGBA, string, error) {
	d := v.AVC
	if packet.HEVC {
		d = v.HEVC
	}
	if d == nil {
		return image.RGBA{}, "", fmt.Errorf("unavailable video decoder")
	}
	if v.active != nil && (v.active != d || v.generation != packet.Generation) {
		if err := d.Reset(); err != nil {
			return image.RGBA{}, "", err
		}
	}
	v.active, v.generation = d, packet.Generation
	frame, backend, err := d.Decode(packet.Data, previous)
	if err != nil && d.UseSoftware() == nil {
		frame, backend, err = d.Decode(packet.Data, previous)
	}
	return frame, backend, err
}
