#!/usr/bin/env python3
"""Minimal QMP client for the test VMs: screenshots, key presses, power.

usage: qmp.py <socket> screendump <file.png>
       qmp.py <socket> sendkey <key>[-<key>...]     e.g. alt-y, esc, ret
       qmp.py <socket> powerdown | quit | status
"""
import json
import socket
import sys


class QMP:
    def __init__(self, path):
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.settimeout(30)
        self.sock.connect(path)
        self.file = self.sock.makefile("rw")
        self._read()  # greeting
        self.command("qmp_capabilities")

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
    else:
        print(__doc__, file=sys.stderr)
        return 2
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
