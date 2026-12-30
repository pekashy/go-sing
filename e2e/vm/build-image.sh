#!/usr/bin/env bash
# Builds the disk image of a Windows test VM, unattended, as the three layers that
# e2e/README.md describes under "The Windows image".
#
# usage: build-image.sh [target] [--reinstall] [--only-windows]
#        build-image.sh [target] --windows-key   print what identifies the Windows layer
set -euo pipefail
. "$(dirname "$0")/lib.sh"

target=""; reinstall=""; only_windows=""; print_key=""
for arg in "$@"; do
    case "$arg" in
        win*) target="$arg" ;;
        --reinstall) reinstall=1 ;;
        --only-windows) only_windows=1 ;;
        --windows-key) print_key=1 ;;
        *) die "unknown argument '$arg'" ;;
    esac
done
vm_target "$target"

OPENSSH_RELEASE=10.4.0.0p1-Preview
# The SHA-256 of the release's assets as GitHub lists them; a new release needs its own.
case "$OPENSSH_ASSET" in
    OpenSSH-Win64.zip) OPENSSH_SHA256=b67ff8becd203502190ec42ac7787c24c2cd3325ed7700485fe7a1c83d2a7957 ;;
    OpenSSH-ARM64.zip) OPENSSH_SHA256=d2b1928225479fec9e0c938f527fdb5ed676446cca1bbcc5af84aca1f272842e ;;
    *) die "no checksum for $OPENSSH_ASSET of OpenSSH $OPENSSH_RELEASE" ;;
esac
VIRTIO_WIN_URL=https://fedorapeople.org/groups/virt/virtio-win/direct-downloads/archive-virtio/virtio-win-0.1.302-1/virtio-win-0.1.302.iso
VIRTIO_WIN_SHA256=303f7ae40dad495d6ae474fdc571df58958a4dbc5c37a522d80f9a203867949d
DISK_SIZE=64G
# Raise this when the way the Windows layer is built changes, to have every copy rebuilt.
LAYOUT=2

for tool in "qemu-system-$QEMU_ARCH" qemu-img wimlib-imagex xorriso python3 curl ssh ssh-keygen; do
    command -v "$tool" >/dev/null || die "missing tool: $tool"
done
mkdir -p "$DL_DIR" "$BUILD_DIR" "$IMAGE_DIR"

extract_cab() { # extract_cab <cab> <dir>
    mkdir -p "$2"
    if command -v bsdtar >/dev/null; then bsdtar -xf "$1" -C "$2"
    elif command -v cabextract >/dev/null; then cabextract -q -d "$2" "$1"
    else tar -xf "$1" -C "$2"
    fi
}

# --- which Windows ------------------------------------------------------------------
catalog_dir="$BUILD_DIR/catalog"
if [ ! -f "$catalog_dir/products.xml" ]; then
    curl -fsSL --retry 5 --retry-delay 3 -o "$BUILD_DIR/products.cab" "$WIN_CATALOG"
    extract_cab "$BUILD_DIR/products.cab" "$catalog_dir"
fi
catalog_entry="$(python3 "$VM_LIB_DIR/catalog.py" "$catalog_dir/products.xml" "$WIN_ARCH")" \
    || die "no $WIN_ARCH en-us Professional image in the catalog"
# shellcheck disable=SC2086
set -- $catalog_entry
esd_name="$1"; esd_sha1="$2"; esd_url="$3"

windows_key="$(digest "$LAYOUT" "$TARGET" "$esd_sha1" "$DISK_SIZE" "$OPENSSH_RELEASE" "$VIRTIO_WIN_SHA256" \
    "@$VM_LIB_DIR/autounattend.xml" "@$VM_LIB_DIR/bootstrap.ps1")"
base_key="$(digest "$windows_key" "@$VM_LIB_DIR/provision.ps1" "@$VM_LIB_DIR/set-display.ps1")"
if [ -n "$print_key" ]; then
    echo "$windows_key"
    exit 0
fi

# Nothing in the build needs the network, and without it Windows neither looks for
# updates during setup nor downloads them, which makes the build faster and repeatable.
export VM_NET_OPTS=",restrict=on"
boot_timeout=900
[ "$QEMU_ACCEL" = tcg ] && boot_timeout=7200

wait_for_file() { # wait_for_file <path on the VM> <timeout>: prints the file's content, or fails when the time is over or QEMU has exited
    local start content; start="$(date +%s)"
    while :; do
        content="$(vm_ssh "if (Test-Path '$1') { Get-Content '$1' }" 2>/dev/null | tr -d '\r' || true)"
        [ -n "$content" ] && { echo "$content"; return 0; }
        vm_running || { log "QEMU exited (see $RUN_DIR/qemu.log)"; return 1; }
        [ $(($(date +%s) - start)) -ge "$2" ] && return 1
        sleep 10
    done
}

