package app

import (
	"runtime"

	"onrdp/internal/i18n"
	"onrdp/internal/platform"
)

func (m *Mod) tr(key string, args ...any) string { return i18n.Text(m.language, key, args...) }

func (m *Mod) localize() {
	preference := ""
	if m.vault != nil {
		preference = m.vault.Settings().Language
	}
	m.language = i18n.Resolve(preference, platform.SystemLocale())
	m.renderToast()
	m.node("shell").SetAttribute("lang", m.language)
	for _, binding := range textBindings {
		if binding.attribute == "" {
			m.text(binding.id, m.tr(binding.key))
			continue
		}
		m.node(binding.id).SetAttribute(binding.attribute, m.tr(binding.key))
	}
	modifier := "Ctrl+"
	if runtime.GOOS == "darwin" {
		modifier = "⌘"
	}
	for _, item := range []struct{ id, key, shortcut string }{
		{"add-host", "添加主机", "N"}, {"search", "搜索主机", "F"}, {"edit-save", "保存", "S"},
	} {
		m.node(item.id).SetAttribute("title", m.tr(item.key)+" ("+modifier+item.shortcut+")")
	}
	for _, item := range toolbarLabels {
		m.toolbarLabel(item.id, item.key)
	}
	m.node("rdp-toolbar").SetAttribute("aria-label", m.tr("远程工具条"))
	m.layoutSidebar()
	m.renderToolbar()
	if m.androidTabs() != nil {
		m.renderDisplays()
	}
	m.hideToolbarTooltip()
	if m.page == "edit" {
		if m.draft.Protocol == "android" {
			m.renderAndroidDevices()
		}
		m.renderHostProtocol()
	}
	m.listDirty = true
	m.dirty = true
}

func (m *Mod) languageOptions() {
	list := m.node("language-list")
	list.Clear()
	preference := m.vault.Settings().Language
	options := append([]i18n.Language{{Code: "", Name: m.tr("跟随系统")}}, i18n.Languages()...)
	for _, language := range options {
		button := m.node("language-template").Clone()
		code := language.Code
		if code == "" {
			code = "system"
		}
		button.SetAttribute("id", "language:"+code)
		button.SetAttribute("lang", language.Code)
		class := "language-option"
		selected, mark := "false", ""
		if preference == language.Code {
			class += " selected"
			selected, mark = "true", "✓"
		}
		button.SetAttribute("class", class)
		button.SetAttribute("aria-pressed", selected)
		setNode(button, "language-name", language.Name)
		setNode(button, "language-mark", mark)
		list.Append(button)
	}
}

func (m *Mod) setLanguage(code string) {
	if code == "system" {
		code = ""
	}
	if code != "" && !i18n.Supported(code) {
		return
	}
	settings := m.vault.Settings()
	settings.Language = code
	if err := m.vault.SaveSettings(settings); err != nil {
		m.toast(err)
		return
	}
	m.toastMessage = ""
	m.localize()
	m.settings()
	m.renderLists()
	if m.page == "rdp" {
		m.renderSession()
	}
}

