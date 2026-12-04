package rdpclient

// Quality controls RDP display settings and VNC color depth. The zero value
// preserves the original quality of saved hosts.
type Quality string

const (
	QualitySmooth   Quality = "smooth"
	QualityBalanced Quality = "balanced"
	QualityHigh     Quality = "high"
)

func (q Quality) Normalized() Quality {
	switch q {
	case QualitySmooth, QualityBalanced:
		return q
	default:
		return QualityHigh
	}
}

// Resolution fits within a landscape or portrait limit without upscaling or
// changing the aspect ratio. Fullscreen uses native pixels instead of this cap.
func (q Quality) Resolution(width, height int) (int, int) {
	var long, short int
	switch q.Normalized() {
	case QualitySmooth:
		long, short = 1280, 720
	case QualityBalanced:
		long, short = 1920, 1080
	default:
		return width, height
	}
	if width <= 0 || height <= 0 {
		return width, height
	}
	maxWidth, maxHeight := long, short
	if height > width {
		maxWidth, maxHeight = short, long
	}
	scale := min(1.0, float64(maxWidth)/float64(width), float64(maxHeight)/float64(height))
	return max(200, int(float64(width)*scale)&^1), max(200, int(float64(height)*scale))
}

func (q Quality) colorDepth() int {
	if q.Normalized() == QualitySmooth {
		return 16
	}
	return 32
}

type DesktopEffects string

const (
	EffectsAuto    DesktopEffects = "auto"
	EffectsReduced DesktopEffects = "reduced"
	EffectsEnabled DesktopEffects = "enabled"
)

func (e DesktopEffects) Normalized() DesktopEffects {
	switch e {
	case EffectsReduced, EffectsEnabled:
		return e
	default:
		return EffectsAuto
	}
}

func (e DesktopEffects) reduced(quality Quality) bool {
	return e == EffectsReduced || (e.Normalized() == EffectsAuto && quality.Normalized() != QualityHigh)
}

// MaxVNCUpdateRate is the highest configurable number of update requests per second.
const MaxVNCUpdateRate = 120
