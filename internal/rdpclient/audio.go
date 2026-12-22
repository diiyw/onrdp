package rdpclient

import (
	"encoding/binary"
	"sync"

	"onrdp/internal/audio"
)

// FreeRDP decodes compressed RDPSND waves before handing them to the device.
// Keep interpolation phase across waves so 44.1 kHz and short packets don't
// accumulate rounding errors. The static and dynamic channels have workers.
type rdpAudio struct {
	mu          sync.Mutex
	output      *audio.Stream
	rate, phase int
	last        [2]int
	pcm         []byte
}

func (a *rdpAudio) play(data []byte, rate, channels, bits int, volume uint32) {
	if rate < 8000 || rate > 192000 || (channels != 1 && channels != 2) || bits < 8 || bits > 32 || bits%8 != 0 {
		return
	}
	width := bits / 8
	stride := width * channels
	if len(data) == 0 || len(data)%stride != 0 {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if rate == audio.Rate && channels == 2 && bits == 16 && volume == 0xffffffff {
		a.rate = 0
		a.output.WritePCM(data)
		return
	}
	a.pcm = a.pcm[:0]
	for len(data) >= stride {
		var cur [2]int
		for ch := range cur {
			src := data[(ch%channels)*width:]
			v := (int(src[0]) - 128) << 8
			if bits > 8 {
				// Signed 16/24/32-bit little-endian PCM, retain the high 16 bits.
				v = int(int16(binary.LittleEndian.Uint16(src[width-2:])))
			}
			cur[ch] = v * int(uint16(volume>>(16*ch))) / 65535
		}
		if a.rate != rate {
			a.rate, a.phase, a.last = rate, rate, cur
		}
		for a.phase <= audio.Rate {
			for ch, v := range cur {
				sample := a.last[ch] + (v-a.last[ch])*a.phase/audio.Rate
				a.pcm = binary.LittleEndian.AppendUint16(a.pcm, uint16(sample))
			}
			a.phase += rate
			if len(a.pcm) >= audio.MaxPacket {
				a.output.WritePCM(a.pcm)
				a.pcm = a.pcm[:0]
			}
		}
		a.last = cur
		a.phase -= audio.Rate
		data = data[stride:]
	}
	a.output.WritePCM(a.pcm)
}
