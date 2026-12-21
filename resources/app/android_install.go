package app

import (
	"context"
	"path/filepath"
	"strings"

	"onrdp/internal/i18n"
)

func (m *Mod) queueAndroidAPK(path string) {
	if m.mirror != nil && strings.EqualFold(filepath.Ext(path), ".apk") {
		m.mirror.apkQueue = append(m.mirror.apkQueue, path)
		m.target.wake()
	}
}

func (m *Mod) syncAndroidAPKs() {
	mirror := m.mirror
	select {
	case message := <-mirror.apkResult:
		mirror.apkResult, mirror.cancelAPK = nil, nil
		mirror.apkNames = ""
		m.showToast(message)
	default:
	}
	if mirror.starting || mirror.apkResult != nil || len(mirror.apkQueue) == 0 {
		return
	}
	paths := mirror.apkQueue
	mirror.apkQueue = nil
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan string, 1)
	mirror.apkResult, mirror.cancelAPK = result, cancel
	language, wake := m.language, m.target.wake
	names := make([]string, len(paths))
	for i, path := range paths {
		names[i] = filepath.Base(path)
	}
	mirror.apkNames = strings.Join(names, ", ")
	m.renderToast()
	mirror.scans.Go(func() {
		defer cancel()
		var messages []string
		for i, path := range paths {
			if ctx.Err() != nil {
				return
			}
			name := names[i]
			if err := mirror.tools.InstallAPK(ctx, mirror.host.Address, path); err != nil {
				messages = append(messages, i18n.Text(language, "安装 %s 失败：%s", name, i18n.ErrorText(language, err)))
			} else {
				messages = append(messages, i18n.Text(language, "已安装 %s", name))
			}
		}
		result <- strings.Join(messages, "\n")
		wake()
	})
}
