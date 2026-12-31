# Sourced by the other scripts for the settings and helpers of the Windows test VMs;
# a "target" is one Windows flavour: win11-arm64, win10-x64 or win11-x64.

# A CDPATH from the environment could take cd to a directory of the same name elsewhere.
VM_LIB_DIR="$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
REPO_DIR="$(CDPATH='' cd -- "$VM_LIB_DIR/../.." && pwd)"
VM_DIR="${GOSING_VM_DIR:-$REPO_DIR/.vm}"

VM_USER=gosing
VM_PASSWORD=gosing

die() { echo "error: $*" >&2; exit 1; }
log() { echo "[vm] $*" >&2; }

# A background pipeline's ssh would otherwise outlive it, for as long as the VM is up.
kill_tree() { # kill_tree <pid>
    local children child
    children="$(pgrep -P "$1" 2>/dev/null || true)"
    # A shell says so when a command it waits for is killed, so each shell goes before what it runs, and is waited for in silence.
    kill "$1" 2>/dev/null || true
    wait "$1" 2>/dev/null || true
    for child in $children; do
        kill_tree "$child"
    done
}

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

host_cpu_model() {
    sysctl -n machdep.cpu.brand_string 2>/dev/null && return 0
    awk -F': ' '/^model name/ { print $2; exit }' /proc/cpuinfo 2>/dev/null || uname -m
}

sha_check() { # sha_check <1|256> <expected> <file>
    local actual
    if command -v shasum >/dev/null; then
        actual="$(shasum -a "$1" "$3" | cut -d' ' -f1)"
    else
        actual="$("sha${1}sum" "$3" | cut -d' ' -f1)"
    fi
    # A file that is kept would be taken as downloaded and fail every later run.
    [ "$actual" = "$2" ] || { rm -f "$3"; die "checksum mismatch for $3: got $actual, want $2; the file is deleted"; }
}

default_target() {
    case "$(uname -s)-$(uname -m)" in
        Darwin-arm64) echo win11-arm64 ;;
        *) echo win10-x64 ;;
    esac
}

# Sets the per-target variables, so call it before anything else.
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
    # A second machine of one target runs beside the first under a name and an SSH port of its own.
    [ -z "${GOSING_VM_INSTANCE:-}" ] || [ -n "${GOSING_VM_SSH_PORT:-}" ] \
        || die "GOSING_VM_INSTANCE needs GOSING_VM_SSH_PORT, because two VMs cannot share a port"
    VM_NAME="$TARGET${GOSING_VM_INSTANCE:+-$GOSING_VM_INSTANCE}"
    DL_DIR="$VM_DIR/dl"
    BUILD_DIR="$VM_DIR/build/$TARGET"
    IMAGE_DIR="$VM_DIR/images/$TARGET"
    RUN_DIR="$VM_DIR/run/$VM_NAME"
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

# Finds the UEFI code image and FW_VARS_TEMPLATE, which stays empty when the package ships no
# template for the variable store (Homebrew's QEMU, for x86): vm_new_vars then writes one.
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