diagnose() { # diagnose <what to call the picture of the screen>
    vm_diagnose "$VM_DIR/results/image-build/$TARGET-screen-$1.png"
}

# --- layer 1: Windows -----------------------------------------------------------------
install_windows() {
    local esd="$DL_DIR/$esd_name"
    if [ ! -f "$esd" ]; then
        fetch "$esd_url" "$esd"
        sha_check 1 "$esd_sha1" "$esd"
    fi

    # An emulated processor is slow at unpacking the image inside the VM, so there it is
    # stored unpacked; otherwise it is packed with the fast algorithm.
    local compression=XPRESS
    [ "$QEMU_ACCEL" = tcg ] && compression=none
    local setup_iso="$BUILD_DIR/setup.iso" setup_key
    setup_key="$(digest "$esd_sha1" "$compression")"
    if [ ! -f "$setup_iso" ] || [ "$(cat "$setup_iso.key" 2>/dev/null)" != "$setup_key" ]; then
        local media="$BUILD_DIR/media"
        rm -rf "$media" "$BUILD_DIR/install.wim" "$setup_iso" "$setup_iso.key"
        mkdir -p "$media"
        log "unpacking setup files"
        wimlib-imagex info "$esd" > "$BUILD_DIR/esd-info.txt"
        local pro_index
        pro_index="$(awk -F': *' '/^Index:/{i=$2} /^Edition ID: *Professional$/ && !found {found=i} END{print found}' "$BUILD_DIR/esd-info.txt")"
        [ -n "$pro_index" ] || die "no Professional edition in $esd"
        wimlib-imagex apply "$esd" 1 "$media" >/dev/null
        wimlib-imagex export "$esd" 2 "$media/sources/boot.wim" --compress=LZX >/dev/null
        wimlib-imagex export "$esd" 3 "$media/sources/boot.wim" --compress=LZX --boot >/dev/null
        log "exporting Windows Pro (image $pro_index)"
        wimlib-imagex export "$esd" "$pro_index" "$BUILD_DIR/install.wim" --compress="$compression" >/dev/null
        # ISO 9660 cannot hold a file of 4 GiB or more; Setup accepts a split image.
        wimlib-imagex split "$BUILD_DIR/install.wim" "$media/sources/install.swm" 3800 >/dev/null
        rm -f "$BUILD_DIR/install.wim"
        log "writing setup.iso"
        xorriso -as mkisofs -quiet -iso-level 3 -J -joliet-long -V WINSETUP \
            -e efi/microsoft/boot/efisys_noprompt.bin -no-emul-boot \
            -o "$setup_iso.part" "$media"
        mv "$setup_iso.part" "$setup_iso"
        echo "$setup_key" > "$setup_iso.key"
        rm -rf "$media"
    fi

    rm -f "$IMAGE_DIR"/windows.qcow2 "$IMAGE_DIR"/windows.qcow2.part "$IMAGE_DIR"/windows.vars.fd "$IMAGE_DIR"/windows.key "$IMAGE_DIR"/base.qcow2 "$IMAGE_DIR"/vars.fd "$IMAGE_DIR"/ready "$IMAGE_DIR"/live.* "$SSH_KEY" "$SSH_KEY.pub"
    ssh-keygen -q -t ed25519 -N '' -C gosing-e2e -f "$SSH_KEY"

    local unattend_dir="$BUILD_DIR/unattend"
    rm -rf "$unattend_dir"
    mkdir -p "$unattend_dir/provision"
    sed "s/processorArchitecture=\"arm64\"/processorArchitecture=\"$UNATTEND_ARCH\"/g" \
        "$VM_LIB_DIR/autounattend.xml" > "$unattend_dir/autounattend.xml"
    cp "$VM_LIB_DIR/bootstrap.ps1" "$unattend_dir/provision/"
    cp "$SSH_KEY.pub" "$unattend_dir/provision/authorized_keys"
    # The release is in the name, so that a download of an earlier one is not taken for it.
    local openssh_zip="$DL_DIR/OpenSSH-$OPENSSH_RELEASE-${OPENSSH_ASSET#OpenSSH-}"
    fetch "https://github.com/PowerShell/Win32-OpenSSH/releases/download/$OPENSSH_RELEASE/$OPENSSH_ASSET" "$openssh_zip"
    # Its SSH server is what the tests reach the VM by, with administrator rights.
    sha_check 256 "$OPENSSH_SHA256" "$openssh_zip"
    cp "$openssh_zip" "$unattend_dir/provision/OpenSSH.zip"

    if [ "$QEMU_ARCH" = aarch64 ]; then
        # Windows on ARM has no driver for any network card QEMU offers; Setup loads
        # whatever it finds in $WinPEDriver$ and keeps it for the installed system.
        local virtio_iso="$DL_DIR/virtio-win-0.1.302.iso"
        if [ ! -f "$virtio_iso" ]; then
            fetch "$VIRTIO_WIN_URL" "$virtio_iso"
            sha_check 256 "$VIRTIO_WIN_SHA256" "$virtio_iso"
        fi
        mkdir -p "$unattend_dir/\$WinPEDriver\$/NetKVM"
        xorriso -osirrox on -indev "$virtio_iso" \
            -extract /NetKVM/w11/ARM64 "$unattend_dir/\$WinPEDriver\$/NetKVM" >/dev/null 2>&1
        chmod -R u+w "$unattend_dir"
        [ -f "$unattend_dir/\$WinPEDriver\$/NetKVM/netkvm.inf" ] || die "could not extract the NetKVM driver"
    fi

    local unattend_iso="$BUILD_DIR/unattend.iso"
    rm -f "$unattend_iso"
    xorriso -as mkisofs -quiet -iso-level 3 -J -joliet-long -V UNATTEND -o "$unattend_iso" "$unattend_dir"

    local cdroms
    if [ "$QEMU_ARCH" = aarch64 ]; then
        cdroms=(
            -drive "if=none,id=cd0,media=cdrom,format=raw,readonly=on,file=$setup_iso"
            -device usb-storage,drive=cd0,bus=xhci.0,bootindex=1
            -drive "if=none,id=cd1,media=cdrom,format=raw,readonly=on,file=$unattend_iso"
            -device usb-storage,drive=cd1,bus=xhci.0
        )
    else
        cdroms=(
            -drive "if=none,id=cd0,media=cdrom,format=raw,readonly=on,file=$setup_iso"
            -device ide-cd,drive=cd0,bus=ide.0,bootindex=1
            -drive "if=none,id=cd1,media=cdrom,format=raw,readonly=on,file=$unattend_iso"
            -device ide-cd,drive=cd1,bus=ide.1
        )
    fi

    local install_timeout="${GOSING_VM_INSTALL_TIMEOUT:-2400}"
    [ "$QEMU_ACCEL" = tcg ] && install_timeout="${GOSING_VM_INSTALL_TIMEOUT:-28800}"

    # Setup can use more processors than a test run needs, and a build that is
    # repeated after a host crash anyway does not have to wait for the disk.
    local cpus; cpus="$(host_cpus)"
    cpus=$((cpus / 2)); [ "$cpus" -lt 4 ] && cpus=4; [ "$cpus" -gt 8 ] && cpus=8
    local start status attempt
    # Some of what hangs an installation passes, and a second try costs less than a failed run.
    for attempt in 1 2; do
        rm -f "$IMAGE_DIR/windows.qcow2"
        qemu-img create -q -f qcow2 "$IMAGE_DIR/windows.qcow2" "$DISK_SIZE"
        vm_new_vars "$IMAGE_DIR/windows.vars.fd"
        start="$(date +%s)"
        VM_CPUS="${GOSING_VM_BUILD_CPUS:-$cpus}" VM_DRIVE_OPTS=",cache=unsafe" \
            vm_start "$IMAGE_DIR/windows.qcow2" "$IMAGE_DIR/windows.vars.fd" "${cdroms[@]}"
        log "installing Windows; to watch: e2e/vm/vm.sh $TARGET screenshot <file.png>"
        if status="$(wait_for_file 'C:\provision\bootstrap.txt' "$install_timeout")"; then
            break
        fi
        log "Windows is not installed after $(( ($(date +%s) - start) / 60 )) min"
        diagnose "attempt-$attempt"
        vm_kill
        [ "$attempt" = 1 ] || die "the installation did not finish, twice"
        log "installing once more"
    done
    vm_scp_from 'C:/provision/bootstrap.log' "$BUILD_DIR/bootstrap.log" || true
    [ "$status" = ok ] || die "the first logon reported: $status (log: $BUILD_DIR/bootstrap.log)"
    log "Windows installed in $(( ($(date +%s) - start) / 60 )) min"

    # Setup leaves many blocks behind that hold nothing any more; Windows names them,
    # and the copy keeps only the others, which makes the layer cheap to store and to cache.
    vm_ssh 'Optimize-Volume -DriveLetter C -ReTrim -ErrorAction SilentlyContinue' >/dev/null 2>&1 || true
    vm_stop 300
    qemu-img convert -O qcow2 "$IMAGE_DIR/windows.qcow2" "$IMAGE_DIR/windows.qcow2.part"
    mv "$IMAGE_DIR/windows.qcow2.part" "$IMAGE_DIR/windows.qcow2"
    echo "$windows_key" > "$IMAGE_DIR/windows.key"
    log "the Windows layer takes $(du -h "$IMAGE_DIR/windows.qcow2" | cut -f1)"
}

