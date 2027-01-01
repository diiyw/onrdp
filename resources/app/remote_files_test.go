package app

import (
	"context"
	"fmt"
	"image"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/onix-engine/onix/input"
	"github.com/onix-engine/onix/scene"
	"github.com/onix-engine/onix/ui"
	htmlui "github.com/onix-engine/onix/ui/html"
	"onrdp/internal/rdpclient"
	"onrdp/internal/remotefs"
	"onrdp/internal/store"
)

func testFileSession(t *testing.T) *fileSession {
	tab := &connectionTab{}
	tab.openFiles(nil)
	t.Cleanup(tab.closeFiles)
	return tab.files
}

func TestRemoteFilePanel(t *testing.T) {
	for _, width := range []int{420, 1024} {
		t.Run(fmt.Sprint(width), func(t *testing.T) { testRemoteFilePanel(t, width) })
	}
}

// Onix can present a layout change after dispatching a click and before
// the next fixed update. The old texture would be centered in the new stage.
func TestRemoteFilePanelFirstFrame(t *testing.T) {
	for _, width := range []int{1020, 420} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			c, m, runtime := mountRuntimeSize(t, width, 696)
			ctx, cancel := context.WithCancel(t.Context())
			s := &sshTerminal{Emulator: newSSHEmulator(80, 24), ctx: ctx, cancel: cancel, events: make(chan sshEvent, 4), resize: make(chan image.Point, 1)}
			fs := testFileSession(t)
			fs.panel.run = func(context.Context, remotefs.FileRequest) (*remotefs.Directory, error) {
				return &remotefs.Directory{Path: "/home"}, nil
			}
			tab := &connectionTab{files: fs, ssh: s, frame: &frameTexture{}, status: rdpclient.Snapshot{State: rdpclient.StateConnected}}
			m.tabs = append(m.tabs, tab)
			m.activateTab(tab)
			syncLayout := func() {
				t.Helper()
				if err := c.Content().SyncHTML(); err != nil {
					t.Fatal(err)
				}
			}
			syncLayout()
			m.updateSSH()
			syncLayout()
			for _, id := range []string{"sftp-toggle", "sftp-close", "sftp-toggle", "sftp-toggle"} {
				if err := runtime.HandleHTMLEvent(htmlui.Event{Entity: c.Content().Root(), ID: id, Kind: htmlui.EventClick}); err != nil {
					t.Fatal(err)
				}
				syncLayout()
				stage, _ := m.node("rdp-stage").Bounds()
				dx := int(stage.Width) - tab.frame.width
				dy := int(stage.Height) - tab.frame.height
				if dx < 0 || dx >= sshCellWidth || dy < 0 || dy >= sshCellHeight {
					t.Errorf("%s first frame %dx%d does not fit stage %.0fx%.0f", id, tab.frame.width, tab.frame.height, stage.Width, stage.Height)
				}
				version := tab.frame.version
				fs.workers.Wait()
				m.updateSSH()
				syncLayout()
				if tab.frame.version != version {
					t.Errorf("%s needed a second frame to resize the terminal", id)
				}
			}
		})
	}
}

