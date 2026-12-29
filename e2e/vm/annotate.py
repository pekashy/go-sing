#!/usr/bin/env python3
"""Prints the end of a file as an annotation of a GitHub Actions run.

usage: annotate.py <notice|warning|error> <title> <file> [lines]

GitHub keeps 4096 characters of an annotation and drops the rest, so what is left
out here is the start: a log says at its end what went wrong.
"""
import sys

ROOM = 4000


def escaped(text, title=False):
    text = text.replace("%", "%25").replace("\r", "").replace("\n", "%0A")
    if title:
        # In a title a comma starts the next property and a colon may end the command.
        text = text.replace(",", "%2C").replace(":", "%3A")
    return text


def annotation(level, title, text, lines=None):
    kept = text.replace("\r", "").rstrip("\n").split("\n")
    if lines is not None:
        kept = kept[max(len(kept) - lines, 0):]
    text = "\n".join(kept)
    if len(text) > ROOM:
        mark = "...\n"
        tail = text[len(mark) - ROOM:]
        # The start of a line that the cut went through says little, unless that line is all there is.
        if text[-len(tail) - 1] != "\n" and "\n" in tail:
            tail = tail[tail.find("\n") + 1:]
        text = mark + tail
    return f"::{level} title={escaped(title, True)}::{escaped(text)}"


if __name__ == "__main__":
    if len(sys.argv) not in (4, 5) or sys.argv[1] not in ("notice", "warning", "error") or not all(n.isdigit() for n in sys.argv[4:]):
        print(__doc__, file=sys.stderr)
        sys.exit(2)
    try:
        with open(sys.argv[3], encoding="utf-8", errors="replace") as file:
            content = file.read()
    except OSError:
        # A step that did not run left no log, and that is no reason to fail the step that reports.
        sys.exit(0)
    print(annotation(sys.argv[1], sys.argv[2], content, int(sys.argv[4]) if len(sys.argv) == 5 else None))
