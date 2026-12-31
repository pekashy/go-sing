#!/usr/bin/env bash
# Builds go-sing and its end-to-end tests, and runs the tests in a Windows VM.
#
# usage: e2e/run.sh [target] [flags for the test program]
#   e2e/run.sh                                   all tests on this machine's default VM
#   e2e/run.sh win10-x64 -test.run 'TestTunnel'  some tests on Windows 10
#   e2e/run.sh -e2e.record                       all tests, with a film and a picture of each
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
for flag in "$@"; do
    case "$flag" in
        -e2e.record|--e2e.record|-e2e.record=[1tT]*|--e2e.record=[1tT]*)
            command -v ffmpeg >/dev/null || die "-e2e.record needs ffmpeg on this machine, which makes the films" ;;
    esac
done

MESA_VERSION=26.3.3
MESA_SHA256=13e1eac06eae95235d9fc539479e76249aae620073db2a9f3724c25a4d92f48c
SINGBOX_VERSION=1.12.0-rc.4
SINGBOX_SHA256=db397551845fdaf901e10dbcc25a5fabebd2a22a0f7fb49db0e6c9d96cd4a51f
# go-sing 1.1 and 1.2 as released, which the upgrade tests run before the go-sing under test takes their place.
RELEASE11_SHA256=d1c14cbe8d5244b63886a4aba1e5d50d4f3c705d7649128159aca1bd6387d992
RELEASE12_SHA256=e09dff746976e369c25f90d1e2b9fde44ee1f187f058fb429cec4920a6f91f27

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

release11="$DL_DIR/go-sing-1.1.exe"
fetch "https://github.com/pekashy/go-sing/releases/download/v1.1/go-sing.exe" "$release11"
sha_check 256 "$RELEASE11_SHA256" "$release11"
cp "$release11" "$stage/go-sing-1.1.exe"
release12="$DL_DIR/go-sing-1.2.exe"
fetch "https://github.com/pekashy/go-sing/releases/download/v1.2/go-sing.exe" "$release12"
sha_check 256 "$RELEASE12_SHA256" "$release12"
cp "$release12" "$stage/go-sing-1.2.exe"

# --- go-sing's installer: what it is made of, and Inno Setup, which makes it in the VM ---
# INNO_VERSION and INNO_SHA256, which the release workflow reads from the same file.
. "$REPO_DIR/installer/inno-setup.env"
inno="$DL_DIR/innosetup-$INNO_VERSION.exe"
fetch "https://github.com/jrsoftware/issrc/releases/download/is-${INNO_VERSION//./_}/innosetup-$INNO_VERSION.exe" "$inno"
sha_check 256 "$INNO_SHA256" "$inno"
cp "$inno" "$stage/innosetup.exe"
# The sing-box that a release would bring, which is the one that delivery/delivery_config.json names.
python3 "$REPO_DIR/installer/stage.py" "$stage/pack" --cache "$DL_DIR"
mkdir "$stage/installer"
cp -r "$REPO_DIR/installer/go-sing.iss" "$REPO_DIR/installer/installed.txt" "$REPO_DIR/installer/licenses" "$stage/installer/"
app_version="$(sed -n 's/^const Number = "\(.*\)"$/\1/p' "$REPO_DIR/internal/appversion/appversion.go")"
[ -n "$app_version" ] || die "internal/appversion/appversion.go does not tell go-sing's version"

# --- the VM -----------------------------------------------------------------------------
if [ -n "${GOSING_VM_REUSE:-}" ] && vm_running; then
    log "using the running VM"
else
    "$VM_LIB_DIR/vm.sh" "$TARGET" up
fi

agent_pid=""
tail_pid=""
# A background process that has ended by itself has left its number to whatever process got it next.
still_ours() { # still_ours <pid>
    [ -n "$1" ] || return 1
    case $'\n'"$(jobs -pr)"$'\n' in
        *$'\n'"$1"$'\n'*) return 0 ;;
    esac
    return 1
}
stop_follower() {
    if still_ours "$tail_pid"; then
        kill_tree "$tail_pid"
    fi
    tail_pid=""
}
cleanup() {
    stop_follower
    if still_ours "$agent_pid"; then
        kill "$agent_pid" 2>/dev/null || true
        # It closes a film that is still rolling, for which the VM has to be there.
        local i=0
        while still_ours "$agent_pid" && [ "$i" -lt 100 ]; do
            i=$((i + 1))
            sleep 0.1
        done
        if still_ours "$agent_pid"; then
            kill -9 "$agent_pid" 2>/dev/null || true
        fi
    fi
    if [ -z "${GOSING_VM_REUSE:-}" ]; then
        "$VM_LIB_DIR/vm.sh" "$TARGET" down || true
    fi
}
trap cleanup EXIT

