package app

import (
	"context"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/onix-engine/onix/input"
	"github.com/onix-engine/onix/module"
	"onrdp/internal/remotefs"
)

const filePathMatchLimit = 6

// Each new parent gets its own edit so a late reply cannot replace newer matches.
type filePathEdit struct {
	parent   string
	cancel   context.CancelFunc
	dir      *remotefs.Directory
	prefix   string
	matches  []string
	selected int
}

func (m *Mod) editingRemoteFile() bool {
	return m.fileRename != nil || m.files != nil && m.files.panel.pathEdit != nil
}

func (m *Mod) beginFilePath() {
	if !m.hasRemoteFiles() || m.confirm != "" || m.picker != nil {
		return
	}
	f := &m.files.panel
	if f.open && f.cancel == nil && f.pathEdit == nil {
		m.releaseDesktopInput()
		f.pathEdit = &filePathEdit{selected: -1}
	}
}

func (m *Mod) closeFilePath() {
	if m.files == nil || m.files.panel.pathEdit == nil {
		return
	}
	if cancel := m.files.panel.pathEdit.cancel; cancel != nil {
		cancel()
	}
	m.files.panel.pathEdit = nil
	m.dirty = true
}

func (f *filePanel) normalizePath(value string) string {
	if f.dir != nil && f.dir.Windows {
		value = strings.ReplaceAll(value, "\\", "/")
		if len(value) >= 2 && value[1] == ':' {
			value = "/" + value
		}
	}
	return value
}

func (f *filePanel) resolvePath(value string) string {
	value = f.normalizePath(value)
	if path.IsAbs(value) {
		return path.Clean(value)
	}
	return path.Join(f.location(), value)
}

func (m *Mod) inputFilePath(value string) {
	m.beginFilePath()
	if m.files == nil || m.files.panel.pathEdit == nil {
		return
	}
	m.dirty = true
	s := m.files
	f := &s.panel
	base, prefix := path.Split(f.normalizePath(value))
	parent := f.resolvePath(base)
	if value == "" {
		parent = ""
	}
	// Reuse the parent listing while the user types the last component.
	if parent != f.pathEdit.parent {
		if cancel := f.pathEdit.cancel; cancel != nil {
			cancel()
		}
		f.pathEdit = &filePathEdit{parent: parent}
		if parent == f.location() && f.dir != nil {
			f.pathEdit.dir = f.dir
		} else if parent != "" {
			s.lookupFilePath(f.pathEdit)
		}
	}
	f.pathEdit.prefix = prefix
	f.pathEdit.filter()
}

func (s *fileSession) lookupFilePath(lookup *filePathEdit) {
	ctx, cancel := context.WithCancel(s.ctx)
	lookup.cancel = cancel
	run := s.panel.run
	s.workers.Go(func() {
		defer cancel()
		select {
		case <-ctx.Done():
			return
		case <-time.After(150 * time.Millisecond):
		}
		s.fileMu.Lock()
		defer s.fileMu.Unlock()
		if ctx.Err() != nil {
			return
		}
		dir, err := run(ctx, remotefs.FileRequest{Dir: lookup.parent})
		if err == nil && ctx.Err() == nil {
			s.post(&remoteFileUpdate{lookup: lookup, dir: dir})
		}
	})
}

func (e *filePathEdit) filter() {
	e.matches = e.matches[:0]
	e.selected = -1
	if e.dir == nil {
		return
	}
	for _, entry := range e.dir.Entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), e.prefix) {
			e.matches = append(e.matches, path.Join(e.parent, entry.Name()))
			if len(e.matches) == filePathMatchLimit {
				break
			}
		}
	}
}

func (m *Mod) chooseFilePath(index string) {
	if m.files == nil {
		return
	}
	edit := m.files.panel.pathEdit
	i, err := strconv.Atoi(index)
	if edit != nil && err == nil && i >= 0 && i < len(edit.matches) {
		m.navigateFilePath(edit.matches[i])
	}
}

func (m *Mod) submitFilePath(value string) {
	if !m.hasRemoteFiles() || m.files.panel.pathEdit == nil {
		return
	}
	f := &m.files.panel
	if edit := f.pathEdit; edit.selected >= 0 {
		m.navigateFilePath(edit.matches[edit.selected])
	} else if value != "" {
		m.navigateFilePath(f.resolvePath(value))
	} else {
		m.closeFilePath()
	}
}

func (m *Mod) navigateFilePath(dir string) {
	m.closeFilePath()
	m.files.startFileRequest(remotefs.FileRequest{Dir: dir})
}

func (m *Mod) syncFilePath(c *module.Context) {
	if !m.hasRemoteFiles() || !m.files.panel.open {
		return
	}
	f := &m.files.panel
	content := c.Content()
	if edit := f.pathEdit; edit != nil {
		state, ok := content.Resource[*input.State]()
		if !ok || state.Composing() {
			return
		}
		n := len(edit.matches)
		switch {
		case state.KeyPressed(input.KeyEscape) && !state.KeyPressedDuringComposition(input.KeyEscape):
			m.closeFilePath()
		case n > 0 && state.KeyPressed(input.KeyDown) && !state.KeyPressedDuringComposition(input.KeyDown):
			edit.selected = (edit.selected + 1) % n
			m.dirty = true
		case n > 0 && state.KeyPressed(input.KeyUp) && !state.KeyPressedDuringComposition(input.KeyUp):
			edit.selected = (max(0, edit.selected) + n - 1) % n
			m.dirty = true
		}
	}
	if f.pathEdit == nil && m.dirty {
		m.value(c, "sftp-path", f.location())
	}
}

func (m *Mod) renderFilePath(f *filePanel) {
	field := m.node("sftp-path")
	if f.cancel != nil {
		field.SetAttribute("disabled", "")
	} else {
		field.RemoveAttribute("disabled")
	}
	list := m.node("sftp-matches")
	list.Clear()
	field.RemoveAttribute("aria-activedescendant")
	edit := f.pathEdit
	show := edit != nil && len(edit.matches) != 0
	field.SetAttribute("aria-expanded", strconv.FormatBool(show))
	list.SetHidden(!show)
	if !show {
		return
	}
	for i, match := range edit.matches {
		id := "sftp-match:" + strconv.Itoa(i)
		row := m.pickerItem(id, path.Base(match)+"/")
		row.SetAttribute("title", match)
		row.SetAttribute("role", "option")
		row.SetAttribute("aria-selected", strconv.FormatBool(i == edit.selected))
		if i == edit.selected {
			field.SetAttribute("aria-activedescendant", id)
		}
		list.Append(row)
	}
}
