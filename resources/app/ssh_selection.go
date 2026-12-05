package app

import (
	"image"
	"strings"

	uv "github.com/charmbracelet/ultraviolet"
)

// Endpoints are column boundaries, with rows counted from the oldest history
// line (from the top of the screen in the alternate buffer).
type sshSelection struct {
	anchor, end image.Point
	dragging    bool
}

func (s sshSelection) columns(row, width int) (int, int) {
	start, end := s.anchor, s.end
	if start.Y > end.Y || (start.Y == end.Y && start.X > end.X) {
		start, end = end, start
	}
	if row < start.Y || row > end.Y {
		return 0, 0
	}
	first, last := 0, width
	if row == start.Y {
		first = start.X
	}
	if row == end.Y {
		last = end.X
	}
	return first, last
}

func (s *sshTerminal) clearSelection() {
	if s.selection.anchor != s.selection.end {
		s.repaint = true
	}
	s.selection = sshSelection{}
}

func (s *sshTerminal) historyRows() int {
	if s.IsAltScreen() {
		return 0
	}
	return s.ScrollbackLen()
}

func (s *sshTerminal) syncScrollbackLimit(lines int) {
	history := s.Scrollback()
	if lines == history.MaxLines() {
		return
	}
	evicted := history.Len() - lines
	if evicted > 0 {
		// The emulator trims by reslicing, so release the discarded rows first.
		clear(history.Lines()[:evicted])
	}
	s.SetScrollbackSize(lines)
	if evicted > 0 && !s.IsAltScreen() {
		s.shiftSelection(evicted)
		s.offset = min(s.offset, history.Len())
		s.repaint = true
	}
}

func (s *sshTerminal) shiftSelection(evicted int) {
	if min(s.selection.anchor.Y, s.selection.end.Y) < evicted {
		s.clearSelection()
		return
	}
	s.selection.anchor.Y -= evicted
	s.selection.end.Y -= evicted
}

func (s *sshTerminal) screenCell(x, row, history int) *uv.Cell {
	if row < history {
		return s.ScrollbackCellAt(x, row)
	}
	return s.CellAt(x, row-history)
}

func (s *sshTerminal) glyphStart(x, row, history int) int {
	for x > 0 {
		cell := s.screenCell(x, row, history)
		if cell == nil || cell.Width != 0 {
			break
		}
		x--
	}
	return x
}

func (s *sshTerminal) writeOutput(data []byte) {
	s.repaint = true
	if s.offset == 0 && !s.selection.dragging && s.selection.anchor == s.selection.end {
		s.Emulator.Write(data)
		return
	}

	// A retained history line keeps its cell addresses when older rows expire.
	history, alternate := s.historyRows(), s.IsAltScreen()
	var reference *uv.Cell
	row := history - 1
	for ; row >= 0; row-- {
		if reference = s.ScrollbackCellAt(0, row); reference != nil {
			break
		}
	}
	s.Emulator.Write(data)
	rows := s.historyRows()
	if alternate != s.IsAltScreen() || rows < history {
		s.clearSelection()
		s.offset = 0
		return
	}
	evicted := 0
	if reference != nil {
		position := min(row, rows-1)
		for position >= 0 && s.ScrollbackCellAt(0, position) != reference {
			position--
		}
		if position < 0 {
			// If the history filled with new rows, show the oldest retained row.
			s.clearSelection()
			if s.offset > 0 && rows == s.Scrollback().MaxLines() {
				s.offset = rows
			}
			return
		}
		evicted = row - position
	}
	if s.offset > 0 || s.selection.dragging {
		s.offset = min(s.offset+rows-history+evicted, rows)
	}
	s.shiftSelection(evicted)
}

func (s *sshTerminal) selectedText() string {
	selection := s.selection
	if selection.anchor == selection.end {
		return ""
	}
	var text, line strings.Builder
	history, width := s.historyRows(), s.Width()
	firstRow, lastRow := min(selection.anchor.Y, selection.end.Y), max(selection.anchor.Y, selection.end.Y)
	for row := firstRow; row <= lastRow; row++ {
		if row != firstRow {
			text.WriteByte('\n')
		}
		start, end := selection.columns(row, width)
		if start < end {
			start = s.glyphStart(start, row, history)
		}
		for x := start; x < end; x++ {
			cell := s.screenCell(x, row, history)
			switch {
			case cell == nil:
				line.WriteByte(' ')
			case cell.Width == 0:
				// A wide glyph's continuation has no text of its own.
			case cell.Style.Attrs&uv.AttrConceal != 0:
				line.WriteString(strings.Repeat(" ", cell.Width))
			default:
				line.WriteString(cell.Content)
			}
		}
		content := line.String()
		if end == width {
			content = strings.TrimRight(content, " ")
		}
		text.WriteString(content)
		line.Reset()
	}
	return text.String()
}
