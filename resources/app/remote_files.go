package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/onix-engine/onix/input"
	"github.com/onix-engine/onix/module"
	"github.com/onix-engine/onix/scene"
	"github.com/onix-engine/onix/ui"
	"github.com/onix-engine/onix/window"
	"github.com/onix-engine/onix/window/filedialog"

	"onrdp/internal/i18n"
	"onrdp/internal/rdpclient"
	"onrdp/internal/remotefs"
)

const remoteFilePageSize = 50

// File state belongs to the connection, including during background transfers
// and when the tab moves to a separate window.
type fileSession struct {
	ctx     context.Context
	stop    context.CancelFunc
	workers sync.WaitGroup
	fileMu  sync.Mutex
	updates chan *remoteFileUpdate
	wake    func()
	panel   filePanel
}

func (tab *connectionTab) openFiles(run remotefs.FileRunner) {
	tab.closeFiles()
	ctx, stop := context.WithCancel(context.Background())
	tab.files = &fileSession{ctx: ctx, stop: stop, updates: make(chan *remoteFileUpdate, 16), wake: tab.target.wake, panel: filePanel{run: run}}
}

func (tab *connectionTab) closeFiles() {
	if s := tab.files; s != nil {
		s.stop()
		s.workers.Wait()
		tab.files = nil
	}
}

func (s *fileSession) post(u *remoteFileUpdate) {
	select {
	case s.updates <- u:
		s.wake()
	case <-s.ctx.Done():
	}
}

func (tab *connectionTab) drainFiles() bool {
	s := tab.files
	if s == nil {
		return false
	}
	for range len(s.updates) {
		s.panel.apply(<-s.updates)
	}
	dirty := s.panel.dirty
	s.panel.dirty = false
	return dirty
}

type filePanel struct {
	run              remotefs.FileRunner
	open, dirty      bool
	dir              *remotefs.Directory
	pathEdit         *filePathEdit
	offset, selected int
	marked           map[int]bool // Non-nil while selecting across pages of this listing.
	action           remotefs.FileAction
	cancel           context.CancelFunc
	done, total      int64
	err              error
}

type remoteFileUpdate struct {
	lookup      *filePathEdit
	progress    bool
	done, total int64
	removed     []string
	dir         *remotefs.Directory
	err         error
}

func (s *fileSession) startFileRequest(req remotefs.FileRequest) {
	f := &s.panel
	if f.run == nil || f.cancel != nil {
		return
	}
	run := f.run
	ctx, cancel := context.WithCancel(s.ctx)
	f.cancel, f.action, f.dirty = cancel, req.Action, true
	f.err, f.done, f.total = nil, 0, 0
	batch := req.Action == remotefs.DeleteFile || req.Action == remotefs.MoveFile
	if batch {
		f.total = int64(len(req.Targets()))
	}
	s.workers.Go(func() {
		defer cancel()
		s.fileMu.Lock()
		defer s.fileMu.Unlock()
		var last time.Time
		var completed int64
		req.Progress = func(done, total int64) {
			completed = done
			if batch && done == total {
				return
			}
			if time.Since(last) >= 150*time.Millisecond {
				last = time.Now()
				s.post(&remoteFileUpdate{progress: true, done: done, total: total})
			}
		}
		dir, err := run(ctx, req)
		if batch {
			names := req.Targets()
			if err == nil {
				completed = int64(len(names))
			} else if req.Action == remotefs.DeleteFile && errors.Is(err, os.ErrPermission) {
				err = i18n.NewError("删除失败，当前用户没有删除权限。")
			}
			if completed > 0 {
				// Reflect completed changes even if the refresh fails or the user stops.
				s.post(&remoteFileUpdate{removed: names[:completed]})
			}
		}
		if (err == nil && req.Action != remotefs.ListFiles && req.Action != remotefs.DownloadFile) || (batch && completed > 0) {
			var refreshErr error
			dir, refreshErr = run(s.ctx, remotefs.FileRequest{Action: remotefs.ListFiles, Dir: req.Dir})
			if refreshErr != nil && err == nil {
				err = i18n.NewError("操作已完成，但刷新目录失败（%s）", refreshErr)
			}
		}
		s.post(&remoteFileUpdate{dir: dir, err: err})
	})
}