func testRemoteFilePanel(t *testing.T, width int) {
	c, m, runtime, world := mountRuntimeWorldSize(t, width, 700)
	h := store.Host{ID: store.NewID(), Name: "build", Protocol: store.SSH, Address: "localhost", Port: 22, User: "tester", Password: "test"}
	if err := m.vault.SaveHost(h); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	s := &sshTerminal{Emulator: newSSHEmulator(80, 24), ctx: ctx, cancel: cancel, events: make(chan sshEvent, 32), resize: make(chan image.Point, 1)}
	fs := testFileSession(t)
	tab := &connectionTab{files: fs, ssh: s, selected: h.ID, frame: &frameTexture{tabID: h.ID}, status: rdpclient.Snapshot{State: rdpclient.StateConnected}}
	m.tabs = append(m.tabs, tab)
	m.activateTab(tab)
	syncUI := func() {
		t.Helper()
		if err := runtime.Update(1.0 / 60); err != nil {
			t.Fatal(err)
		}
		if err := c.Content().SyncHTML(); err != nil {
			t.Fatal(err)
		}
	}
	event := func(id string, kind htmlui.EventKind, value string) {
		t.Helper()
		if err := runtime.HandleHTMLEvent(htmlui.Event{Entity: c.Content().Root(), ID: id, Kind: kind, Value: value}); err != nil {
			t.Fatal(err)
		}
		fs.workers.Wait()
		syncUI()
	}
	click := func(id string) { t.Helper(); event(id, htmlui.EventClick, "") }
	syncUI()
	if visible(m.node("sftp-toggle")) {
		t.Fatal("offered files without SFTP capability")
	}
	folder, err := os.Stat("icons")
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Stat("app.html")
	if err != nil {
		t.Fatal(err)
	}
	var calls []remotefs.FileRequest
	fs.panel.run = func(ctx context.Context, req remotefs.FileRequest) (*remotefs.Directory, error) {
		calls = append(calls, req)
		if req.Action != remotefs.ListFiles {
			return nil, nil
		}
		if req.Dir == "/home/icons" {
			return &remotefs.Directory{Path: req.Dir}, nil
		}
		entries := []os.FileInfo{folder}
		for range remoteFilePageSize {
			entries = append(entries, file)
		}
		return &remotefs.Directory{Path: "/home", Entries: entries}, nil
	}
	m.renderToolbar()
	syncUI()
	if !visible(m.node("sftp-toggle")) || len(calls) != 0 {
		t.Fatal("SFTP must open on demand")
	}
	click("sftp-toggle")
	panel, _ := m.node("sftp-panel").Bounds()
	stage, _ := m.node("rdp-stage").Bounds()
	if !m.overLocalUI(panel.X+5, panel.Y+50) {
		t.Fatal("file panel forwards input to terminal")
	}
	if width == 420 {
		if panel.Width != 420 || stage.Width != 420 || panel.Y < stage.Y+stage.Height {
			t.Fatalf("narrow window should stack panel %+v below stage %+v", panel, stage)
		}
	} else if panel.Width != 380 || stage.Width+panel.Width != 1024 || panel.X < stage.X+stage.Width {
		t.Fatalf("file panel %+v overlaps stage %+v", panel, stage)
	}
	for _, id := range []string{"sftp-title", "sftp-close", "sftp-up", "sftp-path", "sftp-upload-button", "sftp-mkdir-button", "sftp-scroll", "sftp-row:0", "sftp-status", "sftp-next"} {
		node, _ := m.root.FindByID(id)
		b, ok := node.Bounds()
		if !ok || b.Width <= 0 || b.Height <= 0 || b.X < panel.X || b.Y < panel.Y || b.X+b.Width > panel.X+panel.Width || b.Y+b.Height > panel.Y+panel.Height {
			t.Errorf("%s out of panel: %+v", id, b)
		}
	}
	if _, ok := m.root.FindByID("sftp-row:50"); ok {
		t.Fatal("rendered more than one page")
	}
	root := c.Content().Root()
	click("sftp-multi")
	click("sftp-all")
	if len(fs.panel.marked) != 51 {
		t.Fatal("select all missed a page")
	}
	click("sftp-all")
	click("sftp-row:0")
	click("sftp-next")
	click("sftp-row:50")
	if !fs.panel.marked[0] || !fs.panel.marked[50] || len(fs.panel.marked) != 2 {
		t.Fatal("lost selection across pages")
	}
	for _, id := range []string{"sftp-multi", "sftp-all", "sftp-delete-selected", "sftp-move-selected"} {
		b, ok := m.node(id).Bounds()
		if !ok || b.Width < 24 || b.X < panel.X || b.X+b.Width > panel.X+panel.Width {
			t.Fatalf("bad selection button %s: %+v", id, b)
		}
		m.updateToolbarTooltip(b.X+b.Width/2, b.Y+b.Height/2)
		if m.floatingToolbar.tooltip.text == "" {
			t.Fatalf("missing tooltip for %s", id)
		}
	}
	click("sftp-delete-selected")
	if m.fileDialog == nil || !slices.Equal(m.fileDialog.request.Names, []string{"icons", "app.html"}) {
		t.Fatal("delete dialog did not capture selection")
	}
	click("confirm-cancel")
	if len(calls) != 1 || len(fs.panel.marked) != 2 {
		t.Fatal("cancel should preserve the selection and perform no operation")
	}
	click("sftp-multi")
	click("sftp-prev")
	for _, dark := range []bool{true, false} {
		m.applyTheme(dark)
		syncUI()
		style, ok := htmlui.NodeScrollStyle(world, root, "sftp-scroll")
		want, _ := htmlui.NodeScrollStyle(world, root, "form-content")
		if !ok || !style.HasThumbColor || !style.HasTrackColor || style.ThumbColor != want.ThumbColor || style.TrackColor != want.TrackColor {
			t.Errorf("dark=%t file scrollbar %+v, want theme %+v", dark, style, want)
		}
	}
	viewport, _ := htmlui.NodeByID(world, root, "sftp-scroll")
	area, ok := viewport.ScrollContainer()
	if !ok {
		t.Fatal("missing file list scroll container")
	}
	scroll := world.GetMut[scene.UIScroll](area)
	if !scroll.Vertical || scroll.Horizontal {
		t.Fatalf("expected only vertical scrolling: %+v", scroll)
	}
	scroll.Position[1] = scroll.ViewportSize.Y() - scroll.ContentSize.Y()
	htmlui.SyncScrollContent(world)
	if err := scene.SyncUIGlobalTransformSystem("").Run(world); err != nil {
		t.Fatal(err)
	}
	clip, _ := viewport.Bounds()
	paging, _ := m.node("sftp-paging").Bounds()
	checkFooter := func(want string, atStart bool) {
		t.Helper()
		footer, _ := m.node("sftp-footer").Bounds()
		status, _ := m.node("sftp-status").Bounds()
		nav, _ := m.node("sftp-paging").Bounds()
		_, prevDisabled := attribute(c, "sftp-prev", "disabled")
		_, nextDisabled := attribute(c, "sftp-next", "disabled")
		if got := m.fileStatus(&fs.panel); got != want || prevDisabled != atStart || nextDisabled == atStart {
			t.Fatalf("range %q, disabled prev=%v next=%v", got, prevDisabled, nextDisabled)
		}
		if footer.Height > 24 || status.X+status.Width > nav.X || nav.Width < 48 || nav.X+nav.Width > panel.X+panel.Width {
			t.Fatalf("expected compact footer: %+v status %+v paging %+v", footer, status, nav)
		}
	}
	checkFooter("1–50 / 51", true)
	last, _ := htmlui.ControlByID(world, root, "sftp-row:49")
	pos := world.GetRef[scene.UIGlobalTransform](last).Matrix
	row, _ := m.root.FindByID("sftp-row:49")
	bounds, _ := row.Bounds()
	if pos[12]+bounds.Width > clip.X+clip.Width-scroll.ScrollbarSize || pos[13]+bounds.Height > clip.Y+clip.Height || clip.Y+clip.Height >= paging.Y {
		t.Fatalf("last row at (%g,%g) size %gx%g obscured: viewport %+v, scrollbar %g, paging %+v", pos[12], pos[13], bounds.Width, bounds.Height, clip, scroll.ScrollbarSize, paging)
	}
	press := func(button input.MouseButton, x, y float32) {
		t.Helper()
		if err := runtime.HandleInput(scene.InputEvent{
			Entity: root, Device: input.PointerDeviceMouse,
			Kind: scene.InputEventPress, Button: button, X: x, Y: y,
		}); err != nil {
			t.Fatal(err)
		}
		syncUI()
	}
	if visible(m.node("sftp-upload")) || visible(m.node("sftp-rename")) {
		t.Fatal("file actions visible without a context menu")
	}
	press(input.MouseRight, pos[12]+bounds.Width-4, pos[13]+bounds.Height/2)
	menu, ok := m.node("sftp-menu").Bounds()
	if !ok || menu.X+menu.Width > float32(width) || menu.Y+menu.Height > 700 || fs.panel.selected != 49 || !visible(m.node("sftp-upload")) {
		t.Fatalf("wrong menu after scrolling to the last row: %+v, selected %d", menu, fs.panel.selected)
	}
	keys := input.NewState()
	keys.PressKey(input.KeyEscape)
	m.sshKeys(keys)
	syncUI()
	if visible(m.node("sftp-menu")) {
		t.Fatal("Escape did not dismiss the file menu")
	}
	press(input.MouseRight, pos[12]+bounds.Width-4, pos[13]+bounds.Height/2)
	click("sftp-rename")
	syncUI()
	editor, _ := m.root.FindByID("sftp-rename-edit")
	box, ok := editor.Bounds()
	if !ok || box != bounds {
		t.Fatalf("inline editor %+v moved the scrolled row %+v", box, bounds)
	}
	for _, id := range []string{"sftp-rename-name-input", "sftp-rename-save", "sftp-rename-cancel"} {
		control, _ := editor.FindByID(id)
		b, ok := control.Bounds()
		if !ok || b.Width <= 0 || b.X < box.X || b.X+b.Width > box.X+box.Width || b.Y < box.Y || b.Y+b.Height > box.Y+box.Height {
			t.Errorf("%s %+v outside editor %+v", id, b, box)
		}
	}
	click("sftp-rename-cancel")
	click("sftp-next")
	click("sftp-row:50")
	checkFooter("51–51 / 51", false)
	if visible(m.node("sftp-menu")) || !visible(m.node("sftp-detail")) {
		t.Fatal("left-click should only select the file and show details")
	}
	press(input.MouseRight, clip.X+12, clip.Y+50)
	if fs.panel.selected != -1 || !visible(m.node("sftp-upload")) || !visible(m.node("sftp-mkdir")) || visible(m.node("sftp-delete")) {
		t.Fatal("blank area should offer only current-directory actions")
	}
	press(input.MouseLeft, clip.X+4, clip.Y+2)
	if visible(m.node("sftp-menu")) {
		t.Fatal("outside press did not dismiss the file menu")
	}
	press(input.MouseRight, clip.X+12, clip.Y+12)
	if !visible(m.node("sftp-download")) || visible(m.node("sftp-open")) || fs.panel.selected != 50 {
		t.Fatal("wrong file actions")
	}
	click("sftp-rename")
	syncUI()
	field, ok := c.Content().HTMLControl(root, "sftp-rename-name-input")
	if !ok || m.confirm != "" || visible(m.node("confirm-modal")) || field != c.Content().FocusedControl() || m.fileRename == nil || m.fileRename.value != "app.html" {
		t.Fatal("rename should focus the existing filename")
	}
	event("sftp-rename-name-input", htmlui.EventInput, "test.txt")
	event("sftp-rename-name-input", htmlui.EventSubmit, "test.txt")
	if m.confirm != "" || len(calls) != 3 || calls[1].Action != remotefs.RenameFile || calls[1].Name != "app.html" || calls[1].NewName != "test.txt" || calls[2].Dir != "/home" {
		t.Fatalf("rename and refresh: %+v", calls)
	}
	click("sftp-prev")
	press(input.MouseRight, clip.X+12, clip.Y+12)
	if !visible(m.node("sftp-open")) || visible(m.node("sftp-download")) || !visible(m.node("sftp-upload")) {
		t.Fatal("wrong folder actions")
	}
	click("sftp-rename")
	syncUI()
	if m.fileRename == nil || m.fileRename.value != "icons" || m.confirm != "" {
		t.Fatal("folder rename should edit the existing name inline")
	}
	click("sftp-rename-save")
	if len(calls) != 3 || m.fileRename != nil {
		t.Fatal("saving an unchanged name should just close the editor")
	}
	press(input.MouseRight, clip.X+12, clip.Y+12)
	click("sftp-delete")
	if m.confirm == "" || visible(m.node("confirm-file")) {
		t.Fatal("missing delete confirmation")
	}
	click("confirm-cancel")
	if len(calls) != 3 {
		t.Fatal("deleted without confirmation")
	}
	press(input.MouseRight, clip.X+12, clip.Y+12)
	click("sftp-open")
	if fs.panel.location() != "/home/icons" || !visible(m.node("sftp-empty")) {
		t.Fatal("failed to open directory")
	}
	press(input.MouseRight, clip.X+12, clip.Y+12)
	if !visible(m.node("sftp-upload")) || visible(m.node("sftp-rename")) {
		t.Fatal("empty directory should still allow upload")
	}
	click("sftp-mkdir")
	s.post(sshEvent{state: rdpclient.StateClosed})
	syncUI()
	if m.fileDialog != nil || m.confirm != "" || visible(m.node("sftp-panel")) || visible(m.node("sftp-toggle")) {
		t.Fatal("disconnect left the file manager open")
	}
}

