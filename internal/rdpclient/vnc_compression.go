package rdpclient

/*
#cgo LDFLAGS: -lz
#include <stdlib.h>
#include <zlib.h>

// Tight and ZRLE flush at rectangle boundaries without ending the stream.
// Keep the dictionary in C, and never retain a Go buffer between calls.
static z_stream *rfb_open(void) {
    z_stream *z = calloc(1, sizeof(*z));
    if (z && inflateInit(z) != Z_OK) { free(z); return NULL; }
    return z;
}
static int rfb_inflate(z_stream *z, unsigned char *src, int n, unsigned char *dst, int size) {
    z->next_in = src;
    z->avail_in = n;
    z->next_out = dst;
    z->avail_out = size;
    int rc = inflate(z, Z_SYNC_FLUSH);
    z->next_in = z->next_out = NULL;
    if ((rc != Z_OK && rc != Z_STREAM_END) || z->avail_in || !z->avail_out) return -1;
    return size - z->avail_out;
}
*/
import "C"

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/draw"
	"image/jpeg"
	"io"
	"unsafe"
)

var errVNCData = errors.New("VNC: invalid compressed rectangle")

type vncCompression struct {
	streams       [5]*C.z_stream // four Tight dictionaries and one independent ZRLE dictionary
	input, output []byte
}

func (z *vncCompression) reset(i int) {
	if stream := z.streams[i]; stream != nil {
		C.inflateEnd(stream)
		C.free(unsafe.Pointer(stream))
		z.streams[i] = nil
	}
}

func (z *vncCompression) close() {
	for i := range z.streams {
		z.reset(i)
	}
	z.input, z.output = nil, nil
}

func (z *vncCompression) read(r io.Reader, n int) ([]byte, error) {
	if n < 1 || n > 160<<20 {
		return nil, errVNCData
	}
	if cap(z.input) < n {
		z.input = make([]byte, n)
	}
	b := z.input[:n]
	_, err := io.ReadFull(r, b)
	return b, err
}

func (z *vncCompression) unpack(r io.Reader, i, n, limit int) ([]byte, error) {
	if n > limit+limit/16+65536 {
		return nil, errVNCData
	}
	src, err := z.read(r, n)
	if err != nil {
		return nil, err
	}
	if z.streams[i] == nil {
		z.streams[i] = C.rfb_open()
		if z.streams[i] == nil {
			return nil, errVNCData
		}
	}
	// One extra byte detects data beyond the rectangle without losing the flush marker.
	if cap(z.output) < limit+1 {
		z.output = make([]byte, limit+1)
	}
	size := C.rfb_inflate(z.streams[i], (*C.uchar)(unsafe.Pointer(&src[0])), C.int(n), (*C.uchar)(unsafe.Pointer(&z.output[0])), C.int(limit+1))
	if size < 0 {
		return nil, errVNCData
	}
	return z.output[:size], nil
}

// All negotiated formats are little-endian. The 24-bit format omits the
// fourth padding byte for both Tight TPIXEL and ZRLE CPIXEL.
func (f vncPixelFormat) compactBytes() int { return min(3, int(f.bitsPerPixel)/8) }

type vncColor = [4]byte

func (f vncPixelFormat) color(b []byte) vncColor {
	if f.bitsPerPixel == 32 {
		return vncColor{b[0], b[1], b[2], 255}
	}
	v := uint16(b[0])
	if f.bitsPerPixel == 16 {
		v = binary.LittleEndian.Uint16(b)
	}
	p := vncColor{0, 0, 0, 255}
	for i, m := range f.maximum {
		p[i] = byte(((v >> f.shift[i]) & uint16(m)) * 255 / uint16(m))
	}
	return p
}

func compactLength(r io.Reader) (int, error) {
	var b [1]byte
	n := 0
	for shift := 0; shift <= 14; shift += 7 {
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return 0, err
		}
		if shift == 14 || b[0] < 128 {
			return n | int(b[0])<<shift, nil
		}
		n |= int(b[0]&127) << shift
	}
	return 0, errVNCData
}

func (z *vncCompression) tight(r io.Reader, f vncPixelFormat, dst []byte, w, h int) error {
	var b [1]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return err
	}
	control := b[0]
	for i := 0; i < 4; i++ {
		if control&(1<<i) != 0 {
			z.reset(i)
		}
	}
	mode := control >> 4
	cpp := f.compactBytes()
	switch mode {
	case 8:
		data, err := z.read(r, cpp)
		if err != nil {
			return err
		}
		p := f.color(data)
		for i := 0; i < len(dst); i += 4 {
			copy(dst[i:], p[:])
		}
		return nil
	case 9:
		n, err := compactLength(r)
		if err != nil {
			return err
		}
		data, err := z.read(r, n)
		if err != nil {
			return err
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
		if err != nil || cfg.Width != w || cfg.Height != h {
			return errVNCData
		}
		img, err := jpeg.Decode(bytes.NewReader(data))
		if err != nil {
			return err
		}
		bounds := image.Rect(0, 0, w, h)
		draw.Draw(&image.RGBA{Pix: dst, Stride: w * 4, Rect: bounds}, bounds, img, image.Point{}, draw.Src)
		return nil
	}
	if mode > 7 {
		return errVNCData
	}
	filter := byte(0)
	if mode&4 != 0 {
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return err
		}
		filter = b[0]
	}
	var palette [256]vncColor
	count, row := 0, w*cpp
	switch filter {
	case 0:
	case 1:
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return err
		}
		count = int(b[0]) + 1
		if count < 2 {
			return errVNCData
		}
		colors, err := z.read(r, count*cpp)
		if err != nil {
			return err
		}
		for i := 0; i < count; i++ {
			palette[i] = f.color(colors[i*cpp:])
		}
		row = w
		if count == 2 {
			row = (w + 7) / 8
		}
	case 2:
		if cpp == 1 {
			return errVNCData
		}
	default:
		return errVNCData
	}
	size := row * h
	var data []byte
	var err error
	if size < 12 {
		data, err = z.read(r, size)
	} else {
		n, e := compactLength(r)
		if e != nil {
			return e
		}
		data, err = z.unpack(r, int(mode&3), n, size)
	}
	if err != nil {
		return err
	}
	if len(data) != size {
		return errVNCData
	}
	if filter == 2 {
		f.gradient(data, w, h)
	}
	for y := 0; y < h; y++ {
		line := data[y*row:]
		for x := 0; x < w; x++ {
			var p vncColor
			if count == 0 {
				p = f.color(line[x*cpp:])
			} else {
				var index byte
				if count == 2 {
					index = (line[x/8] >> (7 - x%8)) & 1
				} else {
					index = line[x]
				}
				if int(index) >= count {
					return errVNCData
				}
				p = palette[index]
			}
			copy(dst[(y*w+x)*4:], p[:])
		}
	}
	return nil
}

