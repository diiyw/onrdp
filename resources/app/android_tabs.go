package app

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"

	"onrdp/internal/relay"
	"onrdp/internal/scrcpy"
	"onrdp/internal/store"
)

// Resolve only packages shown in this session. A slow PackageManager must
// never hold up display discovery, switching, or the first video frame.
func (mirror *androidMirror) syncAppDetails(wake func()) {
	if mirror.details != nil {
		select {
		case apps := <-mirror.details:
			mirror.details, mirror.cancelDetails = nil, nil
			maps.Copy(mirror.apps, apps)
			if len(apps) != 0 {
				mirror.tabsRevision++
			}
		default:
			return
		}
	}
	now := time.Now()
	var packages []string
	for _, d := range mirror.displays {
		if d.ID == 0 || d.App == "" || mirror.apps[d.App].Label != "" || now.Before(mirror.retryDetails[d.App]) {
			continue
		}
		if !slices.Contains(packages, d.App) {
			packages = append(packages, d.App)
		}
	}
	if len(packages) == 0 {
		return
	}
	if mirror.apps == nil {
		mirror.apps = make(map[string]scrcpy.AppInfo)
	}
	if mirror.retryDetails == nil {
		mirror.retryDetails = make(map[string]time.Time)
	}
	for _, pkg := range packages {
		mirror.retryDetails[pkg] = now.Add(time.Minute)
	}
	ctx, cancel := context.WithCancel(context.Background())
	results := make(chan map[string]scrcpy.AppInfo, 1)
	mirror.details, mirror.cancelDetails = results, cancel
	mirror.scans.Go(func() {
		defer cancel()
		results <- mirror.tools.AppDetails(ctx, mirror.host.Address, packages)
		wake()
	})
}

// Both local and relayed Android sessions render the same tab strip.
type androidTabList struct {
	errorText string
	display   int
	displays  []scrcpy.Display
	apps      map[string]scrcpy.AppInfo
}

func (tab *connectionTab) androidTabs() *androidTabList {
	if tab.mirror != nil {
		return &tab.mirror.androidTabList
	}
	return tab.relayTabs
}

func (tab *connectionTab) isAndroid() bool {
	return tab.mirror != nil || (tab.relayHost != nil && tab.relayHost.host.Protocol == store.Android)
}

func appCloseID(d scrcpy.Display) string {
	return fmt.Sprintf("%d:%d:%s", d.ID, d.TaskID, d.App)
}

func (m *Mod) closeAndroidAppTab(value string) {
	if tabs := m.androidTabs(); tabs != nil {
		for _, d := range tabs.displays {
			if appCloseID(d) == value {
				if m.mirror != nil {
					m.mirror.closeApp(d, m.target.wake)
				} else if client, ok := m.client.(*relayDesktop); ok {
					client.send(relay.Input{Kind: "android-close-app", DisplayID: d.ID, TaskID: d.TaskID, Text: d.App})
				}
				return
			}
		}
	}
}

func (m *Mod) renderDisplays() {
	list := m.node("android-tabs")
	list.Clear()
	count := 0
	tabs := m.androidTabs()
	for _, d := range tabs.displays {
		// In a detached window the title bar (including the host tab) is hidden.
		if (d.ID == 0 && !m.window.IsSession()) || (d.ID != 0 && d.App == "") {
			continue
		}
		info := tabs.apps[d.App]
		label := info.Label
		if d.ID == 0 {
			host, _ := m.sessionHost()
			label = host.Name
		} else if label == "" {
			label = d.App
		}
		id := strconv.Itoa(d.ID)
		active := strconv.FormatBool(tabs.display == d.ID)
		row := m.node("android-tab-template").Clone()
		row.SetAttribute("id", "display-item:"+id)
		row.SetAttribute("data-active", active)
		button, _ := row.FindByID("app-select")
		button.SetAttribute("id", "display:"+id)
		button.SetAttribute("aria-selected", active)
		button.SetAttribute("title", label)
		button.SetAttribute("aria-label", label)
		setNode(row, "app-name", label)
		if info.Icon != nil && d.ID != 0 {
			icon, _ := row.FindByID("app-icon")
			icon.SetAttribute("src", m.frame.appIconSource(d.App, info.Icon))
		}
		close, _ := row.FindByID("app-close")
		if d.ID == 0 {
			close.SetAttribute("id", "disconnect-android")
			close.SetAttribute("aria-label", m.tr("关闭连接")+" · "+label)
		} else {
			close.SetAttribute("id", "close-app:"+appCloseID(d))
			close.SetAttribute("aria-label", m.tr("退出应用")+" · "+label)
			close.SetHidden(d.TaskID <= 0)
		}
		list.Append(row)
		count++
	}
	m.floatingToolbar.displayTabs = count
	m.renderToolbar()
}
