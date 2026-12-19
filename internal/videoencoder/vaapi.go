//go:build linux && !android && (amd64 || arm64)

package videoencoder

import (
	"os"
	"path/filepath"
	"unsafe"

	"github.com/ebitengine/purego"
)

type vaapi struct {
	lib, handle uintptr
	frame       func(uintptr, *byte, **byte) int32
	close       func(uintptr)
	size        int
}

func Open(width, height int) Encoder {
	if os.Getenv("ONRDP_HW_ENCODE") == "0" || width < 64 || height < 64 || width > 8192 || height > 8192 || (width|height)&1 != 0 {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	path := filepath.Join(filepath.Dir(exe), "lib", "libonrdp-encoder.so")
	lib, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil
	}
	e := &vaapi{lib: lib, size: width * height * 4}
	var open func(int32, int32) uintptr
	for name, fn := range map[string]any{"open": &open, "frame": &e.frame, "close": &e.close} {
		addr, err := purego.Dlsym(lib, "onrdp_encoder_"+name)
		if err != nil {
			_ = purego.Dlclose(lib)
			return nil
		}
		purego.RegisterFunc(fn, addr)
	}
	e.handle = open(int32(width), int32(height))
	if e.handle == 0 {
		_ = purego.Dlclose(lib)
		return nil
	}
	return e
}

func (e *vaapi) Encode(pixels []byte) []byte {
	if len(pixels) != e.size {
		return nil
	}
	var ptr *byte
	n := e.frame(e.handle, &pixels[0], &ptr)
	if n <= 0 || n > 32<<20 || ptr == nil {
		return nil
	}
	return unsafe.Slice(ptr, int(n))
}

func (e *vaapi) Close() {
	e.close(e.handle)
	_ = purego.Dlclose(e.lib)
}