func (f *filePanel) apply(update *remoteFileUpdate) {
	if update.lookup != nil {
		if edit := f.pathEdit; edit == update.lookup {
			edit.dir = update.dir
			edit.filter()
			f.dirty = true
		}
		return
	}
	if f.cancel == nil {
		return // The session is already closed.
	}
	f.dirty = true
	if update.progress {
		f.done, f.total = update.done, update.total
		return
	}
	if len(update.removed) > 0 {
		f.done = int64(len(update.removed))
		removed := make(map[string]bool, len(update.removed))
		for _, name := range update.removed {
			removed[name] = true
		}
		dir := *f.dir
		dir.Entries = nil
		for _, entry := range f.dir.Entries {
			if !removed[entry.Name()] {
				dir.Entries = append(dir.Entries, entry)
			}
		}
		f.dir, f.selected, f.marked = &dir, -1, nil
		f.offset = min(f.offset, max(0, len(dir.Entries)-1)/remoteFilePageSize*remoteFilePageSize)
		return
	}
	f.cancel, f.err = nil, update.err
	if dir := update.dir; dir != nil {
		if f.dir == nil || dir.Path != f.dir.Path || f.offset >= len(dir.Entries) {
			f.offset = 0
		}
		f.dir, f.selected, f.marked = dir, -1, nil
	}
}

func (f *filePanel) beginMulti() {
	if f.marked == nil {
		f.marked = make(map[int]bool)
		if f.selection() != nil {
			f.marked[f.selected] = true
		}
	}
}

func (f *filePanel) selectRow(i int, toggle, extend bool) {
	if toggle || extend {
		f.beginMulti()
	}
	if f.marked != nil {
		if extend && f.selected >= 0 {
			for j := min(i, f.selected); j <= max(i, f.selected); j++ {
				f.marked[j] = true
			}
			return
		}
		if f.marked[i] {
			delete(f.marked, i)
		} else {
			f.marked[i] = true
		}
	}
	f.selected = i
}

func (f *filePanel) selectedNames() []string {
	if f.marked == nil {
		if entry := f.selection(); entry != nil {
			return []string{entry.Name()}
		}
		return nil
	}
	names := make([]string, 0, len(f.marked))
	for i, entry := range f.dir.Entries {
		if f.marked[i] {
			names = append(names, entry.Name())
		}
	}
	return names
}

func (f *filePanel) selection() os.FileInfo {
	if f.dir == nil || f.selected < 0 || f.selected >= len(f.dir.Entries) {
		return nil
	}
	return f.dir.Entries[f.selected]
}

func (f *filePanel) driveList() bool {
	return f.dir != nil && f.dir.Windows && f.dir.Path == "/"
}

func (f *filePanel) location() string {
	if f.dir == nil {
		return "."
	}
	return f.dir.Path
}

func (m *Mod) hasRemoteFiles() bool {
	return m.page == "rdp" && m.files != nil && m.files.panel.run != nil && m.status.State == rdpclient.StateConnected
}

func (m *Mod) closeRemoteFileMenu() {
	if m.remoteFileMenu {
		m.remoteFileMenu = false
		m.hide("sftp-menu", true)
		m.dirty = true
	}
}

