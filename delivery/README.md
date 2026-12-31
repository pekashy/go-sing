## 🎨 Delivery config

`delivery_config.json` names the sing-box that go-sing's installer brings, and that a go-sing without an installer
downloads. It is built into go-sing (see `delivery.go`), so a release needs no web server for it:

```json
{
  "default_subscription_url": "",
  "sing_box_license_file": "https://raw.githubusercontent.com/SagerNet/sing-box/3b3a25100899c0bf9de688d8371454b7b0255694/LICENSE",
  "sing_box_zip_url": "https://github.com/SagerNet/sing-box/releases/download/v1.12.0-rc.4/sing-box-1.12.0-rc.4-windows-amd64.zip",
  "sing_box_zip_sha256": "db397551845fdaf901e10dbcc25a5fabebd2a22a0f7fb49db0e6c9d96cd4a51f",
  "in_archive_exec_path": "sing-box-1.12.0-rc.4-windows-amd64/sing-box.exe",
  "sing_box_version": "1.12.0-rc.4"
}
```

- `sing_box_zip_url`: the archive of sing-box for Windows on x64.
- `sing_box_zip_sha256`: the SHA-256 of that archive. Nothing is taken from an archive that differs from it, since
  the sing-box in it runs with administrator rights: `installer/stage.py` stops, and a go-sing without an installer
  unpacks no such archive, and downloads it again only an hour later or when the delivery config changes. GitHub
  lists the SHA-256 beside each file of a release, and `sha256sum` gives it for a file that you have downloaded.
- `in_archive_exec_path`: where `sing-box.exe` is in the archive.
- `sing_box_version`: what the installer's notice says, and what a go-sing without an installer records once that
  sing-box is installed; a delivery config with another version makes such a go-sing download the archive again.
- `sing_box_license_file`: sing-box's licence, which a go-sing without an installer keeps beside sing-box. A licence
  that cannot be downloaded is logged as a warning and does not stop the installation. The installer takes the
  licence from the archive.
- `default_subscription_url`: a subscription that go-sing sets up for a user who has none yet. It must be an
  `https://` address, and it gets administrator rights on your users' PCs (see "Security" in the main README).

### A build of your own

To hand go-sing to friends with settings of your own, change `delivery_config.json` and build go-sing and its
installer as the main README says. `go test ./config/` checks that the file names everything that go-sing needs, and
`GO_SING_NETWORK_TESTS=1 go test -run BuiltIn ./config/` downloads the archive and compares its SHA-256.

sing-box is under the GPL, which asks whoever passes it on to say where its source is. `installer/stage.py` writes
that into the installer's notice and, with `--notes`, into a text for the notes of a release. For an archive from
sing-box's releases on GitHub it names the tag that the archive was built from; for any other archive, give the
place of the source with `--source`.

To change the settings later without a new build, host the file at an `https://` address and give that address to
the build:

```bash
GOFLAGS="-trimpath -ldflags=-s -ldflags=-w -ldflags=-X=go-sing/config.DeliveryConfigURL=https://your-site.com/delivery_config.json" \
  fyne package -os windows -icon Icon.png -name go-sing
```

Such a build fetches the file when it starts and every hour. An installed go-sing takes only
`default_subscription_url` from it: its sing-box is the one that the installer brought, and a newer one comes with a
newer installer. A go-sing without an installer also installs the sing-box that the file names, once the VPN is
stopped. For such a go-sing, whoever can change the file chooses the program that runs with administrator rights on
your users' PCs: its checksum guards against an archive that is damaged or changed on the way, not against a changed
file.

The environment variable `GO_SING_DELIVERY_URL` names another delivery config at run time; the end-to-end tests use
it.