# --- layer 2: the test machine's settings ---------------------------------------------
provision() {
    rm -f "$IMAGE_DIR/base.qcow2" "$IMAGE_DIR/vars.fd" "$IMAGE_DIR/ready" "$IMAGE_DIR"/live.*
    # A relative name for the backing file keeps the image directory movable.
    (cd "$IMAGE_DIR" && qemu-img create -q -f qcow2 -F qcow2 -b windows.qcow2 base.qcow2)
    cp "$IMAGE_DIR/windows.vars.fd" "$IMAGE_DIR/vars.fd"

    local start; start="$(date +%s)"
    vm_start "$IMAGE_DIR/base.qcow2" "$IMAGE_DIR/vars.fd"
    vm_wait_ssh "$boot_timeout" || { diagnose settings-boot; die "Windows did not answer on SSH within ${boot_timeout}s"; }

    log "applying the test machine's settings"
    # A copy that an earlier build left behind can be read-only, and scp cannot replace such a file.
    vm_ssh 'New-Item -ItemType Directory -Force C:\provision | Out-Null
            Get-ChildItem C:\provision -File | Where-Object Name -in provision.ps1, set-display.ps1 | Remove-Item -Force'
    vm_scp_to "$VM_LIB_DIR/provision.ps1" "$VM_LIB_DIR/set-display.ps1" 'C:/provision/'
    vm_ssh 'powershell.exe -NoProfile -ExecutionPolicy Bypass -File C:\provision\provision.ps1' >&2 \
        || die "provisioning failed (see the output above)"

    # The larger screen exists only after a boot with the new boot-manager setting, and the
    # desktop takes it at the next logon; do both now so that every copy of the image has it.
    vm_ssh 'Remove-Item C:\provision\display.txt -ErrorAction SilentlyContinue; shutdown.exe /r /t 0 /f' >/dev/null 2>&1 || true
    sleep 20
    local display
    display="$(wait_for_file 'C:\provision\display.txt' "$boot_timeout")" \
        || { diagnose display-reboot; die "Windows did not come back from the reboot for the display mode (it had ${boot_timeout}s)"; }
    [ "$display" = ok ] || die "the display mode was not applied: $display"

    vm_stop 300
    echo "$base_key" > "$IMAGE_DIR/ready"
    log "settings applied in $(( ($(date +%s) - start) / 60 )) min"
}

