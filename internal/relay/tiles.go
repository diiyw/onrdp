package relay

import (
	"encoding/binary"
	"io"
)

// Binary tiles share the ordered desktop stream with control updates.
// The prefix counts payload bytes only. Geometry fits in 16 bits because
// both framebuffer dimensions are bounded by MaxFrameDimension.
const (
	tileRaw byte = iota
	tileDeflate
	tileJPEG
)

const tileMore byte = 0x80
const tileHeaderSize = 4 + 8 + 6*2 + 1

func (c *Conn) SendTile(u Update) error {
	f := u.Frame
	if f == nil || f.PixelBytes(u.Width, u.Height) == 0 || len(f.Data) == 0 || len(f.Data) > FrameChunkBytes || (f.JPEG && f.Compressed) {
		return errPacket
	}
	if !c.binaryTiles {
		if f.JPEG {
			return errPacket
		}
		return c.Send(u)
	}
	var header [tileHeaderSize]byte
	binary.BigEndian.PutUint32(header[:], tileFlag|uint32(len(f.Data)))
	binary.BigEndian.PutUint64(header[4:], u.Generation)
	for i, v := range [...]int{u.Width, u.Height, f.X, f.Y, f.Width, f.Height} {
		binary.BigEndian.PutUint16(header[12+i*2:], uint16(v))
	}
	switch {
	case f.Compressed:
		header[24] = tileDeflate
	case f.JPEG:
		header[24] = tileJPEG
	}
	if f.More {
		header[24] |= tileMore
	}
	return c.write(header[:], f.Data)
}

func (c *Conn) receiveTile(u *Update, n uint32) error {
	if n == 0 || n > FrameChunkBytes {
		return errPacket
	}
	var header [tileHeaderSize]byte
	if _, err := io.ReadFull(c.reader, header[4:]); err != nil {
		return err
	}
	u.WireBytes = uint64(n) + tileHeaderSize
	u.Generation = binary.BigEndian.Uint64(header[4:])
	f := &Frame{}
	for i, v := range [...]*int{&u.Width, &u.Height, &f.X, &f.Y, &f.Width, &f.Height} {
		*v = int(binary.BigEndian.Uint16(header[12+i*2:]))
	}
	f.More = header[24]&tileMore != 0
	header[24] &^= tileMore
	length := f.PixelBytes(u.Width, u.Height)
	if length == 0 || header[24] > tileJPEG || (header[24] == tileRaw && int(n) != length) {
		return errPacket
	}
	f.Compressed = header[24] == tileDeflate
	f.JPEG = header[24] == tileJPEG
	f.Data = make([]byte, n)
	u.Frame = f
	_, err := io.ReadFull(c.reader, f.Data)
	return err
}
