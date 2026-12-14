package app

import "onrdp/internal/rdpclient"

// A desktop with its own framebuffer can repaint an empty display on demand.
type bufferedDesktop interface {
	FlushInto(*rdpclient.DisplayBuffer) ([]rdpclient.Region, int, int, uint64)
}

// remoteClient is the desktop surface shared by the in-process protocol clients.
type remoteClient interface {
	Connect(rdpclient.Config)
	Status() rdpclient.Snapshot
	Flush() ([]rdpclient.Region, int, int, uint64)
	Close()
	KeyDown(key rdpclient.Key, repeat bool)
	KeyUp(rdpclient.Key)
	SendSequence([]rdpclient.Key)
	SendText(string)
	pointerClient
	TakeClipboard() (string, bool)
	SetClipboard(string)
	ResizeDesktop(int, int)
}

type pointerClient interface {
	MouseMove(int, int)
	MouseButton(int, bool, int, int)
	Wheel(int, int, int, bool)
}
