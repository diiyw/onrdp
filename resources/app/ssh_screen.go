package app

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"sync"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
	"github.com/onix-engine/onix/font"
)

const (
	sshCellWidth           = 10
	sshCellHeight          = 20
	sshFontSize            = 16
	sshPadding             = 12
	sshCursorBlinkInterval = 500 * time.Millisecond
)

// The first 16 ANSI colors also occupy the first 16 slots of the 256-color palette.
var sshANSIPalette = [...]ansi.RGBColor{
	{R: 0x11, G: 0x13, B: 0x18}, // Black
	{R: 0xe9, G: 0x81, B: 0x89}, // Red
	{R: 0x9a, G: 0xc9, B: 0x8c}, // Green
	{R: 0xe1, G: 0xbf, B: 0x70}, // Yellow
	{R: 0x82, G: 0xaa, B: 0xff}, // Blue
	{R: 0xc5, G: 0x9a, B: 0xf2}, // Magenta
	{R: 0x79, G: 0xcd, B: 0xd2}, // Cyan
	{R: 0xcb, G: 0xd0, B: 0xdb}, // White
	{R: 0x84, G: 0x8d, B: 0x9f}, // Bright black
	{R: 0xff, G: 0xa2, B: 0xa8}, // Bright red
	{R: 0xb5, G: 0xe1, B: 0xa4}, // Bright green
	{R: 0xfb, G: 0xdb, B: 0x91}, // Bright yellow
	{R: 0xaa, G: 0xc4, B: 0xff}, // Bright blue
	{R: 0xe1, G: 0xba, B: 0xff}, // Bright magenta
	{R: 0xa1, G: 0xe8, B: 0xeb}, // Bright cyan
	{R: 0xf6, G: 0xf7, B: 0xfb}, // Bright white
}

func newSSHEmulator(width, height int) *vt.Emulator {
	terminal := vt.NewEmulator(width, height)
	terminal.SetDefaultBackgroundColor(ansi.RGBColor{R: 0x1c, G: 0x1f, B: 0x26})
	foreground := ansi.RGBColor{R: 0xe6, G: 0xe9, B: 0xf0}
	terminal.SetDefaultForegroundColor(foreground)
	terminal.SetDefaultCursorColor(ansi.RGBColor{R: 0x83, G: 0xdf, B: 0xb6})
	for index, value := range sshANSIPalette {
		terminal.SetIndexedColor(index, value)
	}
	return terminal
}

func (s *sshTerminal) updateCursorBlink(now time.Time) time.Time {
	_, blink := s.CursorStyle()
	s.offset = min(s.offset, s.historyRows())
	if s.offset != 0 || s.CursorHidden() || !blink {
		s.cursorBlinkAt = time.Time{}
		if s.cursorBlinkOff {
			s.cursorBlinkOff = false
			s.repaint = true
		}
		return time.Time{}
	}
	pos := s.CursorPosition()
	if s.cursorBlinkAt.IsZero() || pos != s.cursorBlinkPos {
		s.cursorBlinkPos = pos
		s.cursorBlinkOff = false
	} else if !now.Before(s.cursorBlinkAt) {
		s.cursorBlinkOff = !s.cursorBlinkOff
	} else {
		return time.Time{}
	}
	s.repaint = true
	s.cursorBlinkAt = now.Add(sshCursorBlinkInterval)
	return s.cursorBlinkAt
}

func (s *sshTerminal) cellColor(value, fallback color.Color) color.Color {
	switch value := value.(type) {
	case nil:
		return fallback
	case ansi.BasicColor:
		return s.IndexedColor(int(value))
	case ansi.IndexedColor:
		return s.IndexedColor(int(value))
	default:
		return value
	}
}

func (m *Mod) syncSSHStageBackground() {
	stage := m.node("rdp-stage")
	if m.ssh == nil || m.ssh.Emulator == nil {
		stage.RemoveAttribute("style")
		return
	}
	// Whole terminal cells can leave some of the stage visible around the image.
	bg := color.RGBAModel.Convert(m.ssh.BackgroundColor()).(color.RGBA)
	stage.SetAttribute("style", fmt.Sprintf("background-color:#%02x%02x%02x", bg.R, bg.G, bg.B))
}

var sshFont = sync.OnceValues(func() (*font.Face, error) {
	fonts, _ := font.SystemFonts()
	var face *font.Face
	for _, candidate := range fonts {
		if candidate.Monospace && !candidate.Italic && candidate.Weight == 400 {
			face, _ = candidate.Load()
			if face != nil {
				break
			}
		}
	}
	if face == nil {
		var err error
		face, err = font.LoadDefault()
		if err != nil {
			return nil, err
		}
	}
	face.UseSystemFallback()
	return face, nil
})