func TestRemoteFileContextActions(t *testing.T) {
	for _, action := range []string{"delete", "rename", "rename-enter", "multi-delete", "multi-move"} {
		t.Run(action, func(t *testing.T) { testRemoteFileContextAction(t, action) })
	}
}

func testRemoteFileContextAction(t *testing.T, action string) {
	// An active terminal must still update its file list without a saved host.
	c, m, runtime, world := mountRuntimeWorldSize(t, 1024, 700)
	ctx, cancel := context.WithCancel(t.Context())
	s := &sshTerminal{Emulator: newSSHEmulator(80, 24), ctx: ctx, cancel: cancel, events: make(chan sshEvent, 4), resize: make(chan image.Point, 1)}
	fs := testFileSession(t)
	file, err := os.Stat("app.html")
	if err != nil {
		t.Fatal(err)
	}
	var calls []remotefs.FileRequest
	fs.panel = filePanel{open: true, selected: -1, dir: &remotefs.Directory{Path: "/home", Entries: []os.FileInfo{file}}}
	if strings.HasPrefix(action, "multi-") {
		folder, err := os.Stat("icons")
		if err != nil {
			t.Fatal(err)
		}
		fs.panel.dir.Entries = []os.FileInfo{folder, file}
	}
	fs.panel.run = func(ctx context.Context, req remotefs.FileRequest) (*remotefs.Directory, error) {
		calls = append(calls, req)
		if req.Action == remotefs.ListFiles {
			return &remotefs.Directory{Path: req.Dir}, nil
		}
		return nil, nil
	}
	tab := &connectionTab{files: fs, ssh: s, frame: &frameTexture{}, status: rdpclient.Snapshot{State: rdpclient.StateConnected}}
	m.tabs = append(m.tabs, tab)
	m.activateTab(tab)
	state, frame := launcherFrames(t, runtime, world)
	frame()
	frame()
	click := func(id string) {
		t.Helper()
		frame()
		node, _ := m.root.FindByID(id)
		b, ok := node.Bounds()
		if !ok {
			t.Fatalf("no bounds for %s", id)
		}
		x, y := float64(b.X+b.Width/2), float64(b.Y+b.Height/2)
		state.PressMouse(input.MouseLeft, x, y)
		frame()
		state.ReleaseMouse(input.MouseLeft, x, y)
		frame()
		frame()
	}
	openMenu := func() {
		frame()
		t.Helper()
		row, _ := m.root.FindByID("sftp-row:0")
		b, _ := row.Bounds()
		if err := runtime.HandleInput(scene.InputEvent{
			Entity: c.Content().Root(), Device: input.PointerDeviceMouse,
			Kind: scene.InputEventPress, Button: input.MouseRight, X: b.X + 10, Y: b.Y + 10,
		}); err != nil {
			t.Fatal(err)
		}
		frame()
	}
	if strings.HasPrefix(action, "multi-") {
		click("sftp-row:0")
		modifier := input.KeyLeftControl
		if action == "multi-move" {
			modifier = input.KeyLeftShift
		}
		state.PressKey(modifier)
		click("sftp-row:1")
		state.ReleaseKey(modifier)
		if len(fs.panel.marked) != 2 {
			t.Fatalf("modifier-click selection = %v", fs.panel.marked)
		}
		openMenu()
		if visible(m.node("sftp-rename")) || visible(m.node("sftp-open")) {
			t.Fatal("single-entry actions shown for a batch")
		}
		want := remotefs.DeleteFile
		if action == "multi-move" {
			want = remotefs.MoveFile
			click("sftp-move")
			frame()
			state.CommitText("../archive")
			frame()
			frame()
		} else {
			click("sftp-delete")
		}
		if m.confirm != "remote-files" || len(calls) != 0 {
			t.Fatal("expected one confirmation before a batch")
		}
		click("confirm-ok")
		fs.workers.Wait()
		frame()
		frame()
		if len(calls) != 2 || calls[0].Action != want || !slices.Equal(calls[0].Names, []string{"icons", "app.html"}) || calls[1].Action != remotefs.ListFiles {
			t.Fatalf("unexpected batch and refresh: %+v", calls)
		}
		if want == remotefs.MoveFile && calls[0].Destination != "/archive" {
			t.Fatalf("move destination = %q", calls[0].Destination)
		}
		if fs.panel.marked != nil || !visible(m.node("sftp-empty")) {
			t.Fatal("stale selection or contents after batch")
		}
		return
	}
	openMenu()
	if action != "delete" {
		click("sftp-rename")
		frame()
		frame()
		state.CommitText("测试")
		frame()
		frame()
		if m.fileRename == nil || m.fileRename.value != "测试.html" {
			t.Fatalf("expected inline editing with the extension preserved, got %+v", m.fileRename)
		}
		state.PressKey(input.KeyEscape)
		frame()
		state.ReleaseKey(input.KeyEscape)
		frame()
		frame()
		terminal, _ := c.Content().HTMLControl(c.Content().Root(), "rdp-input")
		if m.fileRename != nil || len(calls) != 0 || c.Content().FocusedControl() != terminal {
			t.Fatal("Escape did not cancel the rename and restore terminal focus")
		}
		openMenu()
		click("sftp-rename")
		frame()
		frame()
		state.CommitText("新文件")
		frame()
		if action == "rename-enter" {
			state.PushTextCommand(input.TextCommandEnter)
			frame()
			frame()
		} else {
			click("sftp-rename-save")
		}
		fs.workers.Wait()
		frame()
		if len(calls) != 2 || calls[0].Action != remotefs.RenameFile || calls[0].Name != "app.html" || calls[0].NewName != "新文件.html" || calls[1].Action != remotefs.ListFiles {
			t.Fatalf("inline rename and refresh: %+v", calls)
		}
		return
	}
	click("sftp-delete")
	if m.confirm != "remote-files" || len(calls) != 0 {
		t.Fatalf("missing delete confirmation, confirm=%q calls=%+v", m.confirm, calls)
	}
	click("confirm-ok")
	fs.workers.Wait()
	frame()
	frame()
	if len(calls) != 2 || calls[0].Action != remotefs.DeleteFile || calls[0].Name != "app.html" || calls[0].Dir != "/home" || calls[1].Action != remotefs.ListFiles || calls[1].Dir != "/home" {
		t.Fatalf("expected delete and refresh, got %+v", calls)
	}
	if _, exists := m.root.FindByID("sftp-row:0"); exists || !visible(m.node("sftp-empty")) {
		t.Fatal("deleted file still displayed")
	}
}

