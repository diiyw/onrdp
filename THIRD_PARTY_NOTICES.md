# Third-party notices

OnRDP uses [Onix v0.17.0](https://github.com/onix-engine/onix/releases/tag/v0.17.0) (MIT) through Go modules. Its source and version, and those of the other Go dependencies, are recorded in `go.mod` and `go.sum`.

Remote audio playback uses [Oto v3.5.1](https://github.com/ebitengine/oto/tree/v3.5.1) (Apache-2.0) and the [PulseAudio client](https://github.com/jfreymuth/pulse/tree/v0.1.3) (MIT) on Linux.

The RDP protocol engine is [FreeRDP](https://github.com/FreeRDP/FreeRDP), including WinPR, under Apache-2.0. OnRDP links directly to its libraries through cgo. The former gopher-rdp implementation has been removed. The native bridge in `internal/rdpclient` implements software framebuffer delivery, input, audio playback, text clipboard integration and connection lifecycle; no external FreeRDP desktop client is launched.

SSH sessions use the Go SSH implementation (BSD-3-Clause), Charmbracelet’s virtual terminal emulator (MIT) and [pkg/sftp](https://github.com/pkg/sftp) (BSD-2-Clause). [Go SSH](https://pkg.go.dev/golang.org/x/crypto/ssh) · [Charmbracelet x/vt](https://github.com/charmbracelet/x/tree/vt/v0.1.0/vt)

RustDesk connections use the RustDesk 1.5.3 core library under AGPL-3.0. OnRDP loads the bundled library at runtime and uses the upstream Flutter Rust Bridge 1.80 C ABI for session events, pixels, and input. The package contains the license text and a manifest with the exact source revision, build recipe and library digest under `NativeLicenses/rustdesk`. Stock packages also record the verified upstream archive digest. Linux packages built with the OnRDP media extension include the RustDesk source patch, bridge, video and audio callbacks and build script in that directory. These changes to RustDesk are available under AGPL-3.0. The extension passes compressed H.264 and H.265 packets to OnRDP for forwarding or decoding with the bundled FFmpeg library. It also decodes Opus to PCM for relayed audio. [RustDesk 1.5.3 release](https://github.com/rustdesk/rustdesk/releases/tag/1.5.3)

Linux packages include [FreeRDP 3.33.0](https://github.com/FreeRDP/FreeRDP/tree/3.33.0) and WinPR, built with FFmpeg acceleration. The decoder reporting patch, license and build script are included in `NativeLicenses/freerdp`. The Linux relay encoder and FreeRDP use the system FFmpeg libraries. VNC uses system zlib to decompress Tight and ZRLE streams.

The macOS dependency build script pins FreeRDP 3.33.0 and verifies the source archive SHA-256. The release package contains the native libraries required by that build, including OpenSSL (Apache-2.0), together with their upstream license texts and a version/source manifest under `OnRDP.app/Contents/Resources/NativeLicenses`. FreeRDP's upstream source is available at <https://github.com/FreeRDP/FreeRDP/tree/3.33.0>; OpenSSL's source URL is recorded in the manifest. System libraries and frameworks are supplied by macOS.

The application icon is drawn for OnRDP. Interface icons use the regular weight of Phosphor Icons (MIT). The upstream copyright and license are included in `resources/app/icons/PHOSPHOR-LICENSE`. [Phosphor Icons](https://github.com/phosphor-icons/core)

Android mirroring uses the Android server from [scrcpy 5.0.1](https://github.com/Genymobile/scrcpy/tree/v5.0.1) (Apache-2.0) and its host protocol. The Linux VA-API loader in `native/scrcpy/vaapi_shim.c` is adapted from the same release. The OnRDP decoder links [FFmpeg 9.0.2](https://ffmpeg.org/releases/ffmpeg-9.0.2.tar.xz) (LGPL-2.1-or-later). The build recipe in `scripts/bundle-scrcpy.py` verifies both the FFmpeg source and the [scrcpy release archive](https://github.com/Genymobile/scrcpy/releases/tag/v5.0.1). The decoder, adb, server, and license texts are packaged in `tools/scrcpy`.

## github.com/pkg/sftp@v1.13.13

```text
Copyright (c) 2013, Dave Cheney
All rights reserved.

Redistribution and use in source and binary forms, with or without modification, are permitted provided that the following conditions are met:

 * Redistributions of source code must retain the above copyright notice, this list of conditions and the following disclaimer.
 * Redistributions in binary form must reproduce the above copyright notice, this list of conditions and the following disclaimer in the documentation and/or other materials provided with the distribution.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS "AS IS" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT HOLDER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE, DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT (INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
```

## github.com/kr/fs@v0.1.0

```text
Copyright (c) 2012 The Go Authors. All rights reserved.

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are
met:

   * Redistributions of source code must retain the above copyright
notice, this list of conditions and the following disclaimer.
   * Redistributions in binary form must reproduce the above
copyright notice, this list of conditions and the following disclaimer
in the documentation and/or other materials provided with the
distribution.
   * Neither the name of Google Inc. nor the names of its
contributors may be used to endorse or promote products derived from
this software without specific prior written permission.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS
"AS IS" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT
LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR
A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT
OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,
SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT
LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,
DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY
THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT
(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE
OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
```