// textBindings lists the static text targets. Leaf nodes only: controls and
// icons keep their structure so their own attributes stay intact.
var textBindings = []struct{ id, attribute, key string }{
	{"relay-short", "", "中转"},
	{"settings-short", "", "设置"},
	{"settings-back-label", "", "返回主机"},
	{"editor-heading", "", "主机配置"},
	{"sessions-heading", "", "已打开的会话"},
	{"jump-heading", "", "SSH 跳板机"},
	{"authenticator-heading", "", "验证器"},
	{"video-heading", "", "视频设置"},
	{"pref-connection-label", "", "连接"},
	{"pref-appearance-label", "", "外观与语言"},
	{"pref-security-label", "", "安全"},
	{"pref-relay-label", "", "中转服务"},
	{"pref-updates-label", "", "更新"},
	{"section-basic-label", "", "连接信息"},
	{"section-devices-label", "", "ADB 设备"},
	{"section-credentials-label", "", "凭据"},
	{"section-authenticator-label", "", "验证器"},
	{"section-jump-label", "", "SSH 跳板机"},
	{"section-network-label", "", "服务器"},
	{"section-display-label", "", "显示与共享"},
	{"section-video-label", "", "视频设置"},
	{"theme-toggle", "aria-label", "切换主题"},
	{"theme-toggle", "title", "切换主题"},
	{"copy-address", "aria-label", "复制地址"},
	{"copy-address", "title", "复制地址"},
	{"nav-relay", "aria-label", "中转"},
	{"nav-relay", "title", "中转"},
	{"relay-title", "", "连接中转服务"},
	{"relay-address-label", "", "中转地址"},
	{"relay-key-label", "", "连接密钥"},
	{"relay-connect", "", "连接主机"},
	{"relay-view", "", "查看主机"},
	{"relay-disconnect", "", "断开"},
	{"setting-relay-title", "", "中转服务"},
	{"setting-relay-help", "", "允许持有连接密钥的 OnRDP 客户端打开本机保存的主机。"},
	{"setting-relay-ip-label", "", "监听 IP 地址"},
	{"setting-relay-port-label", "", "端口"},
	{"setting-relay-show-key", "", "连接密钥"},
	{"setting-relay-key-label", "", "连接密钥"},
	{"setting-relay-copy", "", "复制"},
	{"updates-title", "", "更新"},
	{"update-check", "", "检查更新"},
	{"update-install", "", "安装更新"},
	{"setting-mcp-enabled", "aria-label", "启用 MCP 服务"},
	{"setting-mcp-enabled-label", "", "启用 MCP 服务"},
	{"setting-mcp-ip-label", "", "监听 IP 地址"},
	{"setting-mcp-port-label", "", "端口"},
	{"setting-mcp-save", "", "保存 MCP 设置"},
	{"setting-mcp-token-toggle", "", "访问令牌"},
	{"setting-mcp-token-label", "", "访问令牌"},
	{"setting-mcp-copy", "", "复制"},
	{"detail-heading", "", "连接信息"},
	{"protocol-label", "", "协议"},
	{"detail-user-label", "", "用户名"},
	{"display-label", "", "分辨率"},
	{"edit-label", "", "编辑"},
	{"duplicate-label", "", "复制"},
	{"detail-copy", "title", "复制主机"},
	{"detail-delete", "", "删除"},
	{"nav-home", "aria-label", "首页"},
	{"nav-home", "title", "首页"},
	{"new-tab", "aria-label", "选择主机"},
	{"picker-empty", "", "尚未添加主机"},
	{"window-close", "title", "关闭窗口"},
	{"window-close", "aria-label", "关闭窗口"},
	{"window-minimize", "title", "最小化"},
	{"window-minimize", "aria-label", "最小化"},
	{"window-maximize", "title", "最大化或还原"},
	{"window-maximize", "aria-label", "最大化或还原"},
	{"new-tab", "title", "选择主机"},
	{"setting-ssh-otp-label", "", "SSH 验证码提示"},
	{"setting-ssh-otp-help", "", "每行填写一条服务器显示的完整验证码提示。"},
	{"setting-ssh-otp-save", "", "保存"},
	{"setting-ssh-scrollback-label", "", "SSH 滚动历史行数"},
	{"setting-ssh-scrollback-help", "", "每个 SSH 会话保留 1 到 5000 行历史输出。"},
	{"setting-ssh-scrollback-save", "", "保存"},
	{"jump-label", "", "使用 SSH 跳板机"},
	{"jump-choose", "title", "选择已有 SSH 主机"},
	{"jump-choose", "aria-label", "选择已有 SSH 主机"},
	{"jump-address-label", "", "跳板机地址"},
	{"jump-port-label", "", "端口"},
	{"jump-user-label", "", "用户名"},
	{"jump-key-label", "", "私钥文件路径（可选）"},
	{"jump-password-label", "", "登录密码"},
	{"jump-passphrase-label", "", "私钥口令（可选）"},
	{"ssh-port-label", "", "端口"},
	{"ssh-password-label", "", "登录密码"},
	{"ssh-passphrase-label", "", "私钥口令（可选）"},
	{"ssh-user-label", "", "用户名"},
	{"ssh-key-label", "", "私钥文件路径（可选）"},
	{"ssh-key-choose", "", "选择私钥"},
	{"ssh-key-empty", "", "没有探测到本机私钥，也没有已保存的路径。"},
	{"ssh-authenticator-label", "", "验证器链接（可选）"},
	{"ssh-authenticator-choose", "", "选择已保存的验证器"},
	{"ssh-authenticator-empty", "", "没有已保存的 SSH 验证器。"},
	{"ssh-authenticator-help", "", "可粘贴验证器链接，也可选取或拖入只含该 SSH 账号的二维码图片。"},
	{"ssh-authenticator-saved", "", "验证器已保存"},
	{"ssh-authenticator-import", "", "导入验证器二维码"},
	{"ssh-authenticator-remove", "", "移除验证器"},
	{"ssh-authenticator-autofill-label", "", "自动填入验证码"},
	{"ssh-authenticator-autosubmit-label", "", "自动提交验证码"},
	{"confirm-ssh-fill", "", "填入验证码"},
	{"vnc-port-label", "", "端口"},
	{"vnc-password-label", "", "VNC 密码（可选）"},
	{"rustdesk-id-label", "", "RustDesk 设备 ID 或 IP 地址"},
	{"rustdesk-password-label", "", "RustDesk 密码（可选）"},
	{"rustdesk-help", "", "IP 直连需在远端启用 RustDesk 的直连功能。"},
	{"rustdesk-network-title", "", "ID 与中继服务器（可选）"},
	{"rustdesk-id-server-label", "", "ID 服务器"},
	{"rustdesk-key-label", "", "服务器公钥"},
	{"rustdesk-relay-server-label", "", "中继服务器"},
	{"rustdesk-force-relay-label", "", "始终使用中继"},
	{"rustdesk-relay-help", "", "中继地址由被控端通告。请在被控端的 RustDesk 网络设置中填写此地址，或导入服务器配置。"},
	{"android-tabs", "aria-label", "Android 投屏"},
	{"android-keys", "aria-label", "安卓按键"},
	{"android-serial", "", "设备序列号"},
	{"android-refresh", "", "刷新"},
	{"android-detected", "", "ADB 设备"},
	{"android-wireless", "", "无线连接"},
	{"android-wireless-help", "", "使用设备显示的连接端口。首次使用无线调试时，请先用 adb pair 配对。"},
	{"android-bitrate-label", "", "视频码率（Kbps）"},
	{"android-fps-label", "", "最高帧率（FPS）"},
	{"android-video-help", "", "留空或填 0 使用默认值，码率为 8000 Kbps，帧率不限。保存后重新连接生效。"},
	{"sidebar", "aria-label", "主导航"},
	{"sidebar-add", "aria-label", "添加"},
	{"sidebar-add", "title", "添加"},
	{"hosts-col-address", "", "主机地址"},
	{"hosts-col-group", "", "分组"},
	{"nav-settings", "title", "设置"},
	{"add-host", "", "添加主机"},
	{"add-group", "", "添加分组"},
	{"ungroup-drop", "", "未分组"},
	{"search", "placeholder", "搜索主机"},
	{"search", "title", "搜索主机、地址或分组"},
	{"search", "aria-label", "搜索主机"},
	{"host-count", "", "0 台主机"},
	{"empty-add", "", "添加主机"},
	{"l10n-7", "", "设置"},
	{"appearance-title", "", "外观"},
	{"theme-light", "", "亮色"},
	{"theme-dark", "", "暗色"},
	{"language-title", "", "语言"},
	{"l10n-8", "", "连接"},
	{"l10n-10", "", "自动重连"},
	{"l10n-11", "", "网络恢复后重新连接服务器"},
	{"setting-reconnect", "aria-label", "自动重连"},
	{"l10n-30", "", "剪贴板同步"},
	{"l10n-31", "", "允许在本机与远程桌面之间复制文本"},
	{"setting-clipboard", "aria-label", "剪贴板同步"},
	{"setting-audio", "aria-label", "播放远程声音"},
	{"setting-audio-label", "", "播放远程声音"},
	{"setting-audio-help", "", "新连接默认播放远程设备的声音，可在工具条中切换"},
	{"l10n-32", "", "适应窗口"},
	{"l10n-33", "", "按窗口大小缩放画面，保持宽高比"},
	{"l10n-17", "", "安全"},
	{"l10n-18", "", "凭据保存在本机"},
	{"background-note", "", "主机密码经 AES-GCM 加密后写入本地凭据库，密钥由操作系统保管。删除主机时同时删除其凭据。"},
	{"nav-settings", "aria-label", "设置"},
	{"edit-back", "", "主机"},
	{"edit-cancel", "", "取消"},
	{"edit-save", "", "保存"},
	{"l10n-24", "", "连接信息"},
	{"l10n-25", "", "名称"},
	{"field-name", "placeholder", "例如：办公室电脑"},
	{"l10n-26", "", "主机地址"},
	{"field-address", "placeholder", "IP 地址或域名"},
	{"l10n-27", "", "端口"},
	{"l10n-28", "", "用户名"},
	{"field-user", "placeholder", "Administrator"},
	{"l10n-29", "", "域（可选）"},
	{"field-domain", "placeholder", "例如：CORP"},
	{"l10n-40", "", "分组（可选）"},
	{"field-group", "placeholder", "例如：办公环境"},
	{"host-group-choose", "aria-label", "选择已有分组"},
	{"host-group-choose", "title", "选择已有分组"},
	{"l10n-30b", "", "凭据"},
	{"l10n-31b", "", "登录密码"},
	{"field-password", "placeholder", "输入远程桌面密码"},
	{"l10n-34", "", "显示与共享"},
	{"quality-label", "", "画面质量"},
	{"quality-smooth", "", "流畅"},
	{"quality-balanced", "", "均衡"},
	{"quality-high", "", "高清"},
	{"quality-custom", "", "自定义"},
	{"rdp-graphics-label", "", "图形传输模式"},
	{"rdp-graphics-auto", "", "自动"},
	{"vnc-encoding-hextile", "", "自动"},
	{"rdp-graphics-bitmap", "", "传统位图"},
	{"rdp-effects-label", "", "桌面特效"},
	{"rdp-effects-auto", "", "跟随画质"},
	{"rdp-effects-reduced", "", "减少"},
	{"rdp-effects-enabled", "", "允许"},
	{"vnc-encoding-label", "", "编码偏好"},
	{"vnc-update-rate-label", "", "更新频率上限（次/秒）"},
	{"vnc-update-rate-help", "", "留空或填 0 表示不限。服务端按画面变化返回更新。"},
	{"quality-help", "", "流畅：窗口最高 1280 × 720、16 位色；均衡：窗口最高 1920 × 1080、32 位色；高清：原始分辨率。全屏均适配显示器实际像素。保存后重新连接生效。"},
	{"vnc-quality-help", "", "流畅使用 8 位色，均衡使用 16 位色，高清使用 24 位色。桌面分辨率由 VNC 服务端决定。保存后重新连接生效。"},
	{"rustdesk-quality-help", "", "保存后开启新会话生效。RustDesk 公共中继会限制自定义画质和帧率。"},
	{"rustdesk-image-quality-label", "", "码率比例（10–2000%）"},
	{"rustdesk-fps-label", "", "目标帧率（5–120 FPS）"},
	{"l10n-35", "", "桌面宽度"},
	{"l10n-36", "", "桌面高度"},
	{"l10n-37", "", "剪贴板"},
	{"field-clipboard", "aria-label", "剪贴板重定向"},
	{"l10n-45", "", "控制台会话"},
	{"field-console", "aria-label", "连接控制台会话"},
	{"l10n-38", "", "连接使用 TLS 与网络级身份验证（NLA）。密码仅在本机加密保存。"},
	{"edit-delete", "", "删除主机"},
	{"rdp-fullscreen", "aria-label", "全屏"},
	{"rdp-reconnect", "aria-label", "重连"},
	{"rdp-input", "aria-label", "远程桌面输入"},
	{"rdp-keyboard", "aria-label", "远程桌面输入"},
	{"rdp-overlay-retry", "", "重新连接"},
	{"sftp-title", "", "远程文件"},
	{"sftp-move", "", "移动"},
	{"sftp-mkdir", "", "新建文件夹"},
	{"sftp-upload", "", "上传文件"},
	{"sftp-download", "", "下载"},
	{"sftp-empty", "", "文件夹为空"},
	{"sftp-open", "", "打开"},
	{"sftp-rename", "", "重命名"},
	{"sftp-delete", "", "删除"},
	{"sftp-path", "title", "前往目录"},
	{"sftp-path", "aria-label", "前往目录"},
	{"ssh-copy", "", "复制"},
	{"ssh-paste", "", "粘贴"},
	{"l10n-43", "aria-label", "远程快捷键"},
	{"key-cad", "aria-label", "Ctrl+Alt+Del"},
	{"key-alt-tab", "aria-label", "Alt+Tab"},
	{"key-win", "aria-label", "Win"},
	{"key-esc", "aria-label", "Esc"},
	{"key-tab", "aria-label", "Tab"},
	{"key-enter", "aria-label", "Enter"},
	{"key-backspace", "aria-label", "退格"},
	{"confirm-cancel", "", "取消"},
	{"confirm-ok", "", "确认"},
	{"l10n-40b", "", "无法打开安全存储"},
	{"language-mark", "", ""},
}
