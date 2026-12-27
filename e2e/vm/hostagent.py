#!/usr/bin/env python3
"""Serves the tests inside the VM from its host: key presses that arrive through
the VM's keyboard, which is the only input a UAC prompt takes, and screenshots of
the whole screen, prompt included. The VM reaches it at 10.0.2.2.

usage: hostagent.py <qmp socket> <port> <screenshot directory>
"""
import http.server
import os
import re
import sys
import urllib.parse

from qmp import QMP


def main(socket_path, port, shots_dir):
    os.makedirs(shots_dir, exist_ok=True)

    class Handler(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            url = urllib.parse.urlparse(self.path)
            query = urllib.parse.parse_qs(url.query)
            try:
                if url.path == "/key":
                    key = query["key"][0]
                    if not re.fullmatch(r"[a-z0-9_]+(-[a-z0-9_]+)*", key):
                        raise ValueError("bad key")
                    keys = [{"type": "qcode", "data": part} for part in key.split("-")]
                    QMP(socket_path).command("send-key", keys=keys)
                elif url.path == "/screenshot":
                    name = re.sub(r"[^A-Za-z0-9_.-]+", "_", query["name"][0])
                    QMP(socket_path).command("screendump", filename=os.path.join(shots_dir, name + ".png"), format="png")
                else:
                    self.send_error(404)
                    return
            except Exception as error:  # the test reads the reason
                self.send_error(500, str(error))
                return
            self.send_response(200)
            self.end_headers()

        def log_message(self, *args):
            pass

    http.server.HTTPServer(("127.0.0.1", port), Handler).serve_forever()


if __name__ == "__main__":
    if len(sys.argv) != 4:
        print(__doc__, file=sys.stderr)
        sys.exit(2)
    main(sys.argv[1], int(sys.argv[2]), sys.argv[3])