func (m *Mod) remoteFilePointer(c *module.Context, event scene.InputEvent) bool {
	if m.files.panel.pathEdit != nil && event.Kind == scene.InputEventPress {
		field, _ := m.node("sftp-path").Bounds()
		list, _ := m.node("sftp-matches").Bounds()
		if containsPoint(list, event.X, event.Y) {
			return true
		}
		if !containsPoint(field, event.X, event.Y) {
			m.closeFilePath()
		}
	}
	if m.remoteFileMenu {
		bounds, _ := m.node("sftp-menu").Bounds()
		if containsPoint(bounds, event.X, event.Y) {
			return true
		}
		if event.Kind == scene.InputEventPress || event.Kind == scene.InputEventWheel {
			m.closeRemoteFileMenu()
		}
	}
	if event.Kind != scene.InputEventPress || event.Button != input.MouseRight || m.confirm != "" || !m.hasRemoteFiles() {
		return false
	}
	f := &m.files.panel
	if !f.open || f.cancel != nil || f.dir == nil || f.driveList() && len(f.dir.Entries) == 0 {
		return false
	}
	for _, id := range []string{"rdp-toolbar", "tool-panels", "ssh-copy-menu"} {
		if bounds, ok := m.node(id).Bounds(); ok && containsPoint(bounds, event.X, event.Y) {
			return false
		}
	}

	// Secondary clicks arrive on the HTML surface. Undo the scroll offsets
	// of both the panel and the file list before testing row layout bounds.
	x, y := event.X, event.Y
	content := c.Content()
	for _, id := range []string{"sftp-panel", "sftp-scroll"} {
		node, _ := content.HTMLNode(content.Root(), id)
		bounds, ok := node.Bounds()
		if !ok || !containsPoint(bounds, x, y) {
			return false
		}
		if area, ok := node.ScrollContainer(); ok {
			if scroll, ok := content.Get[scene.UIScroll](area); ok {
				x -= scroll.Position[0]
				y -= scroll.Position[1]
			}
		}
	}
	f.selected = -1
	list := m.node("sftp-list")
	for i := f.offset; i < min(len(f.dir.Entries), f.offset+remoteFilePageSize); i++ {
		row, _ := list.FindByID("sftp-row:" + strconv.Itoa(i))
		if bounds, ok := row.Bounds(); ok && containsPoint(bounds, x, y) {
			f.selected = i
			break
		}
	}
	m.releaseDesktopInput()
	m.hideToolbarTooltip()
	entry := f.selection()
	if !f.marked[f.selected] {
		f.marked = nil
	}
	single := entry != nil && len(f.marked) <= 1
	open := single && (entry.IsDir() || entry.Mode()&os.ModeSymlink != 0)
	download := single && entry.Mode().IsRegular()
	m.hide("sftp-open", !open)
	m.hide("sftp-download", !download)
	m.hide("sftp-rename", !single || f.driveList())
	m.hide("sftp-upload", f.driveList())
	m.hide("sftp-mkdir", f.driveList())
	m.hide("sftp-move", entry == nil || f.dir.NoMove)
	m.hide("sftp-delete", entry == nil || f.driveList())
	rows := 2 // Upload and new folder always apply to the current directory.
	if entry != nil {
		rows++
		if !f.dir.NoMove {
			rows++
		}
	}
	if single {
		rows++
	}
	if open || download {
		rows++
	}
	if f.driveList() {
		if !open {
			return true
		}
		rows = 1
	}
	m.placePopup("sftp-menu", popupPoint{event.X, event.Y}, compactMenuWidth, menuHeight(rows))
	m.hide("sftp-menu", false)
	m.remoteFileMenu, m.dirty = true, true
	return true
}

