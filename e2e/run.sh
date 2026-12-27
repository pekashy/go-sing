#!/usr/bin/env bash
# Builds go-sing and its end-to-end tests, and runs the tests in a Windows VM.
#
# usage: e2e/run.sh [target] [flags for the test program]
#   e2e/run.sh                                   all tests on this machine's default VM
#   e2e/run.sh win10-x64 -test.run 'TestTunnel'  some tests on Windows 10
#
# GOSING_VM_REUSE=1     use the VM that is already running, and leave it running
# GOSING_VM_INSTANCE=n  with GOSING_VM_SSH_PORT: a second VM of the target, for a run beside another
# GOSING_E2E_SCALE=n    multiply the tests' timeouts (emulated VMs are slow)
# GOSING_E2E_RESULTS=d  where to put the log and the screenshots
# GOSING_E2E_APP=f      test this go-sing.exe and not a build of the working tree
set -euo pipefail
. "$(dirname "$0")/vm/lib.sh"

target=""
case "${1:-}" in win*) target="$1"; shift ;; esac
vm_target "$target"

MESA_VERSION=26.3.3
MESA_SHA256=13e1eac06eae95235d9fc539479e76249aae620073db2a9f3724c25a4d92f48c
SINGBOX_VERSION=1.12.0-rc.4
SINGBOX_SHA256=db397551845fdaf901e10dbcc25a5fabebd2a22a0f7fb49db0e6c9d96cd4a51f

results="${GOSING_E2E_RESULTS:-$VM_DIR/results/$VM_NAME/$(date +%Y%m%d-%H%M%S)}"
stage="$VM_DIR/stage/$VM_NAME"
rm -rf "$stage"
mkdir -p "$results" "$stage" "$DL_DIR"

# --- build ----------------------------------------------------------------------------
log "building go-sing.exe, fakebox.exe and the test program"
command -v x86_64-w64-mingw32-gcc >/dev/null || die "missing the mingw-w64 C compiler (x86_64-w64-mingw32-gcc)"
test_arch=amd64
[ "$QEMU_ARCH" = aarch64 ] && test_arch=arm64
(
    cd "$REPO_DIR"
    if [ -n "${GOSING_E2E_APP:-}" ]; then
        cp "$GOSING_E2E_APP" "$stage/go-sing.exe"
    else
        # go-sing is built for x64 only, as released; Windows on ARM runs it emulated.
        CGO_ENABLED=1 GOOS=windows GOARCH=amd64 CC=x86_64-w64-mingw32-gcc \
            go build -ldflags '-H=windowsgui' -o "$stage/go-sing.exe" .
    fi
    CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o "$stage/fakebox.exe" ./e2e/fakebox
    CGO_ENABLED=0 GOOS=windows GOARCH="$test_arch" go test -c -ldflags '-H=windowsgui' -o "$stage/e2e.test.exe" ./e2e/tests
)

# --- what go-sing needs on a machine without a graphics card, and a real sing-box ---
mesa="$DL_DIR/mesa3d-$MESA_VERSION-release-msvc.7z"
if [ ! -f "$mesa" ]; then
    fetch "https://github.com/pal1000/mesa-dist-win/releases/download/$MESA_VERSION/mesa3d-$MESA_VERSION-release-msvc.7z" "$mesa"
    sha_check 256 "$MESA_SHA256" "$mesa"
fi
if command -v bsdtar >/dev/null; then
    bsdtar -xf "$mesa" -C "$stage" x64/opengl32.dll x64/libgallium_wgl.dll
else
    7z x -y -o"$stage" "$mesa" x64/opengl32.dll x64/libgallium_wgl.dll >/dev/null
fi
mv "$stage/x64/opengl32.dll" "$stage/x64/libgallium_wgl.dll" "$stage/"
rmdir "$stage/x64"

singbox="$DL_DIR/sing-box-$SINGBOX_VERSION-windows-amd64.zip"
if [ ! -f "$singbox" ]; then
    fetch "https://github.com/SagerNet/sing-box/releases/download/v$SINGBOX_VERSION/sing-box-$SINGBOX_VERSION-windows-amd64.zip" "$singbox"
    sha_check 256 "$SINGBOX_SHA256" "$singbox"
fi
cp "$singbox" "$stage/"

# --- the VM -----------------------------------------------------------------------------
started_vm=""
if [ -n "${GOSING_VM_REUSE:-}" ] && vm_running; then
    log "using the running VM"
else
    "$VM_LIB_DIR/vm.sh" "$TARGET" up
    started_vm=1
fi