func TestRemoteFilePartialMove(t *testing.T) {
	folder, err := os.Stat("icons")
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Stat("app.html")
	if err != nil {
		t.Fatal(err)
	}

	fs := testFileSession(t)
	f := &fs.panel
	f.dir = &remotefs.Directory{Path: "/home", Entries: []os.FileInfo{folder, file}}
	f.marked = map[int]bool{0: true, 1: true}
	f.run = func(_ context.Context, req remotefs.FileRequest) (*remotefs.Directory, error) {
		if req.Action == remotefs.ListFiles {
			return nil, os.ErrNotExist
		}
		req.Progress(1, 2)
		return nil, os.ErrPermission
	}
	fs.startFileRequest(remotefs.FileRequest{Action: remotefs.MoveFile, Dir: f.dir.Path, Names: f.selectedNames(), Destination: "/out"})
	fs.workers.Wait()
	for len(fs.updates) > 0 {
		f.apply(<-fs.updates)
	}
	if len(f.dir.Entries) != 1 || f.dir.Entries[0] != file || f.marked != nil || f.cancel != nil {
		t.Fatalf("stale state after partial move and failed refresh: %+v", f)
	}
	m := &Mod{language: "en"}
	if got := m.fileStatus(f); !strings.Contains(got, "1 of 2") || !strings.Contains(got, os.ErrPermission.Error()) {
		t.Fatalf("missing progress or original failure: %s", got)
	}
}

