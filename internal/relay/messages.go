package relay

import "image"

// Input carries either a graphical input event or an SSH terminal event.
type Input struct {
	Kind                               string
	Scan                               uint16
	Extended, Down, Repeat, Horizontal bool
	X, Y, Button, Steps                int
	Text                               string
	Data                               []byte
	Answers                            []string
	DisplayID                          int `json:",omitempty"`
	TaskID                             int `json:",omitempty"`
}

type Challenge struct {
	Name, Instruction string
	Prompts           []string
	Echoes            []bool
}

type JumpKey struct {
	Endpoint, Fingerprint string
}

type Update struct {
	JumpKey       *JumpKey `json:",omitempty"`
	Fingerprint   string
	State         string
	Error         string
	Width, Height int
	Generation    uint64
	Frame         *Frame
	Clipboard     *string
	Terminal      []byte
	Challenge     *Challenge
	AndroidFocus  *image.Rectangle `json:",omitempty"`
	AndroidTabs   *AndroidTabs     `json:",omitempty"`
	AndroidApp    *AndroidApp      `json:",omitempty"`
}

type AndroidTabs struct {
	Active   int
	Displays []AndroidDisplay
	Error    string `json:",omitempty"`
}

type AndroidDisplay struct {
	ID, TaskID int
	App        string
}

// Icons are sent once per package, as tightly packed 48×48 RGBA pixels.
type AndroidApp struct {
	Package, Label string
	Icon           []byte `json:",omitempty"`
}

type Frame struct {
	X, Y, Width, Height int
	Data                []byte
	Compressed          bool
}

const (
	MaxFramePixels    = 8192 * 8192
	MaxFrameDimension = 8192
	FrameChunkBytes   = 512 << 10
	MaxTextBytes      = 256 << 10
)

func ValidSize(width, height int) bool {
	return width > 0 && height > 0 && width <= MaxFrameDimension && height <= MaxFrameDimension && width*height <= MaxFramePixels
}