func (s *sshTerminal) render() (*image.RGBA, error) {
	face, err := sshFont()
	if err != nil {
		return nil, err
	}
	grid := image.Rect(sshPadding, sshPadding, sshPadding+s.Width()*sshCellWidth, sshPadding+s.Height()*sshCellHeight)
	rect := grid.Inset(-sshPadding)
	if s.screen == nil || s.screen.Rect != rect {
		s.screen = image.NewRGBA(rect)
	}
	defaultFG, defaultBG := s.ForegroundColor(), s.BackgroundColor()
	background := image.NewUniform(defaultBG)
	draw.Draw(s.screen, rect, background, image.Point{}, draw.Src)
	cursor := s.CursorPosition()
	history := s.historyRows()
	s.offset = min(s.offset, history)
	cursorStyle, blink := s.CursorStyle()
	cursorVisible := s.offset == 0 && !s.CursorHidden() && (!blink || !s.cursorBlinkOff)
	blockCursor := cursorStyle != vt.CursorUnderline && cursorStyle != vt.CursorBar
	cursorInk := image.NewUniform(s.CursorColor())
	selectionBG := image.NewUniform(color.RGBA{R: 0x37, G: 0x55, B: 0xa1, A: 0xff})
	selectionFG := image.NewUniform(color.White)
	// draw.Draw and draw.DrawMask consume each color synchronously.
	var cellFG, cellBG image.Uniform
	for y := range s.Height() {
		row := history + y - s.offset
		first, last := s.selection.columns(row, s.Width())
		for x := 0; x < s.Width(); x++ {
			cell := s.screenCell(x, row, history)
			width := 1
			if cell != nil {
				width = max(1, cell.Width)
			}
			selected := x < last && x+width > first && first < last
			atBlockCursor := cursorVisible && blockCursor && y == cursor.Y && cursor.X >= x && cursor.X < x+width
			if cell == nil {
				if !selected && !atBlockCursor {
					continue
				}
				cell = &uv.EmptyCell
			}
			area := image.Rect(x*sshCellWidth, y*sshCellHeight, (x+width)*sshCellWidth, (y+1)*sshCellHeight)
			area = area.Add(grid.Min).Intersect(grid)
			var ink *image.Uniform
			switch {
			case atBlockCursor:
				draw.Draw(s.screen, area, cursorInk, image.Point{}, draw.Src)
				ink = background
			case selected:
				draw.Draw(s.screen, area, selectionBG, image.Point{}, draw.Src)
				ink = selectionFG
			default:
				fg := s.cellColor(cell.Style.Fg, defaultFG)
				bg := s.cellColor(cell.Style.Bg, defaultBG)
				if cell.Style.Attrs&uv.AttrReverse != 0 {
					fg, bg = bg, fg
				}
				if cell.Style.Bg != nil || cell.Style.Attrs&uv.AttrReverse != 0 {
					cellBG.C = bg
					draw.Draw(s.screen, area, &cellBG, image.Point{}, draw.Src)
				}
				cellFG.C = fg
				ink = &cellFG
			}
			if cell.Style.Attrs&uv.AttrConceal == 0 {
				for _, r := range cell.Content {
					drawSSHGlyph(s.screen, area, face, r, ink)
				}
				if cell.Style.Underline != 0 {
					line := image.Rect(area.Min.X, area.Max.Y-2, area.Max.X, area.Max.Y-1)
					draw.Draw(s.screen, line, ink, image.Point{}, draw.Src)
				}
			}
			x += width - 1
		}
	}
	if cursorVisible && !blockCursor {
		x, y := cursor.X*sshCellWidth, cursor.Y*sshCellHeight
		area := image.Rect(x, y, x+sshCellWidth, y+sshCellHeight)
		if cursorStyle == vt.CursorBar {
			area.Max.X = area.Min.X + 2
		} else {
			area.Min.Y = area.Max.Y - 2
		}
		draw.Draw(s.screen, area.Add(grid.Min).Intersect(grid), cursorInk, image.Point{}, draw.Src)
	}
	return s.screen, nil
}

func drawSSHGlyph(dst *image.RGBA, area image.Rectangle, face *font.Face, r rune, ink *image.Uniform) {
	if r == ' ' || font.IsGlyphFormatControl(r) {
		return
	}
	owner, id := face.ResolveGlyph(r)
	size := float64(sshFontSize)
	bitmap, err := owner.RasterizeGlyph(id, size)
	if err != nil || bitmap == nil || bitmap.Bounds.Empty() {
		return
	}
	// Box drawing and block elements extend to cell edges to form continuous shapes.
	gridGlyph := r >= '\u2500' && r <= '\u259f'
	for !gridGlyph && (bitmap.Bounds.Dx() > area.Dx() || bitmap.Bounds.Dy() > area.Dy()) {
		// Leave one pixel for the rasterizer's rounding at the glyph edges.
		size *= min(float64(area.Dx()-1)/float64(bitmap.Bounds.Dx()), float64(area.Dy()-1)/float64(bitmap.Bounds.Dy()))
		bitmap, err = owner.RasterizeGlyph(id, size)
		if err != nil || bitmap == nil || bitmap.Bounds.Empty() {
			return
		}
	}
	left := area.Min.X + bitmap.Bounds.Min.X
	top := area.Min.Y + sshFontSize - bitmap.Bounds.Max.Y
	if !gridGlyph {
		left = max(area.Min.X, min(left, area.Max.X-bitmap.Bounds.Dx()))
		top = max(area.Min.Y, min(top, area.Max.Y-bitmap.Bounds.Dy()))
	}
	origin := image.Pt(left, top)
	clipped := image.Rectangle{Min: origin, Max: origin.Add(bitmap.Bounds.Size())}.Intersect(area)
	source := clipped.Min.Sub(origin)
	if bitmap.Color != nil {
		draw.Draw(dst, clipped, bitmap.Color, source, draw.Over)
	} else {
		draw.DrawMask(dst, clipped, ink, image.Point{}, bitmap.Image, source, draw.Over)
	}
}

func (s *sshTerminal) scroll(lines int) bool {
	offset := min(max(0, s.offset+lines), s.historyRows())
	if offset == s.offset {
		return false
	}
	s.offset, s.repaint = offset, true
	return true
}
