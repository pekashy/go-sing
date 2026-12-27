# Shared settings and helpers for the Windows test VMs. Sourced, not executed.
#
# A "target" is one Windows flavour: win11-arm64, win10-x64 or win11-x64.
# Everything large (downloads, disk images) lives under $VM_DIR, outside git.

VM_LIB_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_DIR="$(cd "$VM_LIB_DIR/../.." && pwd)"
VM_DIR="${GOSING_VM_DIR:-$REPO_DIR/.vm}"

VM_USER=gosing
VM_PASSWORD=gosing

die() { echo "error: $*" >&2; exit 1; }
log() { echo "[vm] $*" >&2; }

# A script that stops on a failed command says which one it was.
set -E
trap 'status=$?; echo "error: ${BASH_SOURCE[0]##*/} line $LINENO: \"$BASH_COMMAND\" failed with status $status" >&2' ERR

fetch() { # fetch <url> <file>
    [ -f "$2" ] && return 0
    log "downloading $(basename "$2")"
    mkdir -p "$(dirname "$2")"
    curl -fL --retry 8 --retry-delay 5 -sS -o "$2.part" "$1"
    mv "$2.part" "$2"
}

# digest <string|@file>...: one hash over the strings and the contents of the files.
digest() {
    local item
    for item in "$@"; do
        case "$item" in
            @*) cat "${item#@}" ;;
            *) printf '%s\n' "$item" ;;
        esac
    done | if command -v sha256sum >/dev/null; then sha256sum; else shasum -a 256; fi | cut -d' ' -f1
}

host_cpus() {
    getconf _NPROCESSORS_ONLN 2>/dev/null || sysctl -n hw.ncpu 2>/dev/null || echo 4
}

sha_check() { # sha_check <1|256> <expected> <file>
    local actual
    if command -v shasum >/dev/null; then
        actual="$(shasum -a "$1" "$3" | cut -d' ' -f1)"
    else
        actual="$("sha${1}sum" "$3" | cut -d' ' -f1)"
    fi
    [ "$actual" = "$2" ] || die "checksum mismatch for $3: got $actual, want $2"
}

default_target() {
    case "$(uname -s)-$(uname -m)" in
        Darwin-arm64) echo win11-arm64 ;;
        *) echo win10-x64 ;;
    esac
}

# Sets the per-target variables. Call before anything else.
vm_target() {
    TARGET="${1:-${GOSING_VM_TARGET:-$(default_target)}}"
    case "$TARGET" in
        win11-arm64)
            WIN_CATALOG='https://go.microsoft.com/fwlink/?LinkId=2156292'
            WIN_ARCH=ARM64; UNATTEND_ARCH=arm64; QEMU_ARCH=aarch64
            OPENSSH_ASSET=OpenSSH-ARM64.zip; SSH_PORT_DEFAULT=2222 ;;
        win11-x64)
            WIN_CATALOG='https://go.microsoft.com/fwlink/?LinkId=2156292'
            WIN_ARCH=x64; UNATTEND_ARCH=amd64; QEMU_ARCH=x86_64
            OPENSSH_ASSET=OpenSSH-Win64.zip; SSH_PORT_DEFAULT=2224 ;;
        win10-x64)
            WIN_CATALOG='https://go.microsoft.com/fwlink/?LinkId=841361'
            WIN_ARCH=x64; UNATTEND_ARCH=amd64; QEMU_ARCH=x86_64
            OPENSSH_ASSET=OpenSSH-Win64.zip; SSH_PORT_DEFAULT=2223 ;;
        *) die "unknown target '$TARGET' (want win11-arm64, win10-x64 or win11-x64)" ;;
    esac

    SSH_PORT="${GOSING_VM_SSH_PORT:-$SSH_PORT_DEFAULT}"
    DL_DIR="$VM_DIR/dl"
    BUILD_DIR="$VM_DIR/build/$TARGET"
    IMAGE_DIR="$VM_DIR/images/$TARGET"
    RUN_DIR="$VM_DIR/run/$TARGET"
    # The key lies with the image that trusts it, so that the two are cached and moved together.
    SSH_KEY="$IMAGE_DIR/id_ed25519"
    QMP_SOCK="$RUN_DIR/qmp.sock"
    PID_FILE="$RUN_DIR/qemu.pid"

    VM_CPUS="${GOSING_VM_CPUS:-4}"
    VM_MEM="${GOSING_VM_MEM:-6G}"
    vm_pick_accel
}

