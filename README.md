# Go-Sing VPN Client GUI

<div style="display: flex; justify-content: space-between; align-items: center;">
<img src="Icon.png" height="300">
</div>

A Windows VPN client GUI for sing-box written in Go. 

> **⚠️ Note**: This is an independent project with no association or endorsement from the sing-box team.

## ✨ Features

<div style="display: flex; justify-content: space-between; align-items: center;">
<img src="app_screenshot.png" height="600">
</div>


- **Full sing-box compatibility**: Supports all sing-box features including DNS, routing, and different outbound protocols
- **Installs sing-box**: Downloads the sing-box that its delivery config names, checks it against its SHA-256, and downloads it again if it goes missing or does not run. A release of go-sing keeps its sing-box version until the next release; only a build that fetches its delivery config from a web server updates sing-box by itself (see [delivery/README.md](delivery/README.md))
- **Easy configuration**: Simple GUI for managing VPN connections
- **System tray**: Minimize to system tray for background operation
- **Admin privileges**: Automatic elevation when required
- **Customizable**: Support for custom delivery configurations

## 📋 Requirements

- Admin privileges required for VPN operations
- Self-hosted config

## 🚀 Quick Start

### For Users

1. Download the latest release
2. Run `go-sing.exe`
3. Enter your subscription URL: the `https://` address of a sing-box config JSON
4. Click "Update Config" to fetch the configuration
5. Click "Start" to connect to VPN

## 🔒 Security

- **Your subscription runs with administrator rights.** go-sing runs sing-box with administrator rights and the config that your subscription serves, so whoever controls the subscription, or the server it is on, controls what sing-box does on your PC. Use only a subscription that you trust.
- **Only `https://` addresses.** Anyone between you and an `http://` server can change its answer, so go-sing refuses `http://` addresses (except those of the PC itself, such as `http://127.0.0.1`) and redirects from `https://` to `http://`.
- **No kill switch.** When the VPN connection drops, because sing-box ends or the process that runs it is killed, your traffic goes over your usual connection, outside the VPN. go-sing then brings its window up, says so in its log, and shows its icon in the notification area without colour; it does not block the traffic.

### For Developers

#### Prerequisites

Go 1.27 or newer, and a C compiler for Windows: on Windows the one that Fyne asks for, elsewhere mingw-w64 (`x86_64-w64-mingw32-gcc`).

```bash
go mod download
go install fyne.io/tools/cmd/fyne@v1.7.5
```

#### Build

```bash
GOFLAGS="-trimpath -ldflags=-s -ldflags=-w" fyne package -os windows -icon Icon.png -name go-sing
```

On Linux or macOS, put `CGO_ENABLED=1 GOOS=windows GOARCH=amd64 CC=x86_64-w64-mingw32-gcc` in front.
`-trimpath` keeps the paths of your machine out of the program, and `-s -w` leaves out its debug symbols.

The releases are built the same way by [.github/workflows/release.yml](.github/workflows/release.yml) when a tag
such as `v1.2.1` is pushed: from the tagged source alone, into a draft release that gives the program's SHA-256.

####  Delivery config
go-sing is built with `delivery/delivery_config.json`, which names the sing-box that it downloads and the SHA-256
of its archive. [delivery/README.md](delivery/README.md) says how to change it for a build of your own.

#### Tests

```bash
go test ./config/... ./vpn/... ./internal/...
GO_SING_NETWORK_TESTS=1 go test -run BuiltIn ./config/   # downloads the sing-box of the delivery config
```

These run on any system. The tests that run `go-sing.exe` on a Windows desktop in a
virtual machine, with the real sing-box and real traffic, are described in
[e2e/README.md](e2e/README.md).

## ⚙️ Configuration

###  Hosting Your Config

You need to host your sing-box configuration JSON file somewhere accessible via HTTPS. Here are some free options:

- **GitHub Pages**: Create a public repository and enable GitHub Pages
- **Cloudflare Pages**: Deploy static files with Cloudflare
- **Netlify**: Host static files for free
- **Any web server**: Host the JSON file on your own server

Your config should be a valid sing-box configuration. Check the [sing-box documentation](https://sing-box.sagernet.org/) for details.

## 🌐 Supported Protocols

Since this client uses sing-box, it supports all protocols that sing-box supports:

- Shadowsocks
- VMess
- VLESS
- Trojan
- Hysteria
- TUIC
- WireGuard
- And many more...

Check the [sing-box documentation](https://sing-box.sagernet.org/configuration/outbound/) for the complete list.

## 🔧 Troubleshooting

###  Common Issues

1. **"Admin privileges required"**: The client needs admin rights to manage network interfaces
2. **"Config not found"**: Make sure your subscription URL returns a valid sing-box JSON config
3. **"sing-box not available"**: Check your internet connection - the client downloads sing-box automatically
