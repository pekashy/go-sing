#!/usr/bin/env bash
# Builds the base disk image of a Windows test VM, unattended:
#   Microsoft's catalog -> ESD download -> setup ISO -> installation -> provisioning.
# Run once per target; test runs then boot throwaway copies of the result.
#
# usage: build-image.sh [win11-arm64|win10-x64|win11-x64]
set -euo pipefail
. "$(dirname "$0")/lib.sh"
vm_target "${1:-}"

OPENSSH_RELEASE=10.4.0.0p1-Preview
VIRTIO_WIN_URL=https://fedorapeople.org/groups/virt/virtio-win/direct-downloads/archive-virtio/virtio-win-0.1.302-1/virtio-win-0.1.302.iso
VIRTIO_WIN_SHA256=303f7ae40dad495d6ae474fdc571df58958a4dbc5c37a522d80f9a203867949d
DISK_SIZE=64G
INSTALL_TIMEOUT="${GOSING_VM_INSTALL_TIMEOUT:-}"

for tool in "qemu-system-$QEMU_ARCH" qemu-img wimlib-imagex xorriso python3 curl ssh ssh-keygen; do
    command -v "$tool" >/dev/null || die "missing tool: $tool"
done

mkdir -p "$DL_DIR" "$BUILD_DIR" "$IMAGE_DIR" "$KEY_DIR"

extract_cab() { # extract_cab <cab> <dir>
    mkdir -p "$2"
    if command -v bsdtar >/dev/null; then bsdtar -xf "$1" -C "$2"
    elif command -v cabextract >/dev/null; then cabextract -q -d "$2" "$1"
    else tar -xf "$1" -C "$2"
    fi
}

# --- 1. Windows image from Microsoft's own catalog -------------------------------
catalog_dir="$BUILD_DIR/catalog"
if [ ! -f "$catalog_dir/products.xml" ]; then
    curl -fsSL -o "$BUILD_DIR/products.cab" "$WIN_CATALOG"
    extract_cab "$BUILD_DIR/products.cab" "$catalog_dir"
fi
catalog_entry="$(python3 "$VM_LIB_DIR/catalog.py" "$catalog_dir/products.xml" "$WIN_ARCH")" \
    || die "no $WIN_ARCH en-us Professional image in the catalog"
# shellcheck disable=SC2086
set -- $catalog_entry
esd_name="$1"; esd_sha1="$2"; esd_url="$3"
esd="$DL_DIR/$esd_name"
if [ ! -f "$esd" ]; then
    fetch "$esd_url" "$esd"
    sha_check 1 "$esd_sha1" "$esd"
fi

# --- 2. Setup ISO -----------------------------------------------------------------
setup_iso="$BUILD_DIR/setup.iso"
if [ ! -f "$setup_iso" ]; then
    media="$BUILD_DIR/media"
    rm -rf "$media" "$BUILD_DIR/install.wim"
    mkdir -p "$media"
    log "unpacking setup files"
    pro_index="$(wimlib-imagex info "$esd" | awk -F': *' '/^Index:/{i=$2} /^Edition ID: *Professional$/{print i; exit}')"
    [ -n "$pro_index" ] || die "no Professional edition in $esd"
    wimlib-imagex apply "$esd" 1 "$media" >/dev/null
    wimlib-imagex export "$esd" 2 "$media/sources/boot.wim" --compress=LZX >/dev/null
    wimlib-imagex export "$esd" 3 "$media/sources/boot.wim" --compress=LZX --boot >/dev/null
    log "exporting Windows Pro (image $pro_index), this takes a few minutes"
    wimlib-imagex export "$esd" "$pro_index" "$BUILD_DIR/install.wim" --compress=LZX >/dev/null
    # ISO 9660 cannot hold a file of 4 GiB or more; Setup accepts a split image.
    wimlib-imagex split "$BUILD_DIR/install.wim" "$media/sources/install.swm" 3800 >/dev/null
    rm -f "$BUILD_DIR/install.wim"
    log "writing setup.iso"
    xorriso -as mkisofs -quiet -iso-level 3 -J -joliet-long -V WINSETUP \
        -e efi/microsoft/boot/efisys_noprompt.bin -no-emul-boot \
        -o "$setup_iso.part" "$media"
    mv "$setup_iso.part" "$setup_iso"
    rm -rf "$media"
fi

# --- 3. Answer file, provisioning script, drivers ----------------------------------
[ -f "$SSH_KEY" ] || ssh-keygen -q -t ed25519 -N '' -C gosing-e2e -f "$SSH_KEY"

