//go:build (linux && !android && (amd64 || arm64)) || (darwin && !ios) || (windows && (amd64 || arm64))

package rustdesk

import (
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"

	"onrdp/internal/audio"
)

var audioSessions sync.Map
var receiveAudio = purego.NewCallback(func(port uint64, ptr *byte, samples uintptr) uintptr {
	stream, ok := audioSessions.Load(port)
	if ok && ptr != nil && samples > 0 && samples <= audio.MaxPacket/2 && samples%2 == 0 {
		stream.(*audio.Stream).WritePCM(unsafe.Slice(ptr, samples*2))
	}
	return 0
})

// Stock cores play locally. On a relay, only enable sound if this session
// successfully installed a callback, so nothing plays on the relay machine.
func (s *session) attachAudio(core *core, port uint64, output audio.Output) (bool, func()) {
	noop := func() {}
	if output.Disabled {
		return false, noop
	}
	if output.Forward == nil {
		return true, noop
	}
	if core.audio == nil {
		return false, noop
	}
	stream := output.Open()
	audioSessions.Store(port, stream)
	stop := func() { audioSessions.Delete(port); stream.Close() }
	if core.audio(&s.id[0], port, receiveAudio) == 0 {
		stop()
		return false, noop
	}
	return true, stop
}

func (s *session) setToggle(core *core, name string, value bool) error {
	current := false
	core.syncValue(core.getToggle(core.bytes(s.id[:]), core.str(name)), func(o *dartObject) { current = o.boolean() })
	if current == value {
		return nil
	}
	_, err := s.call(func(port int64) { core.toggle(port, core.bytes(s.id[:]), core.str(name)) })
	return err
}