func TestRemoteFileDeleteErrors(t *testing.T) {
	file, err := os.Stat("app.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, denied := range []bool{true, false} {

		fs := testFileSession(t)
		f := &fs.panel
		f.dir = &remotefs.Directory{Path: "/home", Entries: []os.FileInfo{file}}
		f.run = func(_ context.Context, req remotefs.FileRequest) (*remotefs.Directory, error) {
			if req.Action == remotefs.ListFiles || denied {
				return nil, os.ErrPermission
			}
			return nil, nil
		}
		fs.startFileRequest(remotefs.FileRequest{Action: remotefs.DeleteFile, Dir: f.dir.Path, Name: file.Name()})
		fs.workers.Wait()
		want := 1
		if !denied {
			want++ // Successful deletion also starts a directory refresh.
		}
		if got := len(fs.updates); got != want {
			t.Fatalf("delete denied=%t: got %d updates, want %d", denied, got, want)
		}
		if !denied {
			f.apply(<-fs.updates)
			if f.cancel == nil || len(f.dir.Entries) != 0 || f.selected != -1 {
				t.Fatal("delete did not update the list before refresh")
			}
		}
		f.apply(<-fs.updates)
		if f.cancel != nil || f.err == nil {
			t.Fatal("expected a completed request with an error")
		}
		if denied {
			if f.selection() != file || f.err.Error() != "删除失败，当前用户没有删除权限。" {
				t.Fatalf("denied delete lost selection or error: %v", f.err)
			}
		} else if len(f.dir.Entries) != 0 || !strings.Contains(f.err.Error(), "刷新目录失败") {
			t.Fatalf("refresh failure misreported: %v", f.err)
		}
	}
}