unattend_dir="$BUILD_DIR/unattend"
rm -rf "$unattend_dir"
mkdir -p "$unattend_dir/provision"
sed "s/processorArchitecture=\"arm64\"/processorArchitecture=\"$UNATTEND_ARCH\"/g" \
    "$VM_LIB_DIR/autounattend.xml" > "$unattend_dir/autounattend.xml"
cp "$VM_LIB_DIR/provision.ps1" "$VM_LIB_DIR/set-display.ps1" "$unattend_dir/provision/"
cp "$SSH_KEY.pub" "$unattend_dir/provision/authorized_keys"
fetch "https://github.com/PowerShell/Win32-OpenSSH/releases/download/$OPENSSH_RELEASE/$OPENSSH_ASSET" "$DL_DIR/$OPENSSH_ASSET"
cp "$DL_DIR/$OPENSSH_ASSET" "$unattend_dir/provision/OpenSSH.zip"

if [ "$QEMU_ARCH" = aarch64 ]; then
    # Windows on ARM has no driver for any network card QEMU offers; Setup loads
    # whatever it finds in $WinPEDriver$ and keeps it for the installed system.
    virtio_iso="$DL_DIR/virtio-win-0.1.302.iso"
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

unattend_iso="$BUILD_DIR/unattend.iso"
rm -f "$unattend_iso"
xorriso -as mkisofs -quiet -iso-level 3 -J -joliet-long -V UNATTEND -o "$unattend_iso" "$unattend_dir"

# --- 4. Install ---------------------------------------------------------------------
rm -f "$IMAGE_DIR/base.qcow2" "$IMAGE_DIR/vars.fd" "$IMAGE_DIR/ready"
qemu-img create -q -f qcow2 "$IMAGE_DIR/base.qcow2" "$DISK_SIZE"
vm_new_vars "$IMAGE_DIR/vars.fd"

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

if [ -z "$INSTALL_TIMEOUT" ]; then
    INSTALL_TIMEOUT=3600
    [ "$QEMU_ACCEL" = tcg ] && INSTALL_TIMEOUT=28800
fi

trap 'vm_kill' EXIT
vm_start "$IMAGE_DIR/base.qcow2" "$IMAGE_DIR/vars.fd" "${cdroms[@]}"
log "installing Windows; screenshots: $0 is quiet, use vm.sh $TARGET screenshot"

start="$(date +%s)"
until vm_ssh 'if (Test-Path C:\provision\done.txt) { Get-Content C:\provision\done.txt }' 2>/dev/null | grep -q .; do
    vm_running || die "QEMU exited during the installation (see $RUN_DIR/qemu.log)"
    elapsed=$(($(date +%s) - start))
    [ "$elapsed" -ge "$INSTALL_TIMEOUT" ] && die "installation did not finish in ${INSTALL_TIMEOUT}s"
    sleep 15
done

status="$(vm_ssh 'Get-Content C:\provision\done.txt' | tr -d '\r')"
vm_scp_from 'C:/provision/provision.log' "$BUILD_DIR/provision.log" || true
[ "$status" = ok ] || die "provisioning reported: $status (log: $BUILD_DIR/provision.log)"

# The larger screen exists only after a boot with the new boot-manager setting, and the
# desktop takes it at the next logon; do both now so that every copy of the image has it.
log "installation finished in $(( ($(date +%s) - start) / 60 )) min, rebooting once for the display mode"
vm_ssh 'Remove-Item C:\provision\display.txt -ErrorAction SilentlyContinue; shutdown.exe /r /t 0 /f' >/dev/null 2>&1 || true
sleep 20
reboot_start="$(date +%s)"
reboot_timeout=900
[ "$QEMU_ACCEL" = tcg ] && reboot_timeout=7200
display=""
until [ "$display" = ok ]; do
    vm_running || die "QEMU exited during the reboot (see $RUN_DIR/qemu.log)"
    [ $(($(date +%s) - reboot_start)) -ge "$reboot_timeout" ] && die "the display mode was not applied: ${display:-no answer}"
    sleep 10
    display="$(vm_ssh 'if (Test-Path C:\provision\display.txt) { Get-Content C:\provision\display.txt }' 2>/dev/null | tr -d '\r' || true)"
done

log "shutting down"
vm_stop 180
trap - EXIT
date -u +%Y-%m-%dT%H:%M:%SZ > "$IMAGE_DIR/ready"
log "base image ready: $IMAGE_DIR/base.qcow2"
