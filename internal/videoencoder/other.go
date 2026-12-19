//go:build !linux || android || (!amd64 && !arm64)

package videoencoder

func Open(width, height int) Encoder { return nil }