agent_pid=""
tail_pid=""
cleanup() {
    [ -n "$tail_pid" ] && kill "$tail_pid" 2>/dev/null || true
    [ -n "$agent_pid" ] && kill "$agent_pid" 2>/dev/null || true
    if [ -n "$started_vm" ] && [ -z "${GOSING_VM_REUSE:-}" ]; then
        "$VM_LIB_DIR/vm.sh" "$TARGET" down || true
    fi
}
trap cleanup EXIT

agent_port="${GOSING_E2E_AGENT_PORT:-$((SSH_PORT + 1000))}"
python3 "$VM_LIB_DIR/hostagent.py" "$QMP_SOCK" "$agent_port" "$results/screens" &
agent_pid=$!

scale="${GOSING_E2E_SCALE:-1}"
[ "$QEMU_ACCEL" = tcg ] && [ -z "${GOSING_E2E_SCALE:-}" ] && scale=10

{
    printf '%s ' -test.v -test.timeout=180m \
        '-e2e.log=C:\e2e\results\test.log' "-e2e.host=http://10.0.2.2:$agent_port" "-e2e.scale=$scale"
    printf '%s ' "$@"
    echo
} > "$stage/arguments.txt"
cp "$VM_LIB_DIR/start-tests.ps1" "$stage/"

log "copying the programs into the VM"
vm_ssh 'Stop-ScheduledTask -TaskName gosing-e2e -ErrorAction SilentlyContinue
        Get-Process e2e.test, go-sing, sing-box, fakebox -ErrorAction SilentlyContinue | Stop-Process -Force
        Start-Sleep -Seconds 1
        Remove-Item C:\e2e\bin, C:\e2e\work, C:\e2e\results -Recurse -Force -ErrorAction SilentlyContinue
        New-Item -ItemType Directory -Force C:\e2e\bin, C:\e2e\work, C:\e2e\results | Out-Null'
vm_scp_to "$stage"/* 'C:/e2e/bin/'

log "running the tests (log: $results/test.log)"
vm_ssh 'powershell -NoProfile -ExecutionPolicy Bypass -File C:\e2e\bin\start-tests.ps1'
vm_ssh 'while (-not (Test-Path C:\e2e\results\test.log)) { Start-Sleep -Milliseconds 500 }
        Get-Content C:\e2e\results\test.log -Wait -Encoding UTF8' 2>/dev/null \
    | grep --line-buffered -E '^(=== RUN|--- |\s+--- |PASS|FAIL|ok|panic)' &
tail_pid=$!

# A VM that has crashed or frozen must end the run, not hold it until somebody looks.
silence_limit=600
[ "$QEMU_ACCEL" = tcg ] && silence_limit=1800
progress() {
    vm_ssh_within 90 'if (Test-Path C:\e2e\results\test.log.exit) { Get-Content C:\e2e\results\test.log.exit }
                      elseif (Get-Process e2e.test -ErrorAction SilentlyContinue) { "running" }
                      else { "died" }' 2>/dev/null | tr -d '\r' || true
}
status=""
last_answer=$SECONDS
while [ -z "$status" ]; do
    sleep 5
    answer="$(progress)"
    case "$answer" in
        running)
            last_answer=$SECONDS
            ;;
        "")
            vm_running || die "the VM stopped while the tests ran"
            if [ $((SECONDS - last_answer)) -gt "$silence_limit" ]; then
                curl -fsS -o /dev/null "http://127.0.0.1:$agent_port/screenshot?name=vm-does-not-answer" || true
                die "the VM has not answered for $silence_limit seconds (its screen: $results/screens/vm-does-not-answer.png)"
            fi
            ;;
        died)
            # The program may have written its exit code and ended between the two looks above.
            status="$(progress)"
            if [ "$status" = running ]; then status=""; fi
            ;;
        *)
            status="$answer"
            ;;
    esac
done
kill "$tail_pid" 2>/dev/null || true
tail_pid=""

vm_scp_from 'C:/e2e/results/test.log' "$results/test.log" || true
if vm_ssh 'Test-Path C:\e2e\dumps\*.dmp' 2>/dev/null | grep -q True; then
    vm_scp_from 'C:/e2e/dumps' "$results/" || true
fi

[ "$status" = died ] && die "the test program stopped without finishing (log: $results/test.log)"
[ "$status" = 3 ] && log "a test did not end, so the tests after it were not run; the log has every goroutine's stack"
(cd "$REPO_DIR" && go tool test2json -t < "$results/test.log" > "$results/test.json") || true
python3 "$VM_LIB_DIR/summary.py" "$results/test.json" || true
log "results: $results"
exit "$status"
