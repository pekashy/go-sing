#!/usr/bin/env python3
"""Puts together what go-sing's installer is made of, but for go-sing.exe.

usage: stage.py <folder> [--cache <folder>] [--source <address>] [--notes <file>]

The folder gets
  sing-box.exe and sing-box-LICENSE.txt  from the archive that delivery/delivery_config.json names, once the
                                         archive's SHA-256 is the one that the file gives,
  NOTICE.txt                             which says what the installer brings, under which licences, and where
                                         the source of that sing-box is,
  LICENSE.txt                            go-sing's own licence.

--cache keeps the archive in a folder, so that the next run does not download it again.
--source names the place of sing-box's source, which this script can tell by itself only for an archive from
sing-box's releases on GitHub.
--notes writes what the notes of a release say about sing-box: the GPL wants the place of the source named
wherever the program is offered.

With go-sing.exe in the same folder, Inno Setup makes the installer:

    ISCC /DAppVersion=1.3.0 /DStage=<folder> installer\\go-sing.iss
"""
import argparse
import hashlib
import json
import os
import posixpath
import re
import shutil
import sys
import time
import urllib.request
import zipfile

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.dirname(HERE)
# A sing-box.exe is some 40 MB; anything far larger is not what the delivery config meant.
MAX_ARCHIVE = 200 << 20
MAX_PROGRAM = 400 << 20
TRIES = 4

# The installer shows this text in a box that is some 80 letters wide, so its lines are shorter than this file's.
NOTICE = """\
This installer puts two programs on your PC.

go-sing
  The window and the icon in the notification area. It runs sing-box,
  for which it asks Windows for administrator rights each time you
  start the VPN.
  Licence: MIT, see licenses\\go-sing-LICENSE.txt
  Source: https://github.com/pekashy/go-sing

sing-box {version}
  The program that makes the VPN connection. It is the sing-box.exe,
  unchanged, from the archive
  {url}
  whose SHA-256 is
  {checksum}
  Licence: GNU General Public License, version 3 or any later version,
  see licenses\\sing-box-LICENSE.txt and licenses\\GPL-3.0.txt
  Source: {source}

Both go into the folder go-sing in Program Files, where only an
administrator can change them. Your settings are kept in
%LOCALAPPDATA%\\go-sing, and sing-box's log in
%ProgramData%\\go-sing\\logs.

A go-sing that is running is stopped, and its VPN with it.

If you use go-sing 1.2 or earlier, which had no installer, let it run
while you install: the new go-sing then takes over its subscription
when you first start it, and removes the old go-sing.exe and the
folder go-sing-data beside it.
"""

RELEASE_NOTES = """\
The installer brings [sing-box](https://github.com/SagerNet/sing-box) {version}, the program that makes the VPN \
connection: the `sing-box.exe`, unchanged, from {url} (SHA-256 of that archive: `{checksum}`). sing-box is under the \
GNU General Public License, version 3 or any later version, whose text the installer puts beside the program. \
The source of this sing-box is at {source}.
"""


def fail(message):
    sys.exit("stage.py: " + message)


def sha256_of(path):
    digest = hashlib.sha256()
    with open(path, "rb") as file:
        for block in iter(lambda: file.read(1 << 20), b""):
            digest.update(block)
    return digest.hexdigest()


def download(url, path):
    if not url.startswith("https://"):
        fail("the delivery config's sing_box_zip_url is not an https:// address: " + url)
    partial = path + ".part"
    # A server that is busy for a moment must not fail a release, or a run of the tests.
    for attempt in range(1, TRIES + 1):
        try:
            with urllib.request.urlopen(url, timeout=120) as response, open(partial, "wb") as file:
                size = 0
                for block in iter(lambda: response.read(1 << 20), b""):
                    size += len(block)
                    if size > MAX_ARCHIVE:
                        fail("the archive at %s is larger than %d MB" % (url, MAX_ARCHIVE >> 20))
                    file.write(block)
            break
        except OSError as error:
            if attempt == TRIES:
                fail("could not download %s: %s" % (url, error))
            print("stage.py: %s, trying again" % error, file=sys.stderr)
            time.sleep(5 * attempt)
    os.replace(partial, path)


