#!/usr/bin/env python3
"""Serves the tests inside the VM from its host: key presses that arrive through
the VM's keyboard, which is the only input a UAC prompt takes, and screenshots and
films of the whole screen, prompt included. The VM reaches it at 10.0.2.2.

usage: hostagent.py <qmp socket> <port> <screenshot directory>
"""
import http.server
import os
import re
import signal
import subprocess
import sys
import threading
import time
import urllib.parse

from qmp import QMP

# QEMU serves one QMP connection at a time.
qmp_turn = threading.Lock()


def ask(socket_path, name, **arguments):
    with qmp_turn:
        qmp = QMP(socket_path)
        try:
            return qmp.command(name, **arguments)
        finally:
            qmp.close()


class Film:
    """The screen four times a second, encoded by ffmpeg as it comes and played at twice the pace."""
    interval = 0.25

    def __init__(self, socket_path, name, path):
        self.socket_path, self.name, self.frame = socket_path, name, path + ".frame"
        self.over = threading.Event()
        self.encoder = subprocess.Popen(
            ["ffmpeg", "-loglevel", "error", "-y", "-f", "image2pipe", "-framerate", str(2 / self.interval), "-c:v", "ppm", "-i", "-",
             "-c:v", "libx264", "-preset", "veryfast", "-crf", "26", "-g", "16", "-pix_fmt", "yuv420p", "-movflags", "+faststart", path],
            stdin=subprocess.PIPE)
        self.camera = threading.Thread(target=self.shoot)
        self.camera.start()

    def picture(self):
        ask(self.socket_path, "screendump", filename=self.frame)
        with open(self.frame, "rb") as file:
            return file.read()

    def shoot(self):
        due = time.monotonic()
        while not self.over.wait(max(0, due - time.monotonic())):
            try:
                picture = self.picture()
                # A frame that came late stands for every interval it missed, so that the film keeps the pace of the clock.
                while due <= time.monotonic():
                    self.encoder.stdin.write(picture)
                    due += self.interval
            except (OSError, RuntimeError):  # a VM that is being restarted, or an encoder that has ended
                due = time.monotonic() + self.interval

    def cut(self):
        self.over.set()
        self.camera.join()
        try:
            # A film that ended with the test would show the test's last change for an instant only.
            self.encoder.stdin.write(self.picture() * round(1.5 / self.interval))
        except (OSError, RuntimeError):
            pass
        try:
            self.encoder.stdin.close()
        except OSError:
            pass
        self.encoder.wait()
        if os.path.exists(self.frame):
            os.remove(self.frame)


def main(socket_path, port, shots_dir):
    shots_dir = os.path.abspath(shots_dir)
    os.makedirs(shots_dir, exist_ok=True)
    film = None

    def cut():
        nonlocal film
        if film:
            film.cut()
            film = None

    class Handler(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            nonlocal film
            url = urllib.parse.urlparse(self.path)
            query = urllib.parse.parse_qs(url.query)
            try:
                if url.path == "/key":
                    key = query["key"][0]
                    if not re.fullmatch(r"[a-z0-9_]+(-[a-z0-9_]+)*", key):
                        raise ValueError("bad key")
                    keys = [{"type": "qcode", "data": part} for part in key.split("-")]
                    ask(socket_path, "send-key", keys=keys)
                elif url.path == "/screenshot":
                    name = re.sub(r"[^A-Za-z0-9_.-]+", "_", query["name"][0])
                    ask(socket_path, "screendump", filename=os.path.join(shots_dir, name + ".png"), format="png")
                elif url.path == "/film":
                    name = re.sub(r"[^A-Za-z0-9_.-]+", "_", query["name"][0])
                    # A test that sets up several scenarios asks once for each, and gets one film of them all.
                    if not (film and film.name == name):
                        cut()
                        film = Film(socket_path, name, os.path.join(shots_dir, name + ".mp4"))
                elif url.path == "/cut":
                    # A test that is given up as stuck asks from a timer, perhaps when the next test's film is already rolling.
                    if film and film.name == re.sub(r"[^A-Za-z0-9_.-]+", "_", query["name"][0]):
                        cut()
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

    # run.sh ends this program with a signal, and a film that is still rolling then has to be closed like any other.
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(0))
    try:
        http.server.HTTPServer(("127.0.0.1", port), Handler).serve_forever()
    finally:
        cut()


if __name__ == "__main__":
    if len(sys.argv) != 4:
        print(__doc__, file=sys.stderr)
        sys.exit(2)
    main(sys.argv[1], int(sys.argv[2]), sys.argv[3])
