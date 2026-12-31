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
- **Brings sing-box**: The installer brings the sing-box that the delivery config names, checked against its SHA-256 when the installer is built, and puts it into Program Files beside go-sing. A release of go-sing keeps its sing-box version until the next release (see [delivery/README.md](delivery/README.md))
- **Easy configuration**: Simple GUI for managing VPN connections
- **System tray**: Minimize to system tray for background operation
- **Admin privileges**: Automatic elevation when required
- **Customizable**: Support for custom delivery configurations

## 📋 Requirements

- Admin privileges required for VPN operations
- Self-hosted config

## 🚀 Quick Start

### For Users

1. Download `go-sing-<version>-setup.exe` from the latest release and run it. Windows asks for administrator rights, because go-sing is installed for every user of the PC
2. Start go-sing from the Start menu or from its icon on the desktop
3. Enter your subscription URL: the `https://` address of a sing-box config JSON
4. Click "Update Config" to fetch the configuration
5. Click "Start" to connect to VPN. Windows asks for administrator rights each time, for the process that runs sing-box

The installer is not signed, so Windows may say that it protected your PC: choose "More info", then "Run anyway". The notes of each release give the installer's SHA-256, which `Get-FileHash go-sing-<version>-setup.exe` in PowerShell shows for the file that you downloaded.

#### Coming from go-sing 1.2 or earlier

Those versions were a `go-sing.exe` that you put into a folder of your own. Run the installer while that go-sing is running: the installer stops it, and its VPN with it. The installed go-sing takes over its subscription when you first start it, and then removes the old `go-sing.exe` and the folder `go-sing-data` beside it, and nothing else. An old go-sing that was not running is left as it is: enter your subscription URL in the new one, and remove the old folder yourself.

The installer installs nothing while a go-sing runs that it cannot stop, and says which one: quit that go-sing from its icon in the notification area, or restart Windows, and run the installer again.

#### Where go-sing keeps its files

| Folder | What is in it | Who can change it |
| --- | --- | --- |
| `C:\Program Files\go-sing` | `go-sing.exe`, `sing-box.exe`, the licences | administrators |
| `%LOCALAPPDATA%\go-sing` | your subscription URL (`app_config.json`) and the config that it served (`config.json`) | you |
| `C:\ProgramData\go-sing\logs` | `sing-box.log` of the VPN that runs or ran last, and the logs of the five times before; each can be read by the user whose VPN it was, and by administrators | administrators |
| `C:\ProgramData\go-sing\run` | a folder for each user who starts the VPN, which sing-box runs in | administrators, who alone can read it |

sing-box takes a file that your config names without a folder, such as a rule set or its cache, from its folder in `C:\ProgramData\go-sing\run`. Name such a file with its whole path if you want it elsewhere.

go-sing uses `C:\ProgramData\go-sing` only if nobody but an administrator can have written to it. A folder of that name that it cannot trust is moved aside, as `go-sing.untrusted-` with letters and digits after it, and go-sing makes a new one.

#### Removing go-sing

Remove go-sing from Windows' list of installed apps. That stops go-sing and its VPN, and removes go-sing's folders in Program Files and ProgramData, and the settings of the account that answered Windows' prompt for administrator rights: yours, unless you gave the prompt another account's password. Every other user of the PC removes `%LOCALAPPDATA%\go-sing` from their own profile.

`go-sing.exe` does the part of this that is outside Program Files. If the file is gone, as when a virus scanner took it away, the uninstaller removes the rest and names the folders that stay, for you to remove.

#### Without the installer

A `go-sing.exe` that is started from a folder of your own, without its installer, still works as go-sing 1.2 did: it downloads sing-box and keeps everything in `go-sing-data` beside it.

## 🔒 Security

- **Your subscription runs with administrator rights.** go-sing runs sing-box with administrator rights and the config that your subscription serves, so whoever controls the subscription, or the server it is on, controls what sing-box does on your PC. Use only a subscription that you trust.
- **Only `https://` addresses.** Anyone between you and an `http://` server can change its answer, so go-sing refuses `http://` addresses (except those of the PC itself, such as `http://127.0.0.1`) and redirects from `https://` to `http://`.
- **Only an administrator can change what runs with administrator rights.** The installer puts go-sing and sing-box into Program Files. The process that runs sing-box takes `sing-box.exe` from there and from nowhere else, gets the config from go-sing's window, and keeps the config and sing-box's log in `C:\ProgramData\go-sing`, where only administrators can write. So a program without administrator rights can no longer put another `sing-box.exe`, or a library for it to load, in the place of the real one. What such a program still can do is change the config: it can write to `%LOCALAPPDATA%\go-sing` as you can, and what is there runs with administrator rights the next time you start the VPN and agree to Windows' prompt. A `go-sing.exe` that runs without its installer has no such protection: everything it runs is in a folder that your programs can write to.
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

#### Installer

The installer is made by [Inno Setup](https://jrsoftware.org/isinfo.php) from [installer/go-sing.iss](installer/go-sing.iss), on Windows.
[installer/inno-setup.env](installer/inno-setup.env) names the version that the releases are made with; the script
takes none before it. In PowerShell, with Python 3 and with `go-sing.exe` built as above:

```powershell
python installer\stage.py stage    # sing-box.exe of the delivery config, and the licences
Copy-Item go-sing.exe stage
& "C:\path\to\Inno Setup\ISCC.exe" /DAppVersion=1.3.0 "/DStage=$PWD\stage" installer\go-sing.iss
```

`stage.py` downloads the sing-box archive that `delivery/delivery_config.json` names, and stops if its SHA-256 is not
the one given there. The installer, `stage\go-sing-1.3.0-setup.exe`, also brings sing-box's licence and a notice that
says where the source of that sing-box is, as its licence, the GPL, asks of whoever passes sing-box on.

The releases are built the same way by [.github/workflows/release.yml](.github/workflows/release.yml) when a tag
such as `v1.3.0` is pushed: from the tagged source alone, into a draft release that holds the installer and gives its
SHA-256.

####  Delivery config
go-sing is built with `delivery/delivery_config.json`, which names the sing-box that its installer brings and the
SHA-256 of its archive. [delivery/README.md](delivery/README.md) says how to change it for a build of your own.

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
3. **"sing-box not available"**: Check your internet connection - a go-sing without its installer downloads sing-box automatically
4. **"Reinstall go-sing"** on the Start button: `sing-box.exe` is gone from `C:\Program Files\go-sing` or does not run. Run the installer again; if the file goes missing again, a virus scanner may be taking it away