# Hardware virtualisation needs a guest of the host's own architecture.
vm_pick_accel() {
    local host_arch; host_arch="$(uname -m)"
    [ "$host_arch" = arm64 ] && host_arch=aarch64
    QEMU_ACCEL=tcg
    if [ "$host_arch" = "$QEMU_ARCH" ]; then
        case "$(uname -s)" in
            Darwin) QEMU_ACCEL=hvf ;;
            Linux) [ -w /dev/kvm ] && QEMU_ACCEL=kvm ;;
        esac
    fi
    QEMU_ACCEL="${GOSING_VM_ACCEL:-$QEMU_ACCEL}"
}

# Finds the UEFI code image and a template for the variable store.
# FW_VARS_TEMPLATE is empty when the package ships none (Homebrew's QEMU, for x86); vm_new_vars then writes one.
vm_firmware() {
    local pair candidates code vars prefix
    candidates=""
    for prefix in /opt/homebrew/share/qemu /usr/local/share/qemu /usr/share/qemu; do
        if [ "$QEMU_ARCH" = aarch64 ]; then
            candidates="$candidates
$prefix/edk2-aarch64-code.fd:$prefix/edk2-aarch64-vars.fd
$prefix/edk2-aarch64-code.fd:$prefix/edk2-arm-vars.fd"
        else
            candidates="$candidates
$prefix/edk2-x86_64-code.fd:$prefix/edk2-i386-vars.fd
$prefix/edk2-x86_64-code.fd:"
        fi
    done
    if [ "$QEMU_ARCH" = aarch64 ]; then
        candidates="/usr/share/AAVMF/AAVMF_CODE.fd:/usr/share/AAVMF/AAVMF_VARS.fd$candidates"
    else
        candidates="/usr/share/OVMF/OVMF_CODE_4M.fd:/usr/share/OVMF/OVMF_VARS_4M.fd
/usr/share/OVMF/OVMF_CODE.fd:/usr/share/OVMF/OVMF_VARS.fd$candidates"
    fi
    for pair in $candidates; do
        code="${pair%%:*}"; vars="${pair##*:}"
        [ -f "$code" ] || continue
        if [ -z "$vars" ] || [ -f "$vars" ]; then
            FW_CODE="$code"; FW_VARS_TEMPLATE="$vars"
            return 0
        fi
    done
    die "no UEFI firmware found for $QEMU_ARCH"
}

# vm_new_vars <file>: a fresh UEFI variable store for a new VM.
vm_new_vars() {
    vm_firmware
    if [ -n "$FW_VARS_TEMPLATE" ]; then
        cp "$FW_VARS_TEMPLATE" "$1"
    else
        python3 "$VM_LIB_DIR/ovmf-vars.py" "$1"
    fi
    chmod u+w "$1"
}

vm_ssh_opts() {
    echo "-F /dev/null -i $SSH_KEY -o IdentitiesOnly=yes -o StrictHostKeyChecking=no \
-o UserKnownHostsFile=/dev/null -o LogLevel=ERROR -o ConnectTimeout=10 \
-o ServerAliveInterval=15 -o ServerAliveCountMax=8"
}

vm_ssh() {
    # shellcheck disable=SC2046
    ssh $(vm_ssh_opts) -p "$SSH_PORT" "$VM_USER@127.0.0.1" "$@"
}

