package rdpclient

import (
	"crypto/des"
	"encoding/binary"
	"fmt"
	"image"
	"io"
	"math/bits"
	"slices"
	"strconv"
	"strings"

	"onrdp/internal/audio"
	"onrdp/internal/i18n"
)

// RFB 3.3, 3.7 and 3.8 wire formats are defined in RFC 6143.
const (
	rfbNone            = 1
	rfbPassword        = 2
	rfbRaw       int32 = 0
	rfbCopyRect  int32 = 1
	rfbHextile   int32 = 5
	rfbTight     int32 = 7
	rfbZRLE      int32 = 16
	rfbSize      int32 = -223
	rfbQEMUAudio int32 = -259

	maxVNCText = 1 << 20
)

type vncPixelFormat struct {
	bitsPerPixel, depth byte
	maximum, shift      [3]byte // Red, green, blue.
}

func vncFormatForQuality(quality Quality) vncPixelFormat {
	switch quality.Normalized() {
	case QualitySmooth:
		return vncPixelFormat{8, 8, [3]byte{7, 7, 3}, [3]byte{5, 2, 0}}
	case QualityBalanced:
		return vncPixelFormat{16, 16, [3]byte{31, 63, 31}, [3]byte{11, 5, 0}}
	default:
		return vncPixelFormat{32, 24, [3]byte{255, 255, 255}, [3]byte{0, 8, 16}}
	}
}

func (f vncPixelFormat) setPixelFormat() [20]byte {
	return [20]byte{
		0, 0, 0, 0, // Message type and padding.
		f.bitsPerPixel, f.depth, 0, 1, // Little-endian true color.
		0, f.maximum[0], 0, f.maximum[1], 0, f.maximum[2],
		f.shift[0], f.shift[1], f.shift[2], 0, 0, 0,
	}
}

func (c *vncConnection) initialize(password string, preferRaw bool) (int, int, error) {
	if err := c.handshake(password); err != nil {
		return 0, 0, err
	}
	if _, err := c.Write([]byte{1}); err != nil { // ClientInit, shared session
		return 0, 0, err
	}
	var init [24]byte
	if _, err := io.ReadFull(c.reader, init[:]); err != nil {
		return 0, 0, err
	}
	width, height := int(binary.BigEndian.Uint16(init[:])), int(binary.BigEndian.Uint16(init[2:]))
	if err := checkVNCSize(width, height); err != nil {
		return 0, 0, err
	}
	nameLength := binary.BigEndian.Uint32(init[20:])
	if nameLength > maxVNCText {
		return 0, 0, fmt.Errorf("VNC: desktop name exceeds 1 MiB")
	}
	if _, err := io.CopyN(io.Discard, c.reader, int64(nameLength)); err != nil {
		return 0, 0, err
	}

	pixelFormat := c.pixelFormat.setPixelFormat()
	if _, err := c.Write(pixelFormat[:]); err != nil {
		return 0, 0, err
	}
	encodings := []int32{rfbCopyRect, rfbTight, rfbZRLE, rfbHextile, rfbRaw, rfbSize}
	if preferRaw {
		encodings = []int32{rfbCopyRect, rfbRaw, rfbTight, rfbZRLE, rfbHextile, rfbSize}
	}
	if c.audio != nil {
		encodings = append(encodings, rfbQEMUAudio)
	}
	message := binary.BigEndian.AppendUint16([]byte{2, 0}, uint16(len(encodings)))
	for _, encoding := range encodings {
		message = binary.BigEndian.AppendUint32(message, uint32(encoding))
	}
	_, err := c.Write(message)
	return width, height, err
}

func (c *vncConnection) handshake(password string) error {
	var banner [12]byte
	if _, err := io.ReadFull(c.reader, banner[:]); err != nil {
		return err
	}
	minor, err := strconv.Atoi(string(banner[8:11]))
	if err != nil || string(banner[:8]) != "RFB 003." || banner[11] != '\n' || minor < 3 {
		return i18n.NewError("不支持此 VNC 协议版本")
	}
	version := 3
	if minor >= 8 {
		version = 8
	} else if minor == 7 {
		version = 7
	}
	if _, err := fmt.Fprintf(c.Conn, "RFB 003.00%d\n", version); err != nil {
		return err
	}

	security, err := c.negotiateSecurity(version, password)
	if err != nil {
		return err
	}
	if security == rfbPassword {
		var challenge [16]byte
		if _, err := io.ReadFull(c.reader, challenge[:]); err != nil {
			return err
		}
		var key [8]byte
		copy(key[:], password)
		for i, b := range key {
			key[i] = bits.Reverse8(b)
		}
		cipher, err := des.NewCipher(key[:])
		if err != nil {
			return err
		}
		cipher.Encrypt(challenge[:8], challenge[:8])
		cipher.Encrypt(challenge[8:], challenge[8:])
		if _, err := c.Write(challenge[:]); err != nil {
			return err
		}
	}
	if security == rfbPassword || version == 8 {
		var result [4]byte
		if _, err := io.ReadFull(c.reader, result[:]); err != nil {
			return err
		}
		if binary.BigEndian.Uint32(result[:]) != 0 {
			return i18n.NewError("VNC 认证失败，请检查主机密码")
		}
	}
	return nil
}

