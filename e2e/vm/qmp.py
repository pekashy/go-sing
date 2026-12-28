#!/usr/bin/env python3
"""Minimal QMP client for the test VMs: screenshots, key presses, power.

usage: qmp.py <socket> screendump <file.png>
       qmp.py <socket> sendkey <key>[-<key>...]     e.g. alt-y, esc, ret
       qmp.py <socket> powerdown | quit | status
       qmp.py <socket> save-state <file>            pause the machine and write its state
       qmp.py <socket> resume                       continue a machine started with -incoming
"""
import json
import socket
import sys
import time


class QMP:
    def __init__(self, path):
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.settimeout(30)
        self.sock.connect(path)
        self.file = self.sock.makefile("rw")
        self._read()  # greeting
        self.command("qmp_capabilities")

    def close(self):
        self.file.close()
        self.sock.close()

    def _read(self):
        while True:
            line = self.file.readline()
            if not line:
                raise ConnectionError("QMP connection closed")
            message = json.loads(line)
            if "event" in message:
                continue
            return message

    def command(self, name, **arguments):
        request = {"execute": name}
        if arguments:
            request["arguments"] = arguments
        self.file.write(json.dumps(request) + "\n")
        self.file.flush()
        reply = self._read()
        if "error" in reply:
            raise RuntimeError(f"{name}: {reply['error'].get('desc', reply['error'])}")
        return reply.get("return")


def main(argv):
    if len(argv) < 3:
        print(__doc__, file=sys.stderr)
        return 2
    qmp = QMP(argv[1])
    action = argv[2]
    if action == "screendump":
        qmp.command("screendump", filename=argv[3], format="png")
    elif action == "sendkey":
        keys = [{"type": "qcode", "data": key} for key in argv[3].split("-")]
        qmp.command("send-key", keys=keys)
    elif action == "powerdown":
        qmp.command("system_powerdown")
    elif action == "quit":
        try:
            qmp.command("quit")
        except (ConnectionError, OSError):
            pass
    elif action == "status":
        print(json.dumps(qmp.command("query-status")))
    elif action == "save-state":
        # Paused first, so that the file and the disk hold the same moment.
        qmp.command("stop")
        qmp.command("migrate-set-parameters", **{"max-bandwidth": 0})
        qmp.command("migrate", uri="file:" + argv[3])
        while True:
            info = qmp.command("query-migrate")
            if info.get("status") == "completed":
                break
            if info.get("status") in ("failed", "cancelled"):
                raise RuntimeError("saving the state %s: %s" % (info["status"], info.get("error-desc", "")))
            time.sleep(0.2)
    elif action == "resume":
        while qmp.command("query-status")["status"] == "inmigrate":
            time.sleep(0.1)
        info = qmp.command("query-migrate")
        if info.get("status") != "completed":
            raise RuntimeError("loading the state: %s" % info.get("error-desc", info.get("status", "nothing was loaded")))
        qmp.command("cont")
    else:
        print(__doc__, file=sys.stderr)
        return 2
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main(sys.argv))
    except (RuntimeError, OSError) as error:
        print(f"qmp: {error}", file=sys.stderr)
        sys.exit(1)
