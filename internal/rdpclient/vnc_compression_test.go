package rdpclient

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"testing"
)

func TestVNCTight(t *testing.T) {
	var z vncCompression
	defer z.close()
	f := vncFormatForQuality(QualityHigh)
	dst := make([]byte, 16)
	red := []byte{255, 0, 0, 255}
	green := []byte{0, 255, 0, 255}
	pair := append(append([]byte{}, red...), green...)
	for _, tt := range []struct{ data, want []byte }{
		{[]byte{0x80, 255, 0, 0}, bytes.Repeat(red, 4)},
		{[]byte{0x40, 1, 1, 255, 0, 0, 0, 255, 0, 64, 64}, bytes.Repeat(pair, 2)},
	} {
		if err := z.tight(bytes.NewReader(tt.data), f, dst, 2, 2); err != nil || !bytes.Equal(dst, tt.want) {
			t.Fatalf("tight %v %v", dst, err)
		}
	}
	var buf bytes.Buffer
	writer := zlib.NewWriter(&buf)
	for i := 0; i < 3; i++ {
		if i == 2 {
			writer.Reset(&buf)
		}
		data := bytes.Repeat([]byte{255, 0, 0, 0, 255, 0}, 2)
		writer.Write(data)
		writer.Flush()
		control := byte(0)
		if i == 2 {
			control = 1
		}
		wire := append([]byte{control, byte(buf.Len())}, buf.Bytes()...)
		clear(dst)
		if err := z.tight(bytes.NewReader(wire), f, dst, 2, 2); err != nil || !bytes.Equal(dst, bytes.Repeat(pair, 2)) {
			t.Fatalf("stream %d %v %v", i, dst, err)
		}
		buf.Reset()
	}
	writer.Close()
	f = vncFormatForQuality(QualityBalanced)
	if err := z.tight(bytes.NewReader([]byte{0x40, 2, 0, 248, 0, 0}), f, dst[:8], 2, 1); err != nil || !bytes.Equal(dst[:8], bytes.Repeat(red, 2)) {
		t.Fatalf("gradient %v %v", dst, err)
	}
}

func TestVNCZRLE(t *testing.T) {
	var z vncCompression
	defer z.close()
	f := vncFormatForQuality(QualityHigh)
	dst := make([]byte, 16)
	var buf bytes.Buffer
	writer := zlib.NewWriter(&buf)
	defer writer.Close()
	for _, data := range [][]byte{
		{0, 255, 0, 0, 255, 0, 0, 0, 255, 0, 0, 255, 0},
		{2, 255, 0, 0, 0, 255, 0, 0, 192},
		{128, 255, 0, 0, 1, 0, 255, 0, 1},
		{130, 255, 0, 0, 0, 255, 0, 128, 1, 129, 1},
	} {
		writer.Write(data)
		writer.Flush()
		msg := binary.BigEndian.AppendUint32(nil, uint32(buf.Len()))
		clear(dst)
		if err := z.zrle(bytes.NewReader(append(msg, buf.Bytes()...)), f, dst, 2, 2); err != nil || !bytes.Equal(dst, []byte{255, 0, 0, 255, 255, 0, 0, 255, 0, 255, 0, 255, 0, 255, 0, 255}) {
			t.Fatalf("mode %d %v %v", data[0], dst, err)
		}
		buf.Reset()
	}
	for _, bad := range [][]byte{{}, {17}, {129}, {1, 1}, {128, 0, 0, 0, 4}, {130, 0, 0, 0, 0, 0, 0, 3}} {
		if _, err := f.zrleTile(bad, dst, 8, 2, 2); err == nil {
			t.Fatalf("accepted %x", bad)
		}
	}
}
