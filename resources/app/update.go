package app

import (
	"context"
	"log/slog"
	"runtime"
	"time"

	"onrdp/internal/update"
)

const (
	updateInterval = 6 * time.Hour
	updateRetry    = 30 * time.Minute
)

type updateStage uint8

const (
	updateIdle updateStage = iota
	updateChecking
	updateDownloading
	updateCurrent
	updateReady
	updateOpening
	updateOpened
	updateFailed
)

type updateResult struct {
	stage     updateStage
	version   string // Latest known available version, if any.
	installer *update.Installer
	err       error
}

type appUpdate struct {
	client *update.Client
	updateResult
	next    time.Time
	timer   *time.Timer
	pending <-chan updateResult
	cancel  context.CancelFunc
}

func (m *Mod) checkUpdates() {
	u := &m.updates
	if u.client == nil || u.pending != nil {
		return
	}
	client := u.client
	previous := u.installer
	version := u.version
	u.stage = updateChecking
	m.runUpdate(func(ctx context.Context, publish func(updateResult)) {
		installer, err := client.Fetch(ctx, update.CurrentVersion(), func(foundVersion string) {
			version = foundVersion
			publish(updateResult{stage: updateDownloading, version: version})
		})
		switch {
		case err != nil:
			publish(updateResult{stage: updateFailed, version: version, installer: previous, err: err})
		case installer == nil:
			publish(updateResult{stage: updateCurrent})
		default:
			publish(updateResult{stage: updateReady, version: installer.Version, installer: installer})
		}
	})
}

func (m *Mod) installUpdate() {
	u := &m.updates
	if u.pending != nil || u.installer == nil {
		return
	}
	installer := u.installer
	u.stage = updateOpening
	m.runUpdate(func(ctx context.Context, publish func(updateResult)) {
		publish(updateResult{stage: updateOpened, version: installer.Version, installer: installer, err: installer.Open(ctx)})
	})
}

func (m *Mod) runUpdate(work func(context.Context, func(updateResult))) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	results := make(chan updateResult, 2)
	m.updates.pending, m.updates.cancel = results, cancel
	m.renderUpdate()
	wake := m.host.RequestRender
	go func() {
		defer cancel()
		work(ctx, func(result updateResult) {
			results <- result
			wake()
		})
	}()
}

func (m *Mod) syncUpdates(now time.Time) {
	u := &m.updates
	if u.client == nil {
		return
	}
	for len(u.pending) > 0 {
		result := <-u.pending
		u.updateResult = result
		if result.stage != updateDownloading {
			u.pending, u.cancel = nil, nil
			if result.stage != updateOpened {
				u.next = now.Add(updateInterval)
				if result.err != nil {
					u.next = now.Add(updateRetry)
				}
				if u.timer != nil {
					u.timer.Stop()
				}
				u.timer = time.AfterFunc(time.Until(u.next), m.host.RequestRender)
			}
			if result.err != nil {
				slog.Warn("OnRDP update", "error", result.err)
			}
		}
		m.renderUpdate()
	}
	if u.pending == nil && !now.Before(u.next) {
		m.checkUpdates()
	}
}

func (m *Mod) renderUpdate() {
	u := &m.updates
	available := u.client != nil && u.version != ""
	m.hide("settings-update-dot", !available)
	settingsLabel := m.tr("设置")
	if available {
		settingsLabel = m.tr("设置（有可用更新）")
	}
	settings := m.node("nav-settings")
	settings.SetAttribute("aria-label", settingsLabel)
	settings.SetAttribute("title", settingsLabel)
	m.hide("pref:updates", u.client == nil)
	m.hide("updates-section", u.client == nil)
	if u.client == nil {
		return
	}
	m.text("update-version", m.tr("当前版本 %s", update.CurrentVersion()))
	status := ""
	switch u.stage {
	case updateChecking:
		status = m.tr("正在检查更新…")
	case updateDownloading:
		status = m.tr("正在下载 %s…", u.version)
	case updateCurrent:
		status = m.tr("已是最新版本")
	case updateReady:
		status = m.tr("%s 已下载，可以安装。", u.version)
	case updateOpening:
		status = m.tr("正在打开安装程序…")
	case updateOpened:
		switch {
		case u.err != nil:
			status = m.tr("无法打开安装程序，请重新检查更新。")
		case runtime.GOOS == "darwin":
			status = m.tr("请退出 OnRDP，再将新版拖到「应用程序」。")
		default:
			status = m.tr("请在安装窗口中按提示完成更新。")
		}
	case updateFailed:
		status = m.tr("更新失败，稍后将自动重试。")
		if u.installer != nil {
			status = m.tr("%s 已下载，可以安装。", u.installer.Version)
		}
	}
	m.text("update-status", status)
	m.hide("update-status", status == "")
	m.hide("update-install", u.installer == nil)
	for _, id := range []string{"update-check", "update-install"} {
		button := m.node(id)
		if u.pending != nil {
			button.SetAttribute("disabled", "")
		} else {
			button.RemoveAttribute("disabled")
		}
	}
	m.dirty = true
}