func TestFilePathInput(t *testing.T) {
	for _, width := range []int{420, 1024} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			c, m, runtime, world := mountRuntimeWorldSize(t, width, 700)
			ctx, cancel := context.WithCancel(t.Context())
			s := &sshTerminal{Emulator: newSSHEmulator(80, 24), ctx: ctx, cancel: cancel, events: make(chan sshEvent, 8), resize: make(chan image.Point, 1)}
			fs := testFileSession(t)
			folder, err := os.Stat("icons")
			if err != nil {
				t.Fatal(err)
			}
			file, err := os.Stat("app.html")
			if err != nil {
				t.Fatal(err)
			}
			entries := []os.FileInfo{folder, file}
			var calls []string
			fs.panel = filePanel{open: true, selected: -1, dir: &remotefs.Directory{Path: "/home", Entries: entries}}
			fs.panel.run = func(ctx context.Context, req remotefs.FileRequest) (*remotefs.Directory, error) {
				calls = append(calls, req.Dir)
				return &remotefs.Directory{Path: req.Dir, Entries: entries}, nil
			}
			tab := &connectionTab{files: fs, ssh: s, frame: &frameTexture{}, status: rdpclient.Snapshot{State: rdpclient.StateConnected}}
			m.tabs = append(m.tabs, tab)
			m.activateTab(tab)
			state, frame := launcherFrames(t, runtime, world)
			click := func(id string) {
				t.Helper()
				frame()
				node, _ := m.root.FindByID(id)
				b, ok := node.Bounds()
				if !ok || b.Width <= 0 || b.Height <= 0 {
					t.Fatalf("missing %s %+v", id, b)
				}
				x, y := float64(b.X+b.Width/2), float64(b.Y+b.Height/2)
				state.PressMouse(input.MouseLeft, x, y)
				frame()
				state.ReleaseMouse(input.MouseLeft, x, y)
				frame()
				frame()
			}
			frame()
			frame()
			root := c.Content().Root()
			field, _ := c.Content().HTMLControl(root, "sftp-path")
			terminal, _ := c.Content().HTMLControl(root, "rdp-input")
			click("sftp-path")
			if m.confirm != "" || c.Content().FocusedControl() != field || htmlui.ControlValue(world, field) != "/home" {
				t.Fatalf("expected editable path, focus=%v field=%v value=%q edit=%+v", c.Content().FocusedControl(), field, htmlui.ControlValue(world, field), fs.panel.pathEdit)
			}
			state.CommitText("/")
			frame()
			frame()
			match, ok := m.root.FindByID("sftp-match:0")
			pop, _ := m.node("sftp-matches").Bounds()
			box, _ := m.node("sftp-path").Bounds()
			if !ok || !visible(match) || pop.Y < box.Y+box.Height || pop.X != box.X || pop.Width != box.Width || len(fs.panel.pathEdit.matches) != 1 || len(calls) != 0 {
				t.Fatalf("expected only folders below field %+v, popup %+v, edit %+v value %q", box, pop, fs.panel.pathEdit, htmlui.ControlValue(world, field))
			}
			state.CommitText("z")
			frame()
			frame()
			if visible(m.node("sftp-matches")) {
				t.Fatal("unmatched popup still visible")
			}
			state.PressKey(input.KeyEscape)
			frame()
			state.ReleaseKey(input.KeyEscape)
			frame()
			frame()
			if c.Content().FocusedControl() != terminal || htmlui.ControlValue(world, field) != "/home" || len(calls) != 0 {
				t.Fatal("escape did not restore terminal and path")
			}
			click("sftp-path")
			edit := c.Content().Mut[ui.TextField](field)
			edit.Anchor, edit.Caret = 0, len("/home")
			state.CommitText("/home/i")
			frame()
			frame()
			if width == 420 {
				click("sftp-match:0")
			} else {
				state.PressKey(input.KeyDown)
				frame()
				state.ReleaseKey(input.KeyDown)
				frame()
				state.PushTextCommand(input.TextCommandEnter)
				frame()
				frame()
			}
			fs.workers.Wait()
			frame()
			frame()
			if len(calls) != 1 || calls[0] != "/home/icons" || htmlui.ControlValue(world, field) != "/home/icons" || visible(m.node("sftp-matches")) || c.Content().FocusedControl() != terminal {
				t.Fatalf("failed to navigate, calls=%v value=%q edit=%+v focus=%v", calls, htmlui.ControlValue(world, field), fs.panel.pathEdit, c.Content().FocusedControl())
			}
		})
	}
}