func (m *Mod) clickRemoteFile(c *module.Context, id string) {
	if !m.hasRemoteFiles() || m.confirm != "" {
		return
	}
	f := &m.files.panel
	m.dirty = true
	if id == "sftp-toggle" || id == "sftp-close" {
		m.closeSSHCopyMenu()
		m.hideToolbarTooltip()
		f.open = id == "sftp-toggle" && !f.open
		if f.open {
			m.toolbar.info, m.toolbar.keys = false, false
			m.files.startFileRequest(remotefs.FileRequest{Dir: f.location()})
		}
		m.renderToolbar()
		// Resize and repaint before Onix can present the old terminal texture
		// centered in the new stage, even on a frame without a fixed update.
		if err := c.Content().SyncHTML(); err != nil {
			m.toast(err)
			return
		}
		if m.ssh != nil {
			m.updateSSHFrame()
		}
		return
	}
	if !f.open {
		return
	}
	if f.cancel != nil {
		if id == "sftp-cancel" {
			f.cancel()
		}
		return
	}

	req := remotefs.FileRequest{Dir: f.location()}
	switch id {
	case "sftp-refresh":
		m.files.startFileRequest(req)
		return
	case "sftp-home":
		m.files.startFileRequest(remotefs.FileRequest{Dir: "."})
		return
	}
	if f.dir == nil {
		return
	}
	if value, ok := strings.CutPrefix(id, "sftp-row:"); ok {
		i, err := strconv.Atoi(value)
		if err != nil || i < f.offset || i >= min(len(f.dir.Entries), f.offset+remoteFilePageSize) {
			return
		}
		var toggle, extend bool
		if state, ok := c.Content().Resource[*input.State](); ok {
			toggle = state.KeyHeld(input.KeyLeftControl) || state.KeyHeld(input.KeyRightControl) ||
				state.KeyHeld(input.KeyLeftSuper) || state.KeyHeld(input.KeyRightSuper)
			extend = state.KeyHeld(input.KeyLeftShift) || state.KeyHeld(input.KeyRightShift)
		}
		if f.selected != i || f.marked != nil || toggle || extend {
			f.selectRow(i, toggle, extend)
			f.err, f.action = nil, remotefs.ListFiles
			return
		}
		id = "sftp-open"
	}
	if f.driveList() && id != "sftp-open" && id != "sftp-up" {
		return
	}
	switch id {
	case "sftp-multi":
		if f.marked == nil {
			f.beginMulti()
		} else {
			f.marked, f.selected = nil, -1
		}
		f.err, f.action = nil, remotefs.ListFiles
	case "sftp-all":
		if f.marked == nil {
			return
		}
		if len(f.marked) == len(f.dir.Entries) {
			clear(f.marked)
			f.selected = -1
		} else {
			for i := range f.dir.Entries {
				f.marked[i] = true
			}
		}
	case "sftp-delete", "sftp-delete-selected", "sftp-move", "sftp-move-selected":
		names := f.selectedNames()
		if len(names) == 0 {
			return
		}
		if len(names) == 1 {
			req.Name = names[0]
		} else {
			req.Names = names
		}
		if id == "sftp-move" || id == "sftp-move-selected" {
			if f.dir.NoMove {
				return
			}
			req.Action = remotefs.MoveFile
			m.showRemoteFileDialog(c, req, "移动到文件夹", "")
		} else {
			req.Action = remotefs.DeleteFile
			m.showRemoteFileDialog(c, req, "删除远程项目？", "")
		}
	case "sftp-prev", "sftp-next":
		if id == "sftp-prev" && f.offset > 0 {
			f.offset -= remoteFilePageSize
		} else if id == "sftp-next" && f.offset+remoteFilePageSize < len(f.dir.Entries) {
			f.offset += remoteFilePageSize
		}
		if f.marked == nil {
			f.selected = -1
		}
		f.action, f.err = remotefs.ListFiles, nil
	case "sftp-up":
		m.files.startFileRequest(remotefs.FileRequest{Dir: path.Dir(req.Dir)})
	case "sftp-mkdir", "sftp-mkdir-button":
		req.Action = remotefs.MakeDirectory
		m.showRemoteFileDialog(c, req, "新建文件夹", "")
	case "sftp-upload", "sftp-upload-button":
		req.Action = remotefs.UploadFile
		m.chooseFileTransfer(req)
	default:
		entry := f.selection()
		if entry == nil {
			return
		}
		req.Name = entry.Name()
		switch id {
		case "sftp-open":
			if entry.IsDir() || entry.Mode()&os.ModeSymlink != 0 {
				m.files.startFileRequest(remotefs.FileRequest{Dir: path.Join(req.Dir, req.Name)})
			}
		case "sftp-download":
			if entry.Mode().IsRegular() {
				req.Action = remotefs.DownloadFile
				m.chooseFileTransfer(req)
			}
		case "sftp-rename":
			req.Action = remotefs.RenameFile
			m.fileRename = &remoteFileEdit{m.files, req, req.Name, true}
		}
	}
}