# --- layer 3: the running machine -----------------------------------------------------
save_running() {
    rm -f "$IMAGE_DIR"/live.*
    (cd "$IMAGE_DIR" && qemu-img create -q -f qcow2 -F qcow2 -b base.qcow2 live.qcow2)
    cp "$IMAGE_DIR/vars.fd" "$IMAGE_DIR/live.vars.fd"

    local start; start="$(date +%s)"
    # Booted with the network a test run has, so that Windows is saved in the state it will be used in.
    VM_NET_OPTS="" vm_start "$IMAGE_DIR/live.qcow2" "$IMAGE_DIR/live.vars.fd"
    vm_wait_ssh "$boot_timeout" || { diagnose saved-machine-boot; die "Windows did not answer on SSH within ${boot_timeout}s"; }
    local settle=30
    [ "$QEMU_ACCEL" = tcg ] && settle=240
    log "letting the desktop settle for ${GOSING_VM_SETTLE:-$settle}s"
    sleep "${GOSING_VM_SETTLE:-$settle}"

    vm_qmp save-state "$IMAGE_DIR/live.state" || die "the running machine could not be saved (see $RUN_DIR/qemu.log)"
    vm_kill
    echo "$live_key" > "$IMAGE_DIR/live.key"
    log "running machine saved in $(( $(date +%s) - start )) s; its memory takes $(du -h "$IMAGE_DIR/live.state" | cut -f1)"
}

trap 'vm_kill' EXIT
if [ -z "$reinstall" ] && [ -f "$IMAGE_DIR/windows.qcow2" ] && [ -f "$SSH_KEY" ] \
    && [ "$(cat "$IMAGE_DIR/windows.key" 2>/dev/null)" = "$windows_key" ]; then
    log "the Windows layer is up to date"
else
    install_windows
    rm -f "$IMAGE_DIR/ready"
fi
if [ -n "$only_windows" ]; then
    trap - EXIT
    exit 0
fi
if [ -f "$IMAGE_DIR/base.qcow2" ] && [ "$(cat "$IMAGE_DIR/ready" 2>/dev/null)" = "$base_key" ]; then
    log "the settings layer is up to date"
else
    provision
fi
if [ "${GOSING_VM_LIVE:-1}" != 0 ]; then
    live_key="$(vm_live_key)"
    if vm_live_usable; then
        log "the saved running machine is up to date"
    else
        save_running
    fi
fi
trap - EXIT
log "image ready: $IMAGE_DIR/base.qcow2"