func TestFilePathLookup(t *testing.T) {
	folder, err := os.Stat("icons")
	if err != nil {
		t.Fatal(err)
	}
	s := &sshTerminal{ctx: t.Context(), events: make(chan sshEvent, 4)}
	fs := testFileSession(t)
	tab := &connectionTab{files: fs, ssh: s, status: rdpclient.Snapshot{State: rdpclient.StateConnected}}
	m := &Mod{connectionTab: tab, page: "rdp"}
	current := &remotefs.Directory{Path: "/home/user"}
	var calls []string
	fs.panel = filePanel{open: true, dir: current, run: func(_ context.Context, req remotefs.FileRequest) (*remotefs.Directory, error) {
		calls = append(calls, req.Dir)
		return &remotefs.Directory{Path: req.Dir, Entries: []os.FileInfo{folder}}, nil
	}}
	m.inputFilePath("/var/i")
	fs.workers.Wait()
	if len(fs.updates) != 1 {
		t.Fatal("expected a single directory lookup response")
	}
	// Switch parents before the queued response for /var is processed.
	m.inputFilePath("../i")
	m.inputFilePath("../ic")
	fs.panel.apply(<-fs.updates)
	if len(fs.panel.pathEdit.matches) != 0 || fs.panel.dir != current || fs.panel.cancel != nil {
		t.Fatal("stale result changed the current directory or matches")
	}
	fs.workers.Wait()
	tab.drainFiles()
	m.inputFilePath("../ico")
	matches := fs.panel.pathEdit.matches
	if len(matches) != 1 || matches[0] != "/home/icons" || fs.panel.dir != current || len(calls) != 2 || calls[0] != "/var" || calls[1] != "/home" {
		t.Fatalf("relative path lookup got matches %v, calls %v", matches, calls)
	}
	m.submitFilePath("../icons")
	fs.workers.Wait()
	tab.drainFiles()
	if fs.panel.location() != "/home/icons" || fs.panel.pathEdit != nil {
		t.Fatal("submitting a relative path failed")
	}
}

