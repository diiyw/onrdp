# OnRDP

[English](README.md) · **简体中文**

**原生远程桌面客户端 · 无 Electron · 无 WebView**

在 Windows、macOS 和 Linux 上集中管理 **RDP 和 VNC 远程桌面**、**SSH 终端**、**RustDesk 连接**和 **Android 投屏与控制**。界面由 Onix 原生渲染，RDP 连接使用 FreeRDP。

**[下载 OnRDP](https://github.com/diiyw/onrdp/releases/latest)** · [安装说明](#安装) · [连接指南](#添加第一台主机)

如果 OnRDP 对你有用，欢迎点击仓库右上角的 **Star**。

![OnRDP 主机列表和 RDP 主机详情，顶部打开了 SSH 和 VNC 标签](docs/onrdp-screenshot.zh-CN.png)

## 安装

打开最新发行版，在 **Assets** 中选择你这台电脑对应的安装包。[GitHub Releases](https://github.com/diiyw/onrdp/releases/latest)

| 本机系统 | 安装包 | 安装方式 |
| --- | --- | --- |
| Windows 64 位 | `onrdp-windows-amd64-setup.exe` | 运行安装程序 |
| macOS Apple 芯片 | `OnRDP-macos-arm64.dmg` | 打开后将 OnRDP 拖到「应用程序」 |
| macOS Intel 芯片 | `OnRDP-macos-amd64.dmg` | 打开后将 OnRDP 拖到「应用程序」 |
| Ubuntu 24.04 / Linux Mint 22（64 位） | `onrdp-linux-amd64.deb` | 在下载目录运行下方的 APT 命令 |

```sh
sudo apt update
sudo apt install ./onrdp-linux-amd64.deb
```

发布页的 `SHA256SUMS` 可用于校验下载文件。macOS 安装包使用临时签名，尚未经过 Apple 公证。

如果所需平台的安装包尚未发布，可以登录 GitHub，在成功的工作流运行中查看 **Artifacts**。也可以从源码构建。[安装包构建记录](https://github.com/diiyw/onrdp/actions/workflows/build.yml) · [开发指南](docs/development.md)

## 添加第一台主机

1. 打开 OnRDP，点击侧栏搜索框旁的「+」，选择「添加主机」，再选择 **RDP**、**SSH**、**VNC**、**RustDesk** 或 **Android**。
2. 填写一个便于识别的名称，再按下方对应的连接方式填写信息。分组可选。
3. 点击「保存」，回到主机列表，双击刚保存的主机打开连接。

### RDP 连接 Windows

1. 在被控电脑的「设置 → 系统 → 远程桌面」启用远程桌面，确认你的 Windows 账号有远程登录权限。Windows 家庭版不能作为 RDP 被控端。[Microsoft 远程桌面设置说明](https://learn.microsoft.com/windows-server/remote/remote-desktop-services/remotepc/remote-desktop-allow-access)
2. 在 OnRDP 的 **RDP** 表单中填写电脑的 IP 地址或域名，以及远程桌面的端口（默认 `3389`）。
3. 填写 Windows 用户名和登录密码。使用域账号时同时填写「域」。

RDP 使用 TLS 和网络级身份验证（NLA）。当前 OnRDP 会跳过服务端证书验证，请仅在受信任的网络中连接受信任的主机。

### SSH 连接终端

1. 选择 **SSH**，填写主机地址、用户名和端口（默认 `22`）。
2. 使用密码登录时填写账号密码。使用私钥时填写本机私钥文件路径，如果私钥已加密，同时填写私钥口令。
3. 保存后双击主机。首次连接时，向主机管理员核对 SHA-256 指纹并确认。OnRDP 会记住该地址和端口的主机密钥，密钥变更时会终止连接。

使用 TOTP 的主机可以在新建或编辑时导入验证器。在 Google 身份验证器里只导出该 SSH 账号，将二维码图片（PNG 或 JPEG）导入 OnRDP，或粘贴 `otpauth-migration://offline?data=…` 导出链接。也可以粘贴 `otpauth://totp/…` 绑定链接。密钥存入本机系统凭据库。勾选该主机的「自动提交验证码」后，服务器只要求验证码时，OnRDP 会直接提交。启用「自动填入验证码」后，登录弹窗打开时会填入当前验证码。你也可以手输验证码。

SSH 终端在顶部标签页中打开。可以用滚轮、触控板或 `Shift+Page Up` 和 `Shift+Page Down` 查看历史输出。每个会话默认保留 5000 行，可在「设置 → 连接 → SSH 滚动历史行数」中调整。

启用剪贴板同步后，可用 `Ctrl+Shift+V`、macOS 上的 `⌘V`，或右键菜单中的「粘贴」。启用 Kitty 粘贴事件的远端终端程序可以接收纯文本或 PNG 图片。 [Kitty 粘贴事件](https://sw.kovidgoyal.net/kitty/clipboard/#allowing-terminal-applications-to-respond-to-paste-events)

### VNC 连接远程桌面

1. 在 **VNC** 表单中填写服务端的 IP 地址或域名及 TCP 端口（默认为 `5900`）。
2. 填写服务端设置的 VNC 密码。如果服务端允许无认证连接，密码可留空。

支持 RFB 3.3、3.7 和 3.8，以及键鼠控制和 Latin-1 剪贴板文本。标准 VNC 密码认证使用密码的前 8 个字节。VNC 会话流量以明文传输。

### RustDesk 连接远程设备

1. 在被控端打开 RustDesk，查看设备 ID 和密码。
2. 在 OnRDP 的 **RustDesk** 表单中填写设备 ID 和密码。被控端允许手动确认时，密码可以留空，由对方接受连接。
3. 若被控端已启用 IP 直连，可在同一字段填入 IP 地址或 `IP:端口`。

使用自建服务器时，在「ID 与中继服务器（可选）」填写 ID 服务器（`hbbs`，默认端口 `21116`）和 `id_ed25519.pub` 中的公钥。若需指定中继服务器（`hbbr`，默认端口 `21117`），在被控端 RustDesk 的「设置 → 网络」中也填写同一地址。填好 ID 服务器后，可点击「复制被控端配置」并到被控端导入。勾选「始终使用中继」可让该主机通过中继连接。[RustDesk 自建服务器配置说明](https://rustdesk.com/docs/en/self-host/client-configuration/)

RustDesk 当前支持单屏画面和键鼠操作，已在 Linux 上验证实际连接。macOS 和 Windows 的原生连接尚待验证。Apple 芯片上的 RustDesk 核心库需要 macOS 12.3 或更新版本。

### Android 投屏

**USB 连接**

1. 在 Android 设备的「开发者选项」中开启「USB 调试」，用数据线连接电脑，并在设备上允许调试。
2. 在 OnRDP 的 **Android** 表单中点击「刷新」，从「ADB 设备」列表选择设备，也可以在「设备序列号」中手动填写。

**无线连接（Android 11 或更新版本）**

1. 将电脑和 Android 设备连到同一个 Wi-Fi。在设备的「开发者选项」中开启「无线调试」，选择使用配对码配对。
2. 在电脑终端用 ADB 执行 `adb pair IP:配对端口`，按提示输入配对码。如果终端找不到 `adb`，可以安装 Android SDK Platform-Tools，并在其目录运行 ADB。[Android 无线调试说明](https://developer.android.com/tools/adb#connect-to-a-device-over-wi-fi)
3. 回到设备的「无线调试」主页，查看「IP 地址和端口」。在 OnRDP 选择「无线连接」，将这里显示的 **连接端口** 和 IP 一起填入「无线调试地址」。上一步的配对端口只用于配对。

## 使用主机列表和连接标签

- 在左侧按名称、地址或分组搜索。单击主机可在右侧查看详情，点击「编辑」可修改或删除主机。点击侧栏边缘的箭头可收起或展开列表。
- 在侧栏「+」菜单里选择「添加分组」，或点击分组行的铅笔图标改名。在行内输入名称，按 `Enter` 保存或按 `Esc` 取消。将主机拖到目标分组即可移动，拖到「未分组」即可移出原分组。
- 点击标题栏「+」可选择已保存的主机。移入或点击分组可展开二级菜单。连接标签使用标题栏下的全部空间。点击「+」左侧的首页按钮可返回当前主机列表。
- 双击主机可打开连接标签。标签前的彩色字块显示主机名首字。点击标签可切换主机，移入标签后点击右侧的 × 可断开该连接。切换标签时其他连接会保持在线，关闭主窗口会结束所有连接。
- 点击会话工具条的「全屏」会把当前标签移到独立窗口。主窗口仍可打开首页、操作其他标签。拖动手柄可移动全屏工具条，点击「窗口模式」可将会话放回原标签栏，连接持续在线。macOS 全屏时，将鼠标移到屏幕顶部可显示系统窗口按钮。单按 `Esc` 会退出 OnRDP 并结束所有连接。
- **RDP** 或 **RustDesk** 连接标签获得焦点且鼠标位于远程画面内时，键盘和鼠标事件会发往远端，由远程系统的键盘布局和输入法处理。将鼠标移到顶部标签栏右侧的工具条、画面黑边或窗口外，即可恢复本机操作。可通过工具条发送远程快捷键。macOS 保留 `Command+Tab` 等系统快捷键。Wayland 下的系统快捷键捕获取决于桌面环境是否允许 XWayland 抓取键盘。
- **Android** 投屏默认跟随当前激活的屏幕，可用工具条的「切换屏幕」固定某个屏幕。工具条还提供返回、主屏幕、最近任务、音量和电源键。将一个或多个 APK 拖进当前投屏标签，可依次安装到该设备。Android 7.0 及以上版本可在支持粘贴的输入框中用电脑输入法输入中文和表情，音频保留在设备上。
- 在「设置」中可切换主题和界面语言，以及管理自动重连与剪贴板同步。主机和凭据保存在本机的加密凭据库中。

## OnRDP 中转服务

1. 在中转机打开「设置 → 中转服务」，选择监听 IP 和端口，然后点击「启动中转服务」。默认在所有 IPv4 接口监听 TCP `8766`，也可填写指定的网卡 IP。启动后点击「连接密钥」并复制。
2. 在另一台设备的 OnRDP 侧栏点击「中转」，填写中转机可达的 IP 或域名和端口，粘贴密钥后点击「连接」。
3. 连接成功后，侧栏会显示中转机保存的主机和分组。双击主机即可在当前设备的标签页打开。点击标题栏的「首页」可切回本地主机。

连接密钥授权访问中转机分享的整个主机列表。OnRDP 使用加密连接传输画面、终端输出和输入，登录凭据由中转机使用。中转 Android 会话打开设备主屏幕。停止中转服务会断开该服务上的会话。

## MCP

打开「设置 → MCP」，填写监听 IP 和端口，勾选「启用 MCP 服务」并保存。服务默认关闭，默认地址为 `http://127.0.0.1:8765/mcp`。在支持 Streamable HTTP 的 MCP 客户端中填入该地址，并将「访问令牌」配置为请求头 `Authorization: Bearer <令牌>`。OnRDP 运行期间会按已保存的设置提供服务。

| 工具 | 参数和结果 |
| --- | --- |
| `list_hosts` | 返回已保存主机的 ID、名称、协议、地址和分组。 |
| `connect_host` | 接收 `host_id`，打开或复用连接，返回当前状态。 |
| `send_keyboard` | 接收 `host_id` 以及 `text` 或 `keys`，例如 `["Ctrl", "Alt", "Delete"]`。 |
| `click_mouse` | 接收 `host_id`、截图像素坐标 `x` 和 `y`，以及可选的 `button`（`left`、`right` 或 `middle`）。坐标从截图左上角的 `(0, 0)` 开始。 |
| `take_screenshot` | 接收 `host_id`，返回当前画面的 PNG 图像。 |
| `execute_ssh_command` | 接收 `host_id` 和 `command`。在 `list_hosts` 中已连接的 SSH 主机上通过独立通道执行非交互式命令，返回 `stdout`、`stderr` 和 `exit_code`。 |

从 `list_hosts` 获取 `host_id` 后调用 `connect_host`，待主机连接成功即可截图或发送输入。SSH 首次连接仍使用 OnRDP 窗口中的主机密钥确认，远端程序启用终端鼠标报告时可接收点击。

SSH 命令调用最多等待 25 秒。标准输出和标准错误各最多返回 64 KiB，任一超出时结果会标记 `truncated`。命令以非零退出码结束时，结果仍包含命令输出和退出码。

## 常见问题

| 问题 | 处理方法 |
| --- | --- |
| RDP 连不上 | 确认被控电脑已开启远程桌面、本机可访问其地址和端口，并检查账号、密码及远程登录权限。 |
| RDP 画面卡顿 | 在「编辑主机 → 显示与共享 → 画面质量」选择「流畅」，保存后重新连接。窗口模式下，「流畅」最高请求 `1280 × 720`，「均衡」最高请求 `1920 × 1080`，「高清」使用主机配置的尺寸。 |
| RDP 全屏分辨率与预期不同 | 全屏时 OnRDP 会按本机屏幕的实际像素请求远程分辨率。最终尺寸受服务端能力限制。若服务端未启用动态分辨率，会保留原有分辨率。 |
| 找不到 Android 设备 | USB 连接时，检查设备是否已允许调试，再点击「刷新」。无线连接时，确认已完成配对，并核对「无线调试」主页当前显示的 IP 和连接端口。 |

## 功能范围与开发

OnRDP 提供 Windows、macOS 和 Linux 桌面版。RDP 的音频、摄像头、驱动器、打印机、智能卡和 USB 重定向尚未接入。

源码运行、打包、硬件解码和原生依赖见开发指南。[开发指南](docs/development.md) · [第三方声明](THIRD_PARTY_NOTICES.md)