# vm_ssh_within <seconds> <command> is for a question that must not wait on a VM that has stopped answering.
vm_ssh_within() {
    local limit="$1"
    shift
    # shellcheck disable=SC2046
    python3 -c 'import subprocess, sys
try:
    sys.exit(subprocess.run(sys.argv[2:], timeout=float(sys.argv[1])).returncode)
except subprocess.TimeoutExpired:
    sys.exit(124)' "$limit" ssh $(vm_ssh_opts) -p "$SSH_PORT" "$VM_USER@127.0.0.1" "$@"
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

# vm_wait_ssh [seconds]: false when the time is over or the VM is gone.
vm_wait_ssh() {
    local timeout="${1:-300}" start; start="$(date +%s)"
    while :; do
        if vm_ssh 'echo ssh-ok' 2>/dev/null | grep -q ssh-ok; then
            return 0
        fi
        vm_running || { log "the VM stopped while waiting for SSH"; return 1; }
        [ $(($(date +%s) - start)) -ge "$timeout" ] && return 1
        sleep 2
    done
}

# Sets the virtual machine's parts, apart from where its disk and its network end.
vm_hardware() {
    VM_ACCEL="$QEMU_ACCEL"
    # An x86 guest assumes stronger memory ordering than an ARM host gives; QEMU then
    # falls back to one emulation thread, which is too slow for Windows.
    [ "$QEMU_ACCEL" = tcg ] && VM_ACCEL="tcg,thread=multi,tb-size=2048"
    if [ "$QEMU_ARCH" = aarch64 ]; then
        VM_MACHINE=(-machine virt,highmem=on -cpu host)
        [ "$QEMU_ACCEL" = tcg ] && VM_MACHINE=(-machine virt -cpu max)
        VM_DEVICES=(-device ramfb)
        VM_NIC=virtio-net-pci
    else
        VM_MACHINE=(-machine q35 -cpu host)
        # On an AMD host QEMU before 10.1 shows the guest a capability bit that only Intel processors have, and Windows 11 stops with UNSUPPORTED PROCESSOR over it.
        grep -qsE '^vendor_id[[:space:]]*:[[:space:]]*(AuthenticAMD|HygonGenuine)' /proc/cpuinfo && VM_MACHINE=(-machine q35 -cpu host,arch-capabilities=off)
        [ "$QEMU_ACCEL" = tcg ] && VM_MACHINE=(-machine q35 -cpu Haswell-v4)
        VM_DEVICES=(-vga std)
        VM_NIC=e1000
    fi
    VM_DEVICES+=(-device qemu-xhci,id=xhci -device usb-kbd,bus=xhci.0 -device usb-tablet,bus=xhci.0)
}

# vm_live_key: a saved running machine can be continued only by the same QEMU, on
# the same processor, as the same virtual hardware; the key names all three.
vm_live_key() {
    vm_hardware
    local qemu; qemu="$("qemu-system-$QEMU_ARCH" --version)"
    digest "$(cat "$IMAGE_DIR/ready" 2>/dev/null)" "${qemu%%$'\n'*}" "$(host_cpu_model)" \
        "$VM_ACCEL" "${VM_MACHINE[*]}" "${VM_DEVICES[*]}" "$VM_NIC" "$VM_CPUS" "$VM_MEM"
}

vm_live_usable() {
    [ "${GOSING_VM_LIVE:-1}" != 0 ] && [ -f "$IMAGE_DIR/live.qcow2" ] && [ -f "$IMAGE_DIR/live.state" ] \
        && [ "$(cat "$IMAGE_DIR/live.key" 2>/dev/null)" = "$(vm_live_key)" ]
}

# vm_start <disk.qcow2> <vars.fd> [extra qemu args...]
# VM_NET_OPTS and VM_DRIVE_OPTS are appended to the network's and the disk's options.
vm_start() {
    local disk="$1" vars="$2"; shift 2
    vm_running && die "the VM $VM_NAME is already running (pid $(cat "$PID_FILE"))"
    vm_firmware
    vm_hardware
    mkdir -p "$RUN_DIR"
    rm -f "$QMP_SOCK" "$PID_FILE"
    : > "$RUN_DIR/qemu.log"

    local display=(-display none)
    [ -n "${GOSING_VM_GUI:-}" ] && display=(-display "${GOSING_VM_GUI_BACKEND:-cocoa}")

    log "starting $VM_NAME ($QEMU_ARCH, accel $QEMU_ACCEL, ssh port $SSH_PORT)"
    # QEMU's own -daemonize forks, and on macOS the forked copy crashes when its state is
    # saved; a session of its own lets QEMU outlive this script and a Ctrl+C all the same.
    python3 -c 'import os, sys
try:
    os.setsid()
except OSError:
    pass
os.execvp(sys.argv[1], sys.argv[1:])' \
        "qemu-system-$QEMU_ARCH" \
        -name "gosing-$VM_NAME" \
        "${VM_MACHINE[@]}" -accel "$VM_ACCEL" -smp "$VM_CPUS" -m "$VM_MEM" \
        -drive "if=pflash,format=raw,readonly=on,file=$FW_CODE" \
        -drive "if=pflash,format=raw,file=$vars" \
        -drive "if=none,id=hd0,format=qcow2,file=$disk,discard=unmap,detect-zeroes=unmap${VM_DRIVE_OPTS:-}" \
        -device nvme,drive=hd0,serial=gosing-hd0,bootindex=0 \
        "${VM_DEVICES[@]}" \
        -netdev "user,id=n0,hostfwd=tcp:127.0.0.1:$SSH_PORT-:22${VM_NET_OPTS:-}" \
        -device "$VM_NIC,netdev=n0" \
        -rtc base=utc,clock=host \
        -qmp "unix:$QMP_SOCK,server=on,wait=off" \
        -monitor none -serial none \
        "${display[@]}" \
        -pidfile "$PID_FILE" \
        "$@" </dev/null >>"$RUN_DIR/qemu.log" 2>&1 &
    local qemu=$! waited=0
    until [ -S "$QMP_SOCK" ] && [ -s "$PID_FILE" ]; do
        kill -0 "$qemu" 2>/dev/null || die "QEMU did not start: $(tail -n 3 "$RUN_DIR/qemu.log")"
        waited=$((waited + 1))
        [ "$waited" -lt 300 ] || die "QEMU did not open its control socket"
        sleep 0.1
    done
}

# vm_resume <disk.qcow2> <vars.fd>: continue the saved running machine on a copy of its disk.
vm_resume() {
    vm_start "$1" "$2" -incoming "file:$IMAGE_DIR/live.state"
    local wait=90
    [ "$QEMU_ACCEL" = tcg ] && wait=600
    if vm_qmp resume && vm_wait_ssh "$wait"; then
        # The machine's clock stopped when it was saved.
        vm_ssh "Set-Date -Date (Get-Date '$(date -u +%Y-%m-%dT%H:%M:%SZ)') | Out-Null" || true
        return 0
    fi
    vm_kill
    return 1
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

vm_last_words() {
    [ -s "$RUN_DIR/qemu.log" ] || return 0
    log "the end of what QEMU wrote:"
    # QEMU repeats some lines thousands of times on end.
    uniq "$RUN_DIR/qemu.log" | tail -n 4 >&2
}

# A Windows that does not come up or stops answering cannot be asked why, so the log gets what QEMU and the screen say.
vm_diagnose() { # vm_diagnose <file.png>
    mkdir -p "$(dirname "$1")"
    # QEMU writes the picture, and a path that is not absolute would start at the folder that QEMU was started in.
    local qemu banner picture; picture="$(CDPATH='' cd -- "$(dirname -- "$1")" && pwd)/${1##*/}"
    qemu="$("qemu-system-$QEMU_ARCH" --version)"
    log "this host: $(host_cpu_model), $(uname -sr), ${qemu%%$'\n'*}, $(df -h "$VM_DIR" | awk 'NR == 2 { print $4 }') free for the VM's files"
    log "QEMU says of the machine: $(vm_qmp status 2>&1 | tail -n 1 || true)"
    banner="$( (exec 3<>"/dev/tcp/127.0.0.1/$SSH_PORT" && read -r -t 5 line <&3 && printf '%s' "${line%$'\r'}") 2>/dev/null || true)"
    log "its SSH port answers with: ${banner:-nothing}"
    vm_last_words
    if ! vm_qmp screendump "$picture" >/dev/null 2>&1; then
        log "the VM gave no picture of its screen"
        return 0
    fi
    log "the VM's screen is kept as $picture; it reads:"
    if command -v tesseract >/dev/null; then
        tesseract "$picture" - 2>/dev/null | grep -v '^[[:space:]]*$' | head -12 >&2 || true
    else
        log "(tesseract is not installed, so its words are not here)"
    fi
}

vm_kill() {
    vm_running || return 0
    local pid; pid="$(cat "$PID_FILE")"
    vm_qmp quit >/dev/null 2>&1 || kill "$pid" 2>/dev/null || true
    sleep 1
    kill -9 "$pid" 2>/dev/null || true
    # A QEMU that is not gone yet still holds the lock on its disk image and its ports.
    local i=0
    while kill -0 "$pid" 2>/dev/null && [ "$i" -lt 50 ]; do
        i=$((i + 1))
        sleep 0.2
    done
    rm -f "$PID_FILE" "$QMP_SOCK"
}