func (m *Mod) chooseFileTransfer(req remotefs.FileRequest) {
	filedialog.Register()
	options := window.FileDialogOptions{Title: m.tr("选择要上传的文件")}
	if req.Action == remotefs.DownloadFile {
		options = window.FileDialogOptions{Mode: window.FileDialogFolder, Title: m.tr("选择下载目录")}
	}
	choose := window.OpenFileDialog
	if m.host != nil && m.host.Context != nil {
		choose = m.host.Context.OpenFileDialog
	}
	paths, err := choose(options)
	if err != nil {
		m.toast(err)
		return
	}
	if len(paths) == 0 || paths[0] == "" {
		return
	}
	req.LocalPath = paths[0]
	if req.Action == remotefs.UploadFile {
		req.Name = filepath.Base(req.LocalPath)
	}
	m.files.startFileRequest(req)
}

type remoteFileEdit struct {
	session *fileSession
	request remotefs.FileRequest
	value   string
	focus   bool
}

func (m *Mod) finishRemoteFileRename(save bool) {
	d := m.fileRename
	if d == nil {
		return
	}
	m.fileRename = nil
	m.dirty = true
	if save && m.files == d.session && m.hasRemoteFiles() && d.value != d.request.Name {
		d.request.NewName = d.value
		m.files.startFileRequest(d.request)
	}
}

func (m *Mod) syncRemoteFileRename(c *module.Context) {
	d := m.fileRename
	if d == nil {
		return
	}
	content := c.Content()
	if m.files != d.session || !m.hasRemoteFiles() || !m.files.panel.open {
		m.finishRemoteFileRename(false)
		return
	}
	if state, ok := content.Resource[*input.State](); ok && state.KeyPressed(input.KeyEscape) && !state.KeyPressedDuringComposition(input.KeyEscape) {
		m.finishRemoteFileRename(false)
		return
	}
	if !d.focus {
		return
	}
	field, ok := content.HTMLControl(content.Root(), "sftp-rename-name-input")
	if !ok || !content.Focus(field) {
		return
	}
	d.focus = false
	if edit := content.Mut[ui.TextField](field); edit != nil {
		name := d.value
		if entry := m.files.panel.selection(); entry != nil && !entry.IsDir() {
			if dot := strings.LastIndexByte(name, '.'); dot > 0 {
				name = name[:dot]
			}
		}
		edit.Anchor, edit.Caret = 0, utf8.RuneCountInString(name)
	}
	revealEditorRow(c, "sftp-scroll", "sftp-rename-edit")
}

func (m *Mod) showRemoteFileDialog(c *module.Context, req remotefs.FileRequest, title, value string) {
	edit := req.Action != remotefs.DeleteFile
	m.fileDialog = &remoteFileEdit{m.files, req, value, edit}
	m.hide("confirm-file", !edit)
	if edit {
		if req.Action == remotefs.MoveFile {
			m.requestConfirm("remote-files", title, "将 %d 个项目移动到已有的远程文件夹。请输入绝对路径或相对于 %s 的路径。", len(req.Targets()), strconv.Quote(req.Dir))
			m.text("confirm-ok", m.tr("移动"))
		} else {
			m.requestConfirm("remote-files", title, "")
		}
		m.class("confirm-ok", "primary")
		m.node("confirm-file-name").SetAttribute("aria-label", m.tr(title))
		m.value(c, "confirm-file-name", value)
	} else {
		if len(req.Names) > 1 {
			m.requestConfirm("remote-files", title, "将永久删除 %s 中选中的 %d 个项目及其全部内容。此操作无法撤销。", strconv.Quote(req.Dir), len(req.Names))
		} else {
			m.requestConfirm("remote-files", title, "将永久删除 %s 及其全部内容。此操作无法撤销。", strconv.Quote(path.Join(req.Dir, req.Name)))
		}
		m.text("confirm-ok", m.tr("删除"))
	}
}