func TestRemoteFilePanelWithoutTerminal(t *testing.T) {
	for _, android := range []bool{true, false} {
		t.Run(fmt.Sprintf("android=%v", android), func(t *testing.T) {
			c, m, _ := mountRuntimeSize(t, 1024, 700)
			tab := &connectionTab{frame: &frameTexture{}, status: rdpclient.Snapshot{State: rdpclient.StateConnected}}
			if android {
				tab.mirror = &androidMirror{}
			} else {
				tab.client = rdpclient.New(nil)
			}
			m.tabs = append(m.tabs, tab)
			m.activateTab(tab)
			tab.openFiles(func(ctx context.Context, req remotefs.FileRequest) (*remotefs.Directory, error) {
				return &remotefs.Directory{Path: "/home", NoMove: !android, Entries: []os.FileInfo{remotefs.Entry{Filename: "test"}}}, nil
			})
			defer tab.closeFiles()
			m.renderToolbar()
			if err := c.Content().SyncHTML(); err != nil {
				t.Fatal(err)
			}
			if !visible(m.node("sftp-toggle")) || !visible(m.node("rdp-keys-toggle")) {
				t.Fatal("missing files or keys toggle")
			}
			m.click(c, "sftp-toggle")
			tab.files.workers.Wait()
			tab.drainFiles()
			m.click(c, "sftp-row:0")
			m.renderToolbar()
			if err := c.Content().SyncHTML(); err != nil {
				t.Fatal(err)
			}
			if !visible(m.node("sftp-panel")) || visible(m.node("sftp-move-selected")) != android || !visible(m.node("sftp-delete-selected")) {
				t.Fatal("incorrect file actions")
			}
			m.click(c, "sftp-path")
			if !m.editingRemoteFile() {
				t.Fatal("path field did not enter local edit mode")
			}
			m.releaseDesktopInput()
			m.click(c, "sftp-close")
			if visible(m.node("sftp-panel")) {
				t.Fatal("panel did not close")
			}
			tab.status.State = rdpclient.StateClosed
			m.renderToolbar()
			if err := c.Content().SyncHTML(); err != nil {
				t.Fatal(err)
			}
			if visible(m.node("sftp-toggle")) {
				t.Fatal("closed session still offers files")
			}
		})
	}
}

func TestRemoteFileWindowsPath(t *testing.T) {
	f := filePanel{dir: &remotefs.Directory{Windows: true, Path: "/C:/Users"}}
	if got := f.resolvePath(`D:\Temp\New`); got != "/D:/Temp/New" {
		t.Fatal(got)
	}
	if got := f.resolvePath(`..\Temp`); got != "/C:/Temp" {
		t.Fatal(got)
	}
}
