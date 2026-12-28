#!/usr/bin/env python3
"""Prints which tests passed and which failed, from "go tool test2json" output.

usage: summary.py <test.json>
       summary.py --done <test.json>          the tests that need not run again, one name a line
       summary.py --failure <n> <test.json> [bytes]   what the n-th failed test wrote, cut to fit that many bytes;
                                                      exit code 1 when fewer tests failed

A run that went on in a fresh machine has the output of every part in the file; a
test's last result counts. Beside the file, restarts.txt says why each fresh
machine was needed, and stopped.txt why the rest of the tests did not run. A test
that passed may still have reported something, in a line that starts with NOTE.
"""
import json
import os
import re
import sys


def events_in(path):
    for line in open(path, encoding="utf-8", errors="replace"):
        try:
            event = json.loads(line)
        except ValueError:
            continue
        if event.get("Test"):
            yield event


def results_in(path):
    return {event["Test"]: event["Action"] for event in events_in(path) if event.get("Action") in ("pass", "fail", "skip")}


def leaves_of(results):
    # A parent test fails whenever a subtest does; only the leaves say what broke.
    return {name: action for name, action in results.items()
            if not any(other.startswith(name + "/") for other in results)}


def notes_in(path):
    for event in events_in(path):
        note = re.match(r"\s+\S+\.go:\d+: NOTE: (.*)", event.get("Output", "")) if event.get("Action") == "output" else None
        if note:
            yield event["Test"], note.group(1).rstrip()


def summarise(results, restarts, stopped, notes=()):
    leaves = leaves_of(results)
    for action in ("fail", "skip"):
        for name in sorted(n for n, a in leaves.items() if a == action):
            print(f"{action.upper():5} {name}")
    # A failed test's report has its notes already.
    notes = [(name, note) for name, note in notes if leaves.get(name) == "pass"]
    for name, note in notes:
        # Together the notes stay short enough for the counts below them to fit into an annotation.
        print(f"NOTE  {name}: {note[:max(300, 2400 // len(notes))]}")
    for reason in restarts:
        print(f"FRESH MACHINE  {reason}")
    for reason in stopped:
        print(f"STOPPED EARLY  {reason}")
    count = lambda action: sum(1 for a in leaves.values() if a == action)
    machines = f", {len(restarts)} fresh machine(s) needed" if restarts else ""
    early = ", stopped early" if stopped else ""
    print(f"{count('pass')} passed, {count('fail')} failed, {count('skip')} skipped{machines}{early}")


def fitted(parts, room):
    """Cuts the parts of a report to room bytes together: a part keeps its first line and, of the rest, the end."""
    sizes = [sum(len(line.encode()) + 1 for line in part) for part in parts]
    share, waiting = room, sorted(range(len(parts)), key=lambda i: sizes[i])
    while waiting:
        # What a short part leaves of its share goes to the longer ones.
        share = room // len(waiting)
        if sizes[waiting[0]] > share:
            break
        room -= sizes[waiting.pop(0)]
    for i in waiting:
        first, rest, kept = parts[i][0], parts[i][1:], []
        left = share - len(first.encode()) - 40
        while rest and left >= len(rest[-1].encode()) + 1:
            left -= len(rest[-1].encode()) + 1
            kept.insert(0, rest.pop())
        parts[i] = [first] + ([f"        ... ({len(rest)} lines left out)"] if rest else []) + kept
    return parts


def failure(path, n, room=None):
    failed = sorted(name for name, action in leaves_of(results_in(path)).items() if action == "fail")
    if n > len(failed):
        return 1
    name, wrote = failed[n - 1], []
    for event in events_in(path):
        if event["Test"] != name:
            continue
        if event.get("Action") == "run":
            # A test that ran again in a fresh machine counts with what it wrote there.
            wrote = []
        elif event.get("Action") == "output":
            wrote.append(event.get("Output", "").rstrip())
    title, parts = f"FAIL {name}", []
    for line in wrote:
        if not line.strip() or line.lstrip("\x16 \t").startswith(("=== ", "--- ")):
            continue
        # A line that names its place in a source file starts a part: the failed check, go-sing's log window, sing-box's log and so on.
        if not parts or re.match(r"\s+\w+\.go:\d+: ", line):
            parts.append([])
        parts[-1].append(line[:600] if not parts[-1] else line[:300])
    if room is not None:
        parts = fitted(parts, room - len(title.encode()) - 1)
    print(title)
    for part in parts:
        print("\n".join(part))
    return 0


def notes_beside(path, name):
    try:
        with open(os.path.join(os.path.dirname(path), name), encoding="utf-8") as notes:
            return [line.strip() for line in notes if line.strip()]
    except OSError:
        return []


def done(results):
    # A test with a result stands for its subtests; one without is run again for those of them that have none.
    for name in sorted(results):
        if not any(name.startswith(other + "/") for other in results):
            print(name)


if __name__ == "__main__":
    if len(sys.argv) == 3 and sys.argv[1] == "--done":
        done(results_in(sys.argv[2]))
    elif len(sys.argv) in (4, 5) and sys.argv[1] == "--failure" and sys.argv[2].isdigit() and int(sys.argv[2]) > 0:
        sys.exit(failure(sys.argv[3], int(sys.argv[2]), int(sys.argv[4]) if len(sys.argv) == 5 else None))
    elif len(sys.argv) == 2:
        summarise(results_in(sys.argv[1]), notes_beside(sys.argv[1], "restarts.txt"), notes_beside(sys.argv[1], "stopped.txt"),
                  notes_in(sys.argv[1]))
    else:
        print(__doc__, file=sys.stderr)
        sys.exit(2)