func (c *vncConnection) negotiateSecurity(version int, password string) (byte, error) {
	want := byte(rfbNone)
	if password != "" {
		want = rfbPassword
	}
	var offered []byte
	if version == 3 {
		var single [4]byte
		if _, err := io.ReadFull(c.reader, single[:]); err != nil {
			return 0, err
		}
		switch binary.BigEndian.Uint32(single[:]) {
		case 0:
			return 0, c.connectionRefused()
		case rfbNone, rfbPassword:
			offered = single[3:]
		}
	} else {
		count, err := c.reader.ReadByte()
		if err != nil {
			return 0, err
		}
		if count == 0 {
			return 0, c.connectionRefused()
		}
		offered = make([]byte, int(count))
		if _, err := io.ReadFull(c.reader, offered); err != nil {
			return 0, err
		}
	}
	if !slices.Contains(offered, want) {
		if want == rfbNone && slices.Contains(offered, rfbPassword) {
			return 0, i18n.NewError("请在主机设置中填写 VNC 密码")
		}
		return 0, i18n.NewError("VNC 服务端未提供与当前密码设置匹配的认证方式")
	}

	if version != 3 {
		if _, err := c.Write([]byte{want}); err != nil {
			return 0, err
		}
	}
	return want, nil
}

func (c *vncConnection) connectionRefused() error {
	text, err := c.readText(4096)
	if err != nil {
		return err
	}
	return i18n.NewError("VNC 服务端拒绝连接：%s", strings.ToValidUTF8(string(text), "�"))
}

func (c *vncConnection) readText(limit uint32) ([]byte, error) {
	var length [4]byte
	if _, err := io.ReadFull(c.reader, length[:]); err != nil {
		return nil, err
	}
	size := binary.BigEndian.Uint32(length[:])
	if size > limit {
		return nil, fmt.Errorf("VNC: text exceeds %d bytes", limit)
	}
	text := make([]byte, int(size))
	_, err := io.ReadFull(c.reader, text)
	return text, err
}

func (c *vncConnection) requestUpdate(width, height int, incremental bool) error {
	var message [10]byte
	message[0] = 3
	if incremental {
		message[1] = 1
	}
	binary.BigEndian.PutUint16(message[6:], uint16(width))
	binary.BigEndian.PutUint16(message[8:], uint16(height))
	return c.writeMessage(message[:])
}

func checkVNCSize(width, height int) error {
	if width < 1 || height < 1 || width > 8192 || height > 8192 || int64(width)*int64(height) > 32*1024*1024 {
		return fmt.Errorf("VNC: unsupported framebuffer size %d × %d", width, height)
	}
	return nil
}

func (s *vncSession) receive(c *vncConnection) error {
	var scratch []byte
	for {
		message, err := c.reader.ReadByte()
		if err != nil {
			return err
		}
		switch message {
		case 0: // FramebufferUpdate
			resized, err := s.readUpdate(c, &scratch)
			if err != nil {
				return err
			}
			if err := s.requestNextUpdate(c, !resized); err != nil {
				return err
			}
		case 1: // SetColorMapEntries, unused with true color.
			var header [5]byte
			if _, err := io.ReadFull(c.reader, header[:]); err != nil {
				return err
			}
			if _, err := io.CopyN(io.Discard, c.reader, int64(binary.BigEndian.Uint16(header[3:]))*6); err != nil {
				return err
			}
		case 255:
			if err := c.readAudio(); err != nil {
				return err
			}
		case 2: // Bell has no payload.
		case 3: // ServerCutText
			if _, err := c.reader.Discard(3); err != nil {
				return err
			}
			text, err := c.readText(maxVNCText)
			if err != nil {
				return err
			}
			if c.clipboard {
				var decoded strings.Builder
				decoded.Grow(len(text))
				for _, b := range text {
					decoded.WriteRune(rune(b))
				}
				s.owner.onRemoteClipboard(s, decoded.String())
			}
		default:
			return fmt.Errorf("VNC: unsupported server message %d", message)
		}
	}
}

func (s *vncSession) requestNextUpdate(c *vncConnection, incremental bool) error {
	width, height := s.frame.Rect.Dx(), s.frame.Rect.Dy()
	if c.updateRequests == nil {
		return c.requestUpdate(width, height, incremental)
	}
	select {
	case c.updateRequests <- vncUpdateRequest{width, height, incremental}:
		return nil
	case <-c.writerDone:
		return io.EOF
	case <-s.ctx.Done():
		return s.ctx.Err()
	}
}

