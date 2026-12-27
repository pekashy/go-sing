#!/usr/bin/env bash
# Day-to-day control of a Windows test VM.
#
# usage: vm.sh <target> up          boot a throwaway copy of the base image
#        vm.sh <target> down        shut it down and discard the copy
#        vm.sh <target> ssh [cmd]   PowerShell on the VM (an elevated session)
#        vm.sh <target> screenshot <file.png>
#        vm.sh <target> key <key>   press a key, e.g. alt-y, esc, ret
#        vm.sh <target> status
#
# GOSING_VM_GUI=1 shows the VM's screen in a window; GOSING_VM_KEEP=1 makes
# "up" continue the previous copy instead of starting from the base image.
set -euo pipefail
. "$(dirname "$0")/lib.sh"

[ $# -ge 2 ] || { sed -n '2,12p' "$0" | sed 's/^# \{0,1\}//'; exit 2; }
vm_target "$1"
action="$2"
shift 2

case "$action" in
    up)
        [ -f "$IMAGE_DIR/ready" ] || die "no base image for $TARGET; run e2e/vm/build-image.sh $TARGET"
        mkdir -p "$RUN_DIR"
        if [ -z "${GOSING_VM_KEEP:-}" ] || [ ! -f "$RUN_DIR/disk.qcow2" ]; then
            rm -f "$RUN_DIR/disk.qcow2" "$RUN_DIR/vars.fd"
            qemu-img create -q -f qcow2 -F qcow2 -b "$IMAGE_DIR/base.qcow2" "$RUN_DIR/disk.qcow2"
            cp "$IMAGE_DIR/vars.fd" "$RUN_DIR/vars.fd"
        fi
        vm_start "$RUN_DIR/disk.qcow2" "$RUN_DIR/vars.fd"
        boot_timeout=600
        [ "$QEMU_ACCEL" = tcg ] && boot_timeout=3600
        vm_wait_ssh "$boot_timeout" || { vm_kill; die "the VM did not answer on SSH within ${boot_timeout}s"; }
        log "$TARGET is up"
        ;;
    down)
        vm_stop "${1:-90}"
        [ -n "${GOSING_VM_KEEP:-}" ] || rm -f "$RUN_DIR/disk.qcow2" "$RUN_DIR/vars.fd"
        ;;
    kill)
        vm_kill
        ;;
    ssh)
        vm_ssh "$@"
        ;;
    screenshot)
        [ $# -eq 1 ] || die "usage: vm.sh <target> screenshot <file.png>"
        vm_qmp screendump "$1"
        ;;
    key)
        [ $# -eq 1 ] || die "usage: vm.sh <target> key <key>"
        vm_qmp sendkey "$1"
        ;;
    status)
        if vm_running; then echo "running (pid $(cat "$PID_FILE"), ssh port $SSH_PORT)"; else echo stopped; fi
        ;;
    *)
        die "unknown action '$action'"
        ;;
esac
