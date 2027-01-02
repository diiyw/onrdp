# OnRDP

**English** · [简体中文](README.zh-CN.md)

**Native remote desktop client · No Electron · No WebView**

Manage **RDP and VNC remote desktops**, **SSH terminals**, **RustDesk connections**, and **Android screen mirroring and control** in one app on Windows, macOS, and Linux. Onix renders the interface natively, and FreeRDP handles RDP connections.

**[Download OnRDP](https://github.com/diiyw/onrdp/releases/latest)** · [Installation](#installation) · [Connection guide](#add-your-first-host)

If OnRDP is useful to you, consider giving it a **Star** on GitHub.

![OnRDP host list and RDP host details with SSH and VNC tabs open](docs/onrdp-screenshot.png)

## Installation

Open the latest release and choose the installer for your system under **Assets**. [GitHub Releases](https://github.com/diiyw/onrdp/releases/latest)

| Your system | Installer | How to install |
| --- | --- | --- |
| Windows (64-bit) | `onrdp-windows-amd64-setup.exe` | Run the installer |
| macOS (Apple silicon) | `OnRDP-macos-arm64.dmg` | Open the disk image and drag OnRDP to Applications |
| macOS (Intel) | `OnRDP-macos-amd64.dmg` | Open the disk image and drag OnRDP to Applications |
| Ubuntu 24.04 / Linux Mint 22 (64-bit) | `onrdp-linux-amd64.deb` | Run the commands below from your download folder |

```sh
sudo apt update
sudo apt install ./onrdp-linux-amd64.deb
```

Use the release's `SHA256SUMS` file to verify your download. The macOS app is ad-hoc signed and has yet to be notarized by Apple.

If your installer is missing from the release, sign in to GitHub and check **Artifacts** on a successful build, or build OnRDP from source. [Installer builds](https://github.com/diiyw/onrdp/actions/workflows/build.yml) · [Development guide (Simplified Chinese)](docs/development.md)

## Add your first host

1. In OnRDP, click **+** next to the sidebar search field, choose **Add host**, then select **RDP**, **SSH**, **VNC**, **RustDesk**, or **Android**.
2. Give the host a name and enter the connection details below. You can also assign it to a group.
3. Click **Save**, then double-click the newly added host in the list to connect.

### Connect through an SSH jump host

When adding or editing an RDP, VNC or SSH host, select **Use an SSH jump host**. Enter the jump host's address, SSH port (default `22`), username and password or private key path. Enter the passphrase if the key is encrypted. To reuse a saved SSH host, right-click the jump host address or click the arrow beside it. You can edit the copied address and credentials before saving. Use the target's address as seen from the jump host and enter the target's own login credentials.

On first connection, verify the jump host's SHA-256 fingerprint. An SSH target has a separate fingerprint to verify. The jump host's SSH server must allow TCP forwarding to the target port.

### Connect to Windows with RDP

1. On the remote PC, turn on Remote Desktop under **Settings → System → Remote Desktop** and make sure your Windows account has permission to connect. Windows Home supports outgoing RDP connections only. [Microsoft's Remote Desktop setup guide](https://learn.microsoft.com/windows-server/remote/remote-desktop-services/remotepc/remote-desktop-allow-access)
2. In the OnRDP **RDP** form, enter the PC's IP address or domain name and the Remote Desktop port (default `3389`).
3. Enter your Windows username and password. Fill in **Domain** if you use a domain account.

RDP uses TLS and Network Level Authentication (NLA). OnRDP currently skips server certificate verification. Connect only to trusted hosts on trusted networks.

The Linux package includes FreeRDP with H.264 support. Select automatic graphics mode and balanced or high quality, then reconnect. When the server sends AVC420 or AVC444, FreeRDP tries VA-API decoding. Smooth quality and bitmap mode use traditional RDP graphics.

Open connection information in the remote toolbar to see the current codec, decoder when known, displayed FPS and receive rate. For relayed sessions these describe the stream received by the viewer.

### Open an SSH terminal

1. Select **SSH**, enter the server address, username and port (default `22`).
2. Enter the account password, or enter the path to a local private key and its passphrase if encrypted.
3. Save the host and double-click it. On first connection, compare the SHA-256 fingerprint with the server administrator’s copy before confirming. OnRDP remembers the key for that address and port and stops the connection if it changes.

For hosts that use TOTP, export just the SSH account from Google Authenticator and import its QR image (PNG or JPEG) when adding or editing the host. You can also paste an `otpauth-migration://offline?data=…` export link or an `otpauth://totp/…` setup link. OnRDP stores the secret in the system credential store. If you enable **Automatically submit verification codes** for the host, OnRDP sends the code directly when the server asks only for a verification code. With **Autofill verification codes**, OnRDP fills the code when the login dialog appears. You can also enter codes by hand.

The terminal opens in a tab. Use the mouse wheel, trackpad, or `Shift+Page Up` and `Shift+Page Down` to scroll through output. Each session keeps 5000 lines of history by default. Change the limit under **Settings → Connection → SSH scrollback lines**.

With clipboard sharing enabled, use `Ctrl+Shift+V`, `⌘V` on macOS, or **Paste** in the terminal context menu. Terminal applications that enable Kitty paste events can receive either plain text or a PNG image. [Kitty paste events](https://sw.kovidgoyal.net/kitty/clipboard/#allowing-terminal-applications-to-respond-to-paste-events)

### Manage remote files

Once connected, click the folder icon in the toolbar to open **Remote files**.

- **SSH** uses SFTP over your existing connection, including when you use a jump host. The destination server must have SFTP enabled.
- **Android** uses the mirrored device’s ADB connection and opens `/sdcard` by default. Access depends on the permissions the device grants to ADB.
- **RustDesk** opens a separate file transfer session the first time you open the panel. The peer must allow file transfer and may prompt for approval again. You can rename items within a folder. Moving items between folders is unavailable.

The folder button is hidden in RDP, VNC and sessions opened through the OnRDP relay.

Type an absolute or relative path in the path bar. Click a matching folder or select it with ↑ or ↓ and press `Enter`. You can also press `Enter` to open the path you typed, press `Esc` to cancel, or double-click a folder in the list.

Right-click an item to download a file, open a folder or rename it. Choose **Rename** to edit the name in place. Press `Enter` to save or `Esc` to cancel. Right-click any item or empty space in the list to **Upload file** or create a **New folder** in the current directory. Transfers stop if the destination name is taken.

Click **Select multiple** to check items across pages. **Select all** includes every item in the current directory. You can also hold `Ctrl` (`⌘` on macOS) to toggle individual items or `Shift` to select a range. Use the icons at the top of the panel or right-click the selection.

- **Move** accepts an absolute or relative path to an existing folder on the same server. If any destination name is taken, the entire batch stops before moving anything.
- **Delete** asks once before permanently removing the selection, including all folder contents. Deleting a symbolic link leaves its target intact.

Stopping an operation leaves completed changes in place.

### Connect with VNC

1. In the **VNC** form, enter the server IP address or domain name and the TCP port (default `5900`).
2. Enter the server's VNC password. Leave it blank if the server accepts unauthenticated VNC sessions.

OnRDP supports RFB 3.3, 3.7, and 3.8, keyboard and mouse input, and Latin-1 clipboard text. Standard VNC password authentication uses the first eight bytes of the password. VNC session traffic is unencrypted.

Automatic VNC encoding requests Tight and ZRLE compression and also accepts Hextile, Raw and CopyRect. Direct VNC sessions decode on the CPU. You can prefer Raw on fast local networks.

### Connect with RustDesk

1. Open RustDesk on the remote device to find its device ID and password.
2. In the OnRDP **RustDesk** form, enter the ID and password. If the remote device allows manual approval, you can leave the password blank and have the person at the device accept the connection.
3. If the remote device has direct IP access enabled, you can enter its IP address or `IP:port` in the device ID field.
4. If the device offers multiple Windows sessions, choose **Console** for the physical desktop or select an **RDP** session by name and ID. Press Esc to cancel. If you connect through an OnRDP relay, update both the relay and the viewer.

For a self-hosted setup, open **ID and relay servers (optional)** and enter your ID server (`hbbs`, default port `21116`) and the public key from `id_ed25519.pub`. To specify a relay server (`hbbr`, default port `21117`), enter the same address under **Settings → Network** in RustDesk on the remote device. After entering the ID server, you can use **Copy settings for the remote device** and import the configuration there. Select **Always use relay** to route this host's connections through the relay. [RustDesk self-hosted client configuration](https://rustdesk.com/docs/en/self-host/client-configuration/)

RustDesk supports single-display streaming and keyboard and mouse control. RustDesk connections have been verified on Linux. Verification on macOS and Windows is pending. The RustDesk core on Apple silicon requires macOS 12.3 or later.

Linux packages built with the extended core can receive H.264 and H.265 when the RustDesk peer offers them. The viewer tries VA-API first and falls back to software decoding. The active decoder appears in connection information.

### Mirror an Android device

**USB**

1. Turn on **USB debugging** in **Developer options** on the Android device. Connect it to your computer with a data cable and allow debugging when prompted.
2. In the OnRDP **Android** form, click **Refresh** and select the device under **ADB devices**, or enter its **Device serial** manually.

**Wi-Fi (Android 11 or later)**

1. Connect both devices to the same Wi-Fi network. In **Developer options** on Android, enable **Wireless debugging** and choose **Pair device with pairing code**.
2. In a terminal on your computer, run `adb pair IP:PAIRING_PORT` and enter the pairing code when prompted. If the terminal cannot find `adb`, install Android SDK Platform-Tools and run ADB from that directory. [Android wireless debugging guide](https://developer.android.com/tools/adb#connect-to-a-device-over-wi-fi)
3. Return to the main **Wireless debugging** screen and find **IP address & port**. In OnRDP, choose **Wireless connection** and enter that IP address and **connection port** in **Wireless debugging address**. The pairing port from step 2 is only for pairing.

## Manage hosts and connection tabs

- Search the sidebar by host name, address, or group. Click a host to see its details on the right. Select **Edit** to change or delete it. Use the arrow at the edge of the sidebar to collapse or expand it.
- Choose **Add group** from the sidebar **+** menu, or click the pencil on a group row to rename it. Enter the name in the row and press `Enter` to save or `Esc` to cancel. Drag a host onto a group to move it there, or onto **Ungrouped** to remove its group assignment.
- Click **+** in the title bar to connect to a saved host. Hover over or click a group to open its submenu. Connection tabs use the full area below the title bar. Click **Home** to the left of **+** to return to the current host list.
- Double-click a host to open its connection tab. Each tab shows its host’s initial on a colored badge. Click the tab to switch, or hover over it and click × on the right to disconnect. Other tabs stay connected. Closing the main window ends all connections.
- Select **Full screen** on a session toolbar to move that tab into its own window. The main window stays available for the host list and other tabs. Use the handle to move the floating toolbar, or select **Windowed** to return the live session to the tab strip. On macOS, move the pointer to the top of the screen to reveal the system window controls. When the full-screen session has keyboard focus, `Esc` goes to the remote device. On Android it acts as the Back button.
- A focused **RDP** or **RustDesk** session sends keyboard and mouse events to the remote desktop while the pointer is over the image. Typing uses the remote desktop’s layout and input method. Move the pointer onto the toolbar at the right of the tab strip, into the margins, or outside the window to resume local control. Use the toolbar to send remote shortcuts. On macOS, shortcuts reserved by the system, such as `Command+Tab`, stay local. On Wayland, shortcut capture depends on the compositor allowing XWayland keyboard grabs.
- An **Android** session opens on the built-in screen. Switching back from another host restores the last selected display. Click the active Android host tab again to return to the built-in screen. Apps running on separate displays appear in the toolbar with their icons and names. Click an app tab to switch to it. The × on an app tab closes that app immediately. The × on the host tab disconnects the device. The toolbar also provides Back, Home, Recents, volume, and power controls. Drop one or more APK files onto the active mirroring tab to install them on the device in sequence. On Android 7.0 and later, you can use your computer’s input method for Chinese characters and emoji. Compatible editors such as Oneach insert text at the caret without using the clipboard. Other editors use paste. For relayed connections, update OnRDP on the host connected to Android. The candidate window follows the Android caret when available. If the app exposes only the field bounds, it appears near your click inside the field or at the start of the field. If focus is unavailable, it uses your last click in the mirrored image.
- In **Settings**, change the theme or language and manage automatic reconnection and clipboard sync. OnRDP stores hosts and credentials in the local encrypted vault.

### Play remote audio

Remote audio plays on your computer by default. Click the speaker in the remote toolbar to mute or unmute the current tab. Each tab keeps its choice when you switch tabs, enter fullscreen or reconnect. To start new connections muted, clear **Settings → Connection → Play remote audio**.

- **RDP** and **RustDesk** require the remote host to allow audio playback. This feature leaves your local microphone off.
- **Android** requires Android 11 or later. Unlock Android 11 devices before connecting. During mirroring, sound may play only on your computer. The speaker controls local playback. The Android volume buttons adjust the device volume.
- **VNC** requires a server with the [QEMU audio extension](https://github.com/qemu/qemu/blob/master/ui/vnc.c) enabled. Standard VNC and SSH terminals have no system audio channel.

For OnRDP relay sessions, update both the relay and the viewer. Audio plays only on the viewer. Relaying RustDesk audio requires a core with the audio callback extension shipped in the Linux package.

## OnRDP relay service

1. On the relay machine, open **Settings → Relay service**, choose a listen address and port, then select **Start relay service**. The default is QUIC on UDP port `8766` on all IPv4 interfaces. Allow the configured UDP port in the firewall and use UDP for any port forwarding. Select **Connection key** and copy the key.
2. On the other device, select **Relay** in the OnRDP sidebar. Enter the relay machine's reachable IP address or hostname and port, paste the key, and select **Connect**.
3. The sidebar shows the relay's saved hosts and groups. Double-click a host to open it in a tab on the current device. Use **Home** in the title bar to return to your local hosts.

Upgrade OnRDP on both devices to use QUIC. Existing relay addresses and connection keys still work after the upgrade. The connection key grants access to the relay's full shared host list. OnRDP encrypts session data and uses the saved login credentials on the relay machine. In a relayed Android session, the local toolbar shows apps running on separate displays. Select an app tab to switch to it, or click the active Android host tab again to return to the built-in screen. Both devices need a version that supports relayed app tabs. Stopping the relay closes its sessions.

For Android sessions, updated desktop clients with the bundled decoder receive the device's H.264 stream directly through the relay. The relay forwards each video packet as it arrives. Older QUIC clients and relays, or clients without a working decoder at startup, continue to use pixel updates. On slower connections, lower the video bitrate or frame rate in the Android host settings on the relay machine.

For RustDesk, update both the OnRDP relay and the viewer. A relay with the extended core forwards negotiated H.264 or H.265 packets unchanged for decoding on the viewer. If decoding fails, the viewer requests a switch back to regular RustDesk frames and tile delivery.

With both ends updated, Linux relays can encode sustained large changes in RDP and VNC desktops as H.264 using VA-API. This requires a working hardware encoder on the relay and an H.264 decoder on the viewer. The relay returns to tiles when the screen settles or video processing fails.

Tile transfer for RDP, VNC and RustDesk processes input independently of video transmission. The relay skips unchanged blocks on screens up to 16,777,216 pixels. Small edits and flat colors use lossless encoding. Detailed images may use JPEG to reduce bandwidth, which can soften fine details. Older peers continue to use the existing lossless format.

## MCP

In **Settings → MCP**, enter the listen IP and port, enable the MCP server, and save. The server starts disabled with the default URL `http://127.0.0.1:8765/mcp`. Use that URL in a client that supports Streamable HTTP and put the **Access token** in the `Authorization: Bearer <token>` header. OnRDP uses the saved listener settings while the app is running.

| Tool | Arguments and result |
| --- | --- |
| `list_hosts` | Returns the IDs, names, protocols, addresses, and groups of saved hosts. |
| `connect_host` | Takes `host_id`, opens or reuses a connection, and returns its current state. |
| `send_keyboard` | Takes `host_id` and either `text` or `keys`, such as `["Ctrl", "Alt", "Delete"]`. |
| `click_mouse` | Takes `host_id`, screenshot pixel coordinates `x` and `y`, and an optional `button` (`left`, `right`, or `middle`). The origin is the top-left pixel at `(0, 0)`. |
| `take_screenshot` | Takes `host_id` and returns the current screen as a PNG image. |
| `execute_ssh_command` | Takes `host_id` and `command`. Runs the command in a separate channel on a connected SSH host from `list_hosts` and returns `stdout`, `stderr`, and `exit_code`. |

Use the host ID from `list_hosts` with `connect_host`. Once the session connects, it can receive input and return screenshots. Confirm SSH host keys in the OnRDP window on first connection. SSH clicks reach terminal programs that enable mouse reporting.

SSH command calls wait up to 25 seconds. Each output stream is capped at 64 KiB and the result sets `truncated` if either stream exceeds that limit. A nonzero exit code is returned with the command's output.

## Troubleshooting

| Problem | What to check |
| --- | --- |
| RDP won't connect | Make sure Remote Desktop is enabled on the remote PC and that its address and port are reachable. Check your username, password, and remote sign-in permissions. |
| RDP display is slow | Open the host's settings and choose **Smooth** under **Display and sharing → Picture quality**, then save and reconnect. In windowed mode, **Smooth** requests up to `1280 × 720`, **Balanced** requests up to `1920 × 1080`, and **High** uses the host's configured dimensions. |
| The RDP resolution is different in full screen | OnRDP requests the local display's native pixel dimensions. The final resolution depends on the server. If the server does not support dynamic resolution, the session keeps its existing resolution. |
| An Android device is missing | For USB, check that you accepted the debugging prompt, then click **Refresh**. For Wi-Fi, complete pairing and confirm the current IP address and connection port on the main **Wireless debugging** screen. |

## Platform support and development

OnRDP is a desktop app for Windows, macOS, and Linux. RDP redirection for microphones, cameras, drives, printers, smart cards, and USB devices is currently unavailable.

The development guide covers building from source, packaging, hardware decoding, and native dependencies. [Development guide (Simplified Chinese)](docs/development.md) · [Third-party notices](THIRD_PARTY_NOTICES.md)