vm_scp_to() {
    local dest="${*: -1}"
    local count=$(($# - 1))
    # shellcheck disable=SC2046
    scp $(vm_ssh_opts) -P "$SSH_PORT" -r "${@:1:$count}" "$VM_USER@127.0.0.1:$dest"
}

vm_scp_from() {
    # shellcheck disable=SC2046
    scp $(vm_ssh_opts) -P "$SSH_PORT" -r "$VM_USER@127.0.0.1:$1" "$2"
}

vm_running() {
    [ -f "$PID_FILE" ] && kill -0 "$(cat "$PID_FILE")" 2>/dev/null
}

vm_qmp() {
    python3 "$VM_LIB_DIR/qmp.py" "$QMP_SOCK" "$@"
}

vm_wait_ssh() {
    local timeout="${1:-300}" start; start="$(date +%s)"
    while :; do
        if vm_ssh 'echo ssh-ok' 2>/dev/null | grep -q ssh-ok; then
            return 0
        fi
        vm_running || die "the VM stopped while waiting for SSH"
        [ $(($(date +%s) - start)) -ge "$timeout" ] && return 1
        sleep 5
    done
}

# vm_start <disk.qcow2> <vars.fd> [extra qemu args...]
# VM_NET_OPTS and VM_DRIVE_OPTS are appended to the network's and the disk's options.
vm_start() {
    local disk="$1" vars="$2"; shift 2
    vm_running && die "a VM for $TARGET is already running (pid $(cat "$PID_FILE"))"
    vm_firmware
    mkdir -p "$RUN_DIR"
    rm -f "$QMP_SOCK" "$PID_FILE"

    local display=(-display none)
    [ -n "${GOSING_VM_GUI:-}" ] && display=(-display "${GOSING_VM_GUI_BACKEND:-cocoa}")

    local accel="$QEMU_ACCEL"
    # An x86 guest assumes stronger memory ordering than an ARM host gives; QEMU then
    # falls back to one emulation thread, which is too slow for Windows.
    [ "$accel" = tcg ] && accel="tcg,thread=multi,tb-size=2048"

    local machine=() devices=()
    if [ "$QEMU_ARCH" = aarch64 ]; then
        machine=(-machine virt,highmem=on -cpu host)
        [ "$QEMU_ACCEL" = tcg ] && machine=(-machine virt -cpu max)
        devices=(
            -device ramfb
            -device qemu-xhci,id=xhci
            -device usb-kbd,bus=xhci.0 -device usb-tablet,bus=xhci.0
            -netdev "user,id=n0,hostfwd=tcp:127.0.0.1:$SSH_PORT-:22${VM_NET_OPTS:-}"
            -device virtio-net-pci,netdev=n0
        )
    else
        machine=(-machine q35 -cpu host)
        [ "$QEMU_ACCEL" = tcg ] && machine=(-machine q35 -cpu Haswell-v4)
        devices=(
            -vga std
            -device qemu-xhci,id=xhci
            -device usb-kbd,bus=xhci.0 -device usb-tablet,bus=xhci.0
            -netdev "user,id=n0,hostfwd=tcp:127.0.0.1:$SSH_PORT-:22${VM_NET_OPTS:-}"
            -device e1000,netdev=n0
        )
    fi

    log "starting $TARGET ($QEMU_ARCH, accel $QEMU_ACCEL, ssh port $SSH_PORT)"
    "qemu-system-$QEMU_ARCH" \
        -name "gosing-$TARGET" \
        "${machine[@]}" -accel "$accel" -smp "$VM_CPUS" -m "$VM_MEM" \
        -drive "if=pflash,format=raw,readonly=on,file=$FW_CODE" \
        -drive "if=pflash,format=raw,file=$vars" \
        -drive "if=none,id=hd0,format=qcow2,file=$disk,discard=unmap,detect-zeroes=unmap${VM_DRIVE_OPTS:-}" \
        -device nvme,drive=hd0,serial=gosing-hd0,bootindex=0 \
        "${devices[@]}" \
        -rtc base=utc,clock=host \
        -qmp "unix:$QMP_SOCK,server=on,wait=off" \
        -monitor none -serial none \
        "${display[@]}" \
        -pidfile "$PID_FILE" \
        -D "$RUN_DIR/qemu.log" \
        "$@" \
        -daemonize
}

# vm_stop: ask Windows to shut down, then make sure QEMU is gone.
vm_stop() {
    vm_running || return 0
    local pid; pid="$(cat "$PID_FILE")"
    vm_ssh 'shutdown.exe /s /t 0 /f' >/dev/null 2>&1 || vm_qmp powerdown >/dev/null 2>&1 || true
    local i=0
    while kill -0 "$pid" 2>/dev/null; do
        i=$((i + 1))
        if [ "$i" -ge "${1:-90}" ]; then
            log "the VM did not shut down, killing it"
            vm_qmp quit >/dev/null 2>&1 || kill "$pid" 2>/dev/null || true
            sleep 2
            break
        fi
        sleep 1
    done
    rm -f "$PID_FILE" "$QMP_SOCK"
}

vm_kill() {
    vm_running || return 0
    local pid; pid="$(cat "$PID_FILE")"
    vm_qmp quit >/dev/null 2>&1 || kill "$pid" 2>/dev/null || true
    sleep 1
    kill -9 "$pid" 2>/dev/null || true
    rm -f "$PID_FILE" "$QMP_SOCK"
}