def write_text(path, text):
    """Windows' own line ends: Notepad of older Windows versions shows the others as one line."""
    with open(path, "wb") as file:
        file.write(b"".join(line + b"\r\n" for line in text.splitlines()))


def source_of(url):
    """The source of a sing-box that comes from sing-box's releases on GitHub is the release's tag."""
    match = re.fullmatch(r"https://github\.com/([^/]+/[^/]+)/releases/download/([^/]+)/[^/]+", url)
    if not match:
        return None
    return "https://github.com/%s/tree/%s" % match.groups()


def main():
    parser = argparse.ArgumentParser(usage="stage.py <folder> [--cache <folder>] [--source <address>] [--notes <file>]")
    parser.add_argument("folder")
    parser.add_argument("--cache")
    parser.add_argument("--source")
    parser.add_argument("--notes")
    arguments = parser.parse_args()

    with open(os.path.join(REPO, "delivery", "delivery_config.json"), encoding="utf-8") as file:
        delivery = json.load(file)
    for field in ("sing_box_zip_url", "sing_box_zip_sha256", "in_archive_exec_path", "sing_box_version"):
        if not str(delivery.get(field, "")).strip():
            fail("delivery/delivery_config.json names no " + field)
    url, checksum = delivery["sing_box_zip_url"], delivery["sing_box_zip_sha256"].lower()
    source = arguments.source or source_of(url)
    if not source:
        fail("where is the source of the sing-box at %s? The GPL wants it named beside the program: give it with --source"
             % url)

    os.makedirs(arguments.folder, exist_ok=True)
    cache = arguments.cache or arguments.folder
    os.makedirs(cache, exist_ok=True)
    # Named by its checksum, so that a cache never hands out the archive of another delivery config.
    archive = os.path.join(cache, "sing-box-%s.zip" % checksum[:16])
    if not os.path.exists(archive):
        print("stage.py: downloading " + url, file=sys.stderr)
        download(url, archive)
    found = sha256_of(archive)
    if found != checksum:
        os.remove(archive)
        fail("the archive from %s has the SHA-256 %s, and the delivery config gives %s; the file is deleted"
             % (url, found, checksum))

    program = delivery["in_archive_exec_path"]
    # Names in an archive have forward slashes on every system.
    licence = posixpath.join(posixpath.dirname(program), "LICENSE")
    with zipfile.ZipFile(archive) as zipped:
        for name in (program, licence):
            try:
                info = zipped.getinfo(name)
            except KeyError:
                fail("the archive holds no " + name)
            if info.file_size > MAX_PROGRAM:
                fail("%s in the archive is larger than %d MB" % (name, MAX_PROGRAM >> 20))
        with zipped.open(program) as packed, open(os.path.join(arguments.folder, "sing-box.exe"), "wb") as file:
            shutil.copyfileobj(packed, file)
        write_text(os.path.join(arguments.folder, "sing-box-LICENSE.txt"), zipped.read(licence))
    if not arguments.cache:
        os.remove(archive)

    with open(os.path.join(REPO, "LICENSE"), "rb") as file:
        write_text(os.path.join(arguments.folder, "LICENSE.txt"), file.read())
    notice = NOTICE.format(version=delivery["sing_box_version"], url=url, checksum=checksum, source=source)
    write_text(os.path.join(arguments.folder, "NOTICE.txt"), notice.encode("utf-8"))
    if arguments.notes:
        with open(arguments.notes, "w", encoding="utf-8", newline="\n") as file:
            file.write(RELEASE_NOTES.format(version=delivery["sing_box_version"], url=url, checksum=checksum, source=source))
    print("stage.py: %s holds sing-box %s and the licences" % (arguments.folder, delivery["sing_box_version"]), file=sys.stderr)


if __name__ == "__main__":
    main()