agent_port="${GOSING_E2E_AGENT_PORT:-$((SSH_PORT + 1000))}"
python3 "$VM_LIB_DIR/hostagent.py" "$QMP_SOCK" "$agent_port" "$results/screens" &
agent_pid=$!

scale="${GOSING_E2E_SCALE:-1}"
[ "$QEMU_ACCEL" = tcg ] && [ -z "${GOSING_E2E_SCALE:-}" ] && scale=10

cp "$VM_LIB_DIR/start-tests.ps1" "$VM_LIB_DIR/follow-tests.ps1" "$VM_LIB_DIR/build-installers.ps1" "$stage/"
# Not in the stage, which is copied into the VM.
follow_log="$stage.follow.log"
: > "$stage/done.txt"
: > "$results/test.log"
: > "$results/test.json"
rm -f "$results/restarts.txt" "$results/stopped.txt" "$results/summary.txt"

# A VM that has crashed or frozen must end the run, not hold it until somebody looks.
silence_limit=600
[ "$QEMU_ACCEL" = tcg ] && silence_limit=1800
# progress prints the test program's exit code, "died", or "running" and the size of its log.
progress() {
    vm_ssh_within 90 'if (Test-Path C:\e2e\results\test.log.exit) { Get-Content C:\e2e\results\test.log.exit }
                      elseif (Get-Process e2e.test -ErrorAction SilentlyContinue) { "running " + (Get-Item C:\e2e\results\test.log -ErrorAction SilentlyContinue).Length }
                      else { "died" }' 2>/dev/null | tr -d '\r' || true
}
# The test program ends a test that takes longer than 10 minutes times the scale by itself (testLimit in
# harness_scenario_test.go). A program that writes nothing for longer is stuck where that guard does not reach.
quiet_limit="$(awk -v scale="$scale" 'BEGIN { printf "%d", (10 + 5) * 60 * scale }')"