func (m *Mod) syncRemoteFileDialog(c *module.Context) {
	d := m.fileDialog
	if d == nil {
		return
	}
	if m.files != d.session || !m.hasRemoteFiles() {
		m.finishRemoteFileDialog(false)
		return
	}
	content := c.Content()
	if d.focus {
		if field, ok := content.HTMLControl(content.Root(), "confirm-file-name"); ok {
			content.SetControlValue(field, d.value)
			d.focus = !content.Focus(field)
		}
	}
	if state, ok := content.Resource[*input.State](); ok && state.KeyPressed(input.KeyEscape) && !state.KeyPressedDuringComposition(input.KeyEscape) {
		m.finishRemoteFileDialog(false)
	}
}

func (m *Mod) finishRemoteFileDialog(submit bool) {
	d := m.fileDialog
	if submit && m.files == d.session && m.hasRemoteFiles() {
		req := d.request
		if req.Action == remotefs.MakeDirectory {
			req.Name = d.value
		} else if req.Action == remotefs.MoveFile {
			if d.value == "" {
				return
			}
			req.Destination = m.files.panel.resolvePath(d.value)
		}
		m.files.startFileRequest(req)
	}
	m.fileDialog = nil
	m.confirm = ""
	m.hide("confirm-file", true)
	m.hide("confirm-modal", true)
	m.dirty = true
}

func fileSize(n int64) string {
	size := float64(n)
	for _, unit := range []string{"B", "KiB", "MiB", "GiB", "TiB"} {
		if size < 1024 || unit == "TiB" {
			if unit == "B" {
				return fmt.Sprintf("%d B", n)
			}
			return fmt.Sprintf("%.1f %s", size, unit)
		}
		size /= 1024
	}
	return ""
}

func (m *Mod) fileStatus(f *filePanel) string {
	batch := f.action == remotefs.MoveFile || f.action == remotefs.DeleteFile
	switch {
	case f.cancel != nil:
		if f.action == remotefs.UploadFile || f.action == remotefs.DownloadFile {
			return m.tr("正在传输…") + " " + fileSize(f.done) + " / " + fileSize(f.total)
		}
		if batch {
			return m.tr("正在处理…") + fmt.Sprintf(" %d / %d", f.done, f.total)
		}
		return m.tr("正在处理…")
	case batch && errors.Is(f.err, context.Canceled):
		return m.tr("操作已停止，已完成的更改会保留。")
	case errors.Is(f.err, context.Canceled):
		return m.tr("传输已取消")
	case f.err != nil:
		if batch && f.done > 0 && f.done < f.total {
			return m.tr("已完成 %d/%d。%s", f.done, f.total, i18n.ErrorText(m.language, f.err))
		}
		return i18n.ErrorText(m.language, f.err)
	case f.marked != nil:
		return m.tr("已选 %d 项", len(f.marked))
	case f.action == remotefs.DownloadFile || f.action == remotefs.UploadFile:
		return m.tr("传输完成")
	case f.dir != nil:
		count := len(f.dir.Entries)
		if count > remoteFilePageSize {
			return fmt.Sprintf("%d–%d / %d", f.offset+1, min(count, f.offset+remoteFilePageSize), count)
		}
		return m.tr("%d 个项目", count)
	}
	return ""
}

// Keep the list in place when transfer progress changes. Bound the number
// of native controls even for directories containing thousands of files.
type remoteFileRows struct {
	dir              *remotefs.Directory
	offset, selected int
	rename           *remoteFileEdit
	multi            bool
	checked          [remoteFilePageSize]bool
}

