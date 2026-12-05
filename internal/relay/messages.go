package relay

// Input carries either a graphical input event or an SSH terminal event.
type Input struct {
	Kind                               string
	Scan                               uint16
	Extended, Down, Repeat, Horizontal bool
	X, Y, Button, Steps                int
	Text                               string
	Data                               []byte
	Answers                            []string
}

type Challenge struct {
	Name, Instruction string
	Prompts           []string
	Echoes            []bool
}

type Update struct {
	Fingerprint   string
	State         string
	Error         string
	Width, Height int
	Generation    uint64
	Frame         *Frame
	Clipboard     *string
	Terminal      []byte
	Challenge     *Challenge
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
