package rdpclient

// DisplayBuffer belongs to the window thread. Pixels is the texture's CPU
// image. Only narrow rectangles need separate, tightly packed upload data.
type DisplayBuffer struct {
	Pixels []byte
	packed []byte
}

// Prepare reserves space for a batch of clipped, disjoint rectangles. The
// caller fills the returned pixels in rectangle order and uploads the batch
// before reusing the buffer. A single full-width strip can be filled in place.
func (d *DisplayBuffer) Prepare(width, height int, rects []Rect) ([]Rect, []byte) {
	size := width * height * 4
	if len(d.Pixels) != size {
		d.Pixels = make([]byte, size)
		d.packed = nil
		return append(rects[:0], Rect{Width: width, Height: height}), d.Pixels
	}
	var needed int
	for _, rect := range rects {
		needed += rect.Width * rect.Height * 4
	}
	// For large batches, copy a full-width band instead of retaining a
	// second near-screen-sized buffer for the rest of the session.
	if needed > size/2 {
		bounds := rects[0]
		for _, rect := range rects[1:] {
			bounds = unionRect(bounds, rect)
		}
		rects[0] = Rect{Y: bounds.Y, Width: width, Height: bounds.Height}
		rects = rects[:1]
	}
	if len(rects) == 1 && rects[0].Width == width {
		rect := rects[0]
		return rects, d.Pixels[rect.Y*width*4 : (rect.Y+rect.Height)*width*4]
	}
	if cap(d.packed) < needed {
		d.packed = make([]byte, min(size/2, max(needed, 2*cap(d.packed))))
	}
	return rects, d.packed[:needed]
}