func (m *Mod) renderRemoteFiles() {
	available := m.hasRemoteFiles()
	open := available && m.files.panel.open
	m.hide("sftp-toggle", !available)
	m.node("sftp-toggle").SetAttribute("aria-pressed", strconv.FormatBool(open))
	m.hide("sftp-panel", !open)
	m.node("rdp-page").SetAttribute("data-files", strconv.FormatBool(open))
	if !open {
		m.closeFilePath()
		m.closeRemoteFileMenu()
		if m.fileRows.dir != nil {
			m.fileRows = remoteFileRows{}
			m.node("sftp-list").Clear()
		}
		return
	}
	f := &m.files.panel
	m.renderFilePath(f)
	m.text("sftp-status", m.fileStatus(f))
	m.hide("sftp-cancel", f.cancel == nil || (f.action != remotefs.DownloadFile && f.action != remotefs.UploadFile && f.action != remotefs.DeleteFile && f.action != remotefs.MoveFile))
	m.hide("sftp-up", f.dir == nil)
	hideCreate := f.dir == nil || f.driveList() || f.cancel != nil
	m.hide("sftp-mkdir-button", hideCreate)
	m.hide("sftp-upload-button", hideCreate)
	m.hide("sftp-empty", f.dir == nil || len(f.dir.Entries) != 0 || f.cancel != nil)
	m.hide("sftp-paging", f.cancel != nil || f.dir == nil || len(f.dir.Entries) <= remoteFilePageSize)
	entry := f.selection()
	multi := f.marked != nil
	hasSelection := !f.driveList() && (len(f.marked) > 0 || (!multi && entry != nil))
	m.hide("sftp-move-selected", !hasSelection || f.dir.NoMove || f.cancel != nil)
	m.hide("sftp-delete-selected", !hasSelection || f.cancel != nil)
	m.hide("sftp-multi", f.driveList() || f.dir == nil || len(f.dir.Entries) == 0 || f.cancel != nil)
	m.node("sftp-multi").SetAttribute("aria-pressed", strconv.FormatBool(multi))
	m.hide("sftp-all", !multi || f.cancel != nil)
	m.node("sftp-all").SetAttribute("aria-pressed", strconv.FormatBool(multi && len(f.marked) == len(f.dir.Entries)))
	m.hide("sftp-detail", multi || entry == nil || f.cancel != nil || f.err != nil)
	if entry != nil {
		detail := entry.ModTime().Format("2006-01-02 15:04")
		if f.driveList() {
			detail = ""
		} else if !f.dir.NoPermissions {
			detail = entry.Mode().String() + "   " + detail
		}
		m.text("sftp-detail", detail)
	}
	rows := remoteFileRows{dir: f.dir, offset: f.offset, selected: f.selected, rename: m.fileRename, multi: multi}
	if multi {
		for i := range rows.checked {
			rows.checked[i] = f.marked[f.offset+i]
		}
	}
	if m.fileRows == rows {
		return
	}
	m.fileRows = rows
	list := m.node("sftp-list")
	list.Clear()
	if f.dir == nil {
		return
	}
	count := len(f.dir.Entries)
	for id, disabled := range map[string]bool{"sftp-prev": f.offset == 0, "sftp-next": f.offset+remoteFilePageSize >= count} {
		if disabled {
			m.node(id).SetAttribute("disabled", "")
		} else {
			m.node(id).RemoveAttribute("disabled")
		}
	}
	for i := f.offset; i < min(count, f.offset+remoteFilePageSize); i++ {
		entry := f.dir.Entries[i]
		if i == f.selected && m.fileRename != nil {
			list.Append(m.nameEditorRow("sftp-rename", "重命名", m.fileRename.value, entry.IsDir()))
			continue
		}
		row := m.node("sftp-row-template").Clone()
		row.SetAttribute("id", "sftp-row:"+strconv.Itoa(i))
		row.SetAttribute("aria-pressed", strconv.FormatBool(f.marked[i] || !multi && i == f.selected))
		check, _ := row.FindByID("sftp-check")
		check.SetHidden(!multi)
		row.SetAttribute("title", entry.Name())
		icon, _ := row.FindByID("sftp-folder")
		icon.SetHidden(!entry.IsDir())
		setNode(row, "sftp-name", entry.Name())
		meta := fileSize(entry.Size())
		if entry.IsDir() {
			meta = "/"
		} else if entry.Mode()&os.ModeSymlink != 0 {
			meta = "↗"
		}
		setNode(row, "sftp-size", meta)
		list.Append(row)
	}
}