// Only a QEMU server with an audio backend acknowledges the pseudo-encoding.
// SetFormat (signed LE 16-bit stereo) must precede Enable.
func (c *vncConnection) enableAudio() error {
	if c.audio == nil || c.audioEnabled {
		return nil
	}
	msg := binary.BigEndian.AppendUint32([]byte{255, 1, 0, 2, 3, 2}, audio.Rate)
	c.audioEnabled = true
	return c.writeMessage(append(msg, 255, 1, 0, 0))
}

func (c *vncConnection) readAudio() error {
	var header [7]byte
	if _, err := io.ReadFull(c.reader, header[:3]); err != nil {
		return err
	}
	if !c.audioEnabled || header[0] != 1 {
		return fmt.Errorf("VNC: unexpected QEMU extension")
	}
	switch binary.BigEndian.Uint16(header[1:]) {
	case 0, 1:
		return nil // End, Begin
	case 2:
		if _, err := io.ReadFull(c.reader, header[3:]); err != nil {
			return err
		}
		size := binary.BigEndian.Uint32(header[3:])
		if size > 1<<20 || size%audio.FrameBytes != 0 {
			return fmt.Errorf("VNC: invalid audio length %d", size)
		}
		pcm := make([]byte, size)
		if _, err := io.ReadFull(c.reader, pcm); err != nil {
			return err
		}
		c.audio.WritePCM(pcm)
		return nil
	default:
		return fmt.Errorf("VNC: unknown audio message")
	}
}

func (s *vncSession) readUpdate(c *vncConnection, scratch *[]byte) (bool, error) {
	r, format := c.reader, c.pixelFormat
	var header [12]byte
	if _, err := io.ReadFull(r, header[:3]); err != nil {
		return false, err
	}
	for range binary.BigEndian.Uint16(header[1:3]) {
		if _, err := io.ReadFull(r, header[:]); err != nil {
			return false, err
		}
		x := int(binary.BigEndian.Uint16(header[:]))
		y := int(binary.BigEndian.Uint16(header[2:]))
		width := int(binary.BigEndian.Uint16(header[4:]))
		height := int(binary.BigEndian.Uint16(header[6:]))
		encoding := int32(binary.BigEndian.Uint32(header[8:]))
		if encoding == rfbQEMUAudio {
			if err := c.enableAudio(); err != nil {
				return false, err
			}
			s.owner.mu.Lock()
			if s.owner.rdp == s {
				s.owner.audioAvailable = c.audioEnabled
			}
			s.owner.mu.Unlock()
			continue
		}
		if encoding == rfbSize {
			if err := checkVNCSize(width, height); err != nil {
				return false, err
			}
			s.resizeFrame(width, height) // DesktopSize must be the last rectangle.
			return true, nil
		}
		rect := image.Rect(x, y, x+width, y+height)
		if rect.Empty() || !rect.In(s.frame.Rect) {
			return false, fmt.Errorf("VNC: rectangle %v exceeds framebuffer %v", rect, s.frame.Rect)
		}
		if err := s.readRectangle(r, format, encoding, rect, scratch); err != nil {
			return false, err
		}
	}
	s.owner.notify()
	return false, nil
}

func (s *vncSession) readRectangle(r io.Reader, format vncPixelFormat, encoding int32, rect image.Rectangle, scratch *[]byte) error {
	src := image.Point{}
	var pixels []byte
	stride := rect.Dx() * 4
	switch encoding {
	case rfbCopyRect:
		var point [4]byte
		if _, err := io.ReadFull(r, point[:]); err != nil {
			return err
		}
		from := image.Pt(int(binary.BigEndian.Uint16(point[:])), int(binary.BigEndian.Uint16(point[2:])))
		if !rect.Sub(rect.Min).Add(from).In(s.frame.Rect) {
			return fmt.Errorf("VNC: CopyRect source exceeds framebuffer")
		}
		src, pixels, stride = from, s.frame.Pix, s.frame.Stride
	case rfbRaw, rfbHextile, rfbTight, rfbZRLE:
		size := stride * rect.Dy()
		if cap(*scratch) < size {
			*scratch = make([]byte, size)
		}
		pixels = (*scratch)[:size]
		var err error
		switch encoding {
		case rfbRaw:
			err = format.readPixels(r, pixels)
		case rfbHextile:
			err = format.readHextile(r, pixels, rect.Dx(), rect.Dy())
		case rfbTight:
			err = s.compression.tight(r, format, pixels, rect.Dx(), rect.Dy())
		case rfbZRLE:
			err = s.compression.zrle(r, format, pixels, rect.Dx(), rect.Dy())
		}
		if err != nil {
			return err
		}
	default:
		return fmt.Errorf("VNC: unsupported rectangle encoding %d", encoding)
	}

	c := s.owner
	c.paintMu.Lock()
	// CopyRect can scroll overlapping rows in either direction. copy handles
	// aliasing within each row, and scrolling down starts at the bottom.
	y, end, step := 0, rect.Dy(), 1
	if encoding == rfbCopyRect && src.Y < rect.Min.Y {
		y, end, step = rect.Dy()-1, -1, -1
	}
	for ; y != end; y += step {
		from := (src.Y+y)*stride + src.X*4
		to := s.frame.PixOffset(rect.Min.X, rect.Min.Y+y)
		copy(s.frame.Pix[to:to+rect.Dx()*4], pixels[from:from+rect.Dx()*4])
	}
	s.changed(Rect{X: rect.Min.X, Y: rect.Min.Y, Width: rect.Dx(), Height: rect.Dy()}, encoding)
	c.paintMu.Unlock()
	return nil
}