# run_part [flags for the test program] sets $status to the program's exit code
# and $stop_reason to what its log says about a run that stopped early.
run_part() {
    {
        # In this mode a subtest's result is in the log when the subtest ends, so a run that is cut short keeps it.
        # The password is the one that autounattend.xml gives the machine's user, which some tests type in.
        printf '%s ' -test.v=test2json -test.timeout=180m \
            '-e2e.log=C:\e2e\results\test.log' "-e2e.host=http://10.0.2.2:$agent_port" "-e2e.scale=$scale" \
            "-e2e.password=$VM_PASSWORD"
        if [ -s "$stage/done.txt" ]; then
            printf '%s ' '-e2e.done=C:\e2e\bin\done.txt'
        fi
        printf '%s ' "$@"
        echo
    } > "$stage/arguments.txt"

    log "copying the programs into the VM"
    vm_ssh 'Stop-ScheduledTask -TaskName gosing-e2e -ErrorAction SilentlyContinue
            Get-Process e2e.test, go-sing, sing-box, fakebox -ErrorAction SilentlyContinue | Stop-Process -Force
            # A wizard of the installer that a run left open holds the file that is to be built anew.
            Get-Process go-sing-*-setup*, unins000, _iu* -ErrorAction SilentlyContinue | Stop-Process -Force
            Start-Sleep -Seconds 1
            Remove-Item C:\e2e\bin, C:\e2e\work, C:\e2e\results -Recurse -Force -ErrorAction SilentlyContinue
            New-Item -ItemType Directory -Force C:\e2e\bin, C:\e2e\work, C:\e2e\results | Out-Null'
    vm_scp_to "$stage"/* 'C:/e2e/bin/'

    log "building go-sing's installers in the VM"
    vm_ssh "powershell -NoProfile -ExecutionPolicy Bypass -File C:\\e2e\\bin\\build-installers.ps1 -Version $app_version"

    log "running the tests (log: $results/test.log)"
    vm_ssh 'powershell -NoProfile -ExecutionPolicy Bypass -File C:\e2e\bin\start-tests.ps1'
    : > "$follow_log"
    {
        vm_ssh 'powershell -NoProfile -ExecutionPolicy Bypass -File C:\e2e\bin\follow-tests.ps1' 2>"$follow_log.err" \
            | tee "$follow_log" | grep -a --line-buffered -E '^(=== RUN|--- |PASS|FAIL|ok|panic)' || true
    } &
    tail_pid=$!

    status=""
    quiet_reason=""
    local answer following said last_answer=$SECONDS asking="" size="" last_size="" grown=$SECONDS
    while [ -z "$status" ]; do
        sleep 5
        # The follower is looked at before its output, so one found gone has written its last line already.
        following=""
        still_ours "$tail_pid" && following=1
        answer="$(grep -a -m 1 '^@@e2e-' "$follow_log" | tr -d '\r' || true)"
        case "$answer" in
            "@@e2e-exit "*)
                status="${answer#@@e2e-exit }"
                continue
                ;;
            @@e2e-died)
                status=died
                continue
                ;;
        esac
        # A follower that is alive shows only that SSH works; the tests make progress while their log grows.
        if [ -n "$following" ]; then
            last_answer=$SECONDS
            size="here $(wc -c < "$follow_log")"
        else
            if [ -z "$asking" ]; then
                asking=1
                said="$(head -c 600 "$follow_log.err" | tr -s '\r\n' ' ' || true)"
                said="${said% }"
                log "the log's follower ended before the tests did${said:+ (it said: $said)}, so run.sh asks the VM every five seconds how they are"
            fi
            answer="$(progress)"
            case "$answer" in
                running*)
                    last_answer=$SECONDS
                    size="in the VM ${answer#running}"
                    ;;
                "")
                    vm_running || { vm_last_words; die "the VM stopped while the tests ran"; }
                    if [ $((SECONDS - last_answer)) -gt "$silence_limit" ]; then
                        vm_diagnose "$results/screens/vm-does-not-answer.png"
                        die "the VM has not answered for $silence_limit seconds"
                    fi
                    ;;
                died)
                    # The program may have written its exit code and ended between the two looks above.
                    status="$(progress)"
                    case "$status" in running*) status="" ;; esac
                    ;;
                *)
                    status="$answer"
                    ;;
            esac
        fi
        if [ "$size" != "$last_size" ]; then
            last_size="$size"
            grown=$SECONDS
        fi
        if [ -z "$status" ] && [ $((SECONDS - grown)) -gt "$quiet_limit" ]; then
            grown=$SECONDS
            # Windows' SSH server can let a new connection wait while the follower's session lasts.
            stop_follower
            # The follower is gone because it was ended here, which says nothing about the tests.
            asking=1
            vm_diagnose "$results/screens/tests-wrote-nothing.png"
            answer="$(progress)"
            if [ "$answer" = died ]; then
                # The program may have written its exit code and ended between the two looks.
                answer="$(progress)"
            fi
            case "$answer" in
                running*)
                    vm_ssh_within 90 'Get-Process e2e.test -ErrorAction SilentlyContinue | Stop-Process -Force' >/dev/null 2>&1 || true
                    quiet_reason="the test program wrote nothing for $((quiet_limit / 60)) minutes, so run.sh ended it"
                    log "$quiet_reason"
                    status=3
                    ;;
                died)
                    status=died
                    ;;
                "")
                    # What is done about a VM that does not answer takes over.
                    ;;
                *)
                    status="$answer"
                    ;;
            esac
        fi
    done
    stop_follower

    rm -f "$results/part.log"
    vm_scp_from 'C:/e2e/results/test.log' "$results/part.log" || true
    if vm_ssh 'Test-Path C:\e2e\dumps\*.dmp' 2>/dev/null | grep -q True; then
        vm_scp_from 'C:/e2e/dumps' "$results/" || true
    fi
    stop_reason=""
    if [ -f "$results/part.log" ]; then
        stop_reason="$(grep -a -F 'so the run stops' "$results/part.log" | tail -1 \
            | sed -e 's/^ *//' -e 's/^FAIL: //' -e 's/; the stacks of all goroutines follow$//' | tr -d '\r' || true)"
        local ended_here="" cut_short
        if [ -n "$quiet_reason" ] && [ -z "$stop_reason" ]; then
            ended_here=1
            # As after the test program's guard against a stuck test, the closing line of a run makes test2json report
            # the result of a test that ended just before the program; the program may have ended within a line.
            [ -z "$(tail -c 1 "$results/part.log")" ] || echo >> "$results/part.log"
            printf '\026FAIL\n' >> "$results/part.log"
        fi
        # The byte that marks a line for test2json is of no use to a reader.
        LC_ALL=C tr -d '\026' < "$results/part.log" >> "$results/test.log"
        (cd "$REPO_DIR" && go tool test2json -t < "$results/part.log" > "$results/part.json") || true
        if [ -n "$ended_here" ] && cut_short="$(python3 "$VM_LIB_DIR/summary.py" --cut-short "$results/part.json" "$quiet_reason")"; then
            quiet_reason="the test program wrote nothing for $((quiet_limit / 60)) minutes in $cut_short, so run.sh ended it"
        fi
        cat "$results/part.json" >> "$results/test.json" 2>/dev/null || true
        rm -f "$results/part.log" "$results/part.json"
    fi
    if [ -z "$stop_reason" ]; then
        stop_reason="$quiet_reason"
    fi
    if [ "$status" = died ]; then
        die "the test program stopped without finishing (log: $results/test.log)"
    fi
}