// Reconstruct in the negotiated component precision before expanding RGB565.
func (f vncPixelFormat) gradient(data []byte, w, h int) {
	cpp := f.compactBytes()
	above := make([][3]int, w)
	for y := 0; y < h; y++ {
		var left, corner [3]int
		for x := 0; x < w; x++ {
			b := data[(y*w+x)*cpp:]
			value := int(binary.LittleEndian.Uint16(b))
			if cpp == 3 {
				value |= int(b[2]) << 16
			}
			out := 0
			for i, maxVal := range f.maximum {
				up := above[x][i]
				m := int(maxVal)
				prediction := min(m, max(0, left[i]+up-corner[i]))
				component := (prediction + (value >> f.shift[i])) & m
				corner[i], above[x][i], left[i] = up, component, component
				out |= component << f.shift[i]
			}
			binary.LittleEndian.PutUint16(b, uint16(out))
			if cpp == 3 {
				b[2] = byte(out >> 16)
			}
		}
	}
}

func (z *vncCompression) zrle(r io.Reader, f vncPixelFormat, dst []byte, w, h int) error {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return err
	}
	// Each 64x64 tile has at most 127 palette entries. A single-pixel
	// plain run consumes a compact pixel and one run length byte.
	tiles := ((w + 63) / 64) * ((h + 63) / 64)
	limit := w*h*(f.compactBytes()+1) + tiles*(1+127*f.compactBytes())
	data, err := z.unpack(r, 4, int(binary.BigEndian.Uint32(header[:])), limit)
	if err != nil {
		return err
	}
	for y := 0; y < h; y += 64 {
		for x := 0; x < w; x += 64 {
			data, err = f.zrleTile(data, dst[4*(y*w+x):], w*4, min(w-x, 64), min(h-y, 64))
			if err != nil {
				return err
			}
		}
	}
	if len(data) != 0 {
		return errVNCData
	}
	return nil
}

func (f vncPixelFormat) zrleTile(data, dst []byte, stride, w, h int) ([]byte, error) {
	if len(data) == 0 {
		return nil, errVNCData
	}
	mode := data[0]
	data = data[1:]
	if (mode > 16 && mode < 128) || mode == 129 {
		return nil, errVNCData
	}
	cpp, count := f.compactBytes(), int(mode&127)
	var palette [127]vncColor
	if len(data) < cpp*count {
		return nil, errVNCData
	}
	for i := 0; i < count; i++ {
		palette[i] = f.color(data)
		data = data[cpp:]
	}
	if mode < 128 {
		bits := 0
		if count > 1 {
			bits = 1
		}
		if count > 2 {
			bits = 2
		}
		if count > 4 {
			bits = 4
		}
		row := (w*bits + 7) / 8
		if count == 0 {
			row = w * cpp
		}
		if len(data) < row*h {
			return nil, errVNCData
		}
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				p := palette[0]
				if count == 0 {
					p = f.color(data[x*cpp:])
				} else if bits != 0 {
					off := x * bits
					index := int(data[off/8]>>(8-bits-off%8)) & ((1 << bits) - 1)
					if index >= count {
						return nil, errVNCData
					}
					p = palette[index]
				}
				copy(dst[y*stride+x*4:], p[:])
			}
			data = data[row:]
		}
		return data, nil
	}
	for pos := 0; pos < w*h; {
		var p vncColor
		run := 1
		extended := true
		if count == 0 {
			if len(data) < cpp {
				return nil, errVNCData
			}
			p = f.color(data)
			data = data[cpp:]
		} else {
			if len(data) == 0 || int(data[0]&127) >= count {
				return nil, errVNCData
			}
			p = palette[data[0]&127]
			extended = data[0]&128 != 0
			data = data[1:]
		}
		for extended {
			if len(data) == 0 {
				return nil, errVNCData
			}
			run += int(data[0])
			if run > w*h-pos {
				return nil, errVNCData
			}
			extended = data[0] == 255
			data = data[1:]
		}
		for end := pos + run; pos < end; pos++ {
			copy(dst[pos/w*stride+pos%w*4:], p[:])
		}
	}
	return data, nil
}