func (f vncPixelFormat) readPixels(r io.Reader, pixels []byte) error {
	bytesPerPixel := int(f.bitsPerPixel) / 8
	wire := pixels[:len(pixels)/4*bytesPerPixel]
	if _, err := io.ReadFull(r, wire); err != nil {
		return err
	}
	if bytesPerPixel == 4 { // The wire format is already R, G, B, padding.
		for i := 3; i < len(pixels); i += 4 {
			pixels[i] = 255
		}
		return nil
	}
	// Expand packed pixels in place, starting at the end to preserve unread bytes.
	for i := len(pixels)/4 - 1; i >= 0; i-- {
		offset := i * bytesPerPixel
		value := uint16(wire[offset])
		if bytesPerPixel == 2 {
			value = binary.LittleEndian.Uint16(wire[offset:])
		}
		pixel := pixels[i*4 : i*4+4]
		for channel, maximum := range f.maximum {
			level := (value >> f.shift[channel]) & uint16(maximum)
			pixel[channel] = byte(level * 255 / uint16(maximum))
		}
		pixel[3] = 255
	}
	return nil
}

func (f vncPixelFormat) readHextile(r io.Reader, pixels []byte, width, height int) error {
	const (
		raw = 1 << iota
		backgroundSpecified
		foregroundSpecified
		anySubrects
		subrectsColored
	)
	var background, foreground [4]byte
	var header [2]byte
	for y := 0; y < height; y += 16 {
		for x := 0; x < width; x += 16 {
			tile := image.Rect(x, y, min(x+16, width), min(y+16, height))
			if _, err := io.ReadFull(r, header[:1]); err != nil {
				return err
			}
			flags := header[0]
			if flags&raw != 0 {
				for row := tile.Min.Y; row < tile.Max.Y; row++ {
					if err := f.readPixels(r, pixels[(row*width+x)*4:(row*width+tile.Max.X)*4]); err != nil {
						return err
					}
				}
				background, foreground = [4]byte{}, [4]byte{}
				continue
			}
			if flags&backgroundSpecified != 0 {
				if err := f.readPixels(r, background[:]); err != nil {
					return err
				}
			}
			if flags&foregroundSpecified != 0 {
				if err := f.readPixels(r, foreground[:]); err != nil {
					return err
				}
			}
			if background[3] == 0 {
				return fmt.Errorf("VNC: missing Hextile background")
			}
			fillVNCTile(pixels, width, tile, background)
			if flags&anySubrects == 0 {
				continue
			}
			if _, err := io.ReadFull(r, header[:1]); err != nil {
				return err
			}
			for range header[0] {
				color := foreground
				if flags&subrectsColored != 0 {
					if err := f.readPixels(r, color[:]); err != nil {
						return err
					}
				}
				if _, err := io.ReadFull(r, header[:]); err != nil {
					return err
				}
				sx, sy := x+int(header[0]>>4), y+int(header[0]&15)
				subrect := image.Rect(sx, sy, sx+int(header[1]>>4)+1, sy+int(header[1]&15)+1)
				if !subrect.In(tile) || color[3] == 0 {
					return fmt.Errorf("VNC: invalid Hextile subrectangle")
				}
				fillVNCTile(pixels, width, subrect, color)
			}
			if flags&subrectsColored != 0 {
				foreground = [4]byte{}
			}
		}
	}
	return nil
}

func fillVNCTile(pixels []byte, stride int, tile image.Rectangle, color [4]byte) {
	for y := tile.Min.Y; y < tile.Max.Y; y++ {
		row := pixels[(y*stride+tile.Min.X)*4 : (y*stride+tile.Max.X)*4]
		for x := 0; x < len(row); x += 4 {
			copy(row[x:x+4], color[:])
		}
	}
}