# A test that hangs, or that leaves a process nothing can end, costs only itself:
# the tests without a result yet run in a fresh machine.
max_restarts=5
restarts=0
give_up() { # give_up <why the tests after the stop did not run>
    log "the tests after it were not run: $1"
    echo "$stop_reason; the tests after it were not run: $1" > "$results/stopped.txt"
}
while :; do
    run_part "$@"
    case "$status" in
        3) stop_reason="${stop_reason:-a test did not end}" ;;
        4) stop_reason="${stop_reason:-a process that a test left cannot be ended}" ;;
        *) break ;;
    esac
    log "$stop_reason"
    if [ -n "${GOSING_VM_REUSE:-}" ]; then
        give_up "with GOSING_VM_REUSE the VM is not this run's to restart"
        break
    fi
    had="$(cat "$stage/done.txt")"
    python3 "$VM_LIB_DIR/summary.py" --done "$results/test.json" > "$stage/done.txt"
    # The list is compared and not counted: a test that finishes takes the place of its subtests in it.
    if [ "$(cat "$stage/done.txt")" = "$had" ]; then
        give_up "no test got a result since the machine was started"
        break
    fi
    if [ "$restarts" -ge "$max_restarts" ]; then
        give_up "$max_restarts fresh machines were not enough"
        break
    fi
    restarts=$((restarts + 1))
    echo "$stop_reason" >> "$results/restarts.txt"
    echo "[vm] the run goes on in a fresh machine with the tests that have no result yet" >> "$results/test.log"
    log "going on in a fresh machine with the tests that have no result yet (restart $restarts)"
    "$VM_LIB_DIR/vm.sh" "$TARGET" kill
    # A disk kept with GOSING_VM_KEEP holds what the test that was cut short left on it.
    GOSING_VM_KEEP="" "$VM_LIB_DIR/vm.sh" "$TARGET" up
done

# A test program that could not run its tests, or that panicked, says why in its log only.
case "$status" in
    0|1|3|4) ;;
    *)
        why="$(grep -a -E '^(cannot run the end-to-end tests:|panic:|fatal error:)' "$results/test.log" | tail -1 | tr -d '\r' || true)"
        echo "the test program ended with exit code $status: ${why:-its log does not say why}" > "$results/stopped.txt"
        ;;
esac

# The file tells a run that reached its end from one that was cut off, as the workflow needs to know.
python3 "$VM_LIB_DIR/summary.py" "$results/test.json" | tee "$results/summary.txt" || true
log "results: $results"
if [ "$restarts" -gt 0 ]; then
    log "the run needed $restarts fresh machine(s), so it fails whatever the last part says"
    if [ "$status" = 0 ]; then status=1; fi
fi
exit "$status"
