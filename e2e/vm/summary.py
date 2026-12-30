#!/usr/bin/env python3
"""Prints which tests passed and which failed, from "go tool test2json" output.

usage: summary.py <test.json>
       summary.py --done <test.json>          the tests that need not run again, one name a line
       summary.py --failure <n> <test.json> [bytes]   what the n-th test that failed wrote, cut to fit that many bytes;
                                                      exit code 3 when fewer tests failed
       summary.py --cut-short <part.json> <reason>    fails the test that was under way when the test program was
                                                      ended, and prints its name; exit code 3 when none was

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
    # A failed test's report has its notes already, and the counts below the notes have to fit into an annotation with them.
    for note in fitted([[f"NOTE  {name}: {note}"] for name, note in notes if leaves.get(name) != "fail"], 2400):
        print(note[0])
    for reason in restarts:
        print(f"FRESH MACHINE  {reason}")
    for reason in stopped:
        print(f"STOPPED EARLY  {reason}")
    count = lambda action: sum(1 for a in leaves.values() if a == action)
    machines = f", {len(restarts)} fresh machine(s) needed" if restarts else ""
    early = ", stopped early" if stopped else ""
    print(f"{count('pass')} passed, {count('fail')} failed, {count('skip')} skipped{machines}{early}")


def size(line):
    return len(line.encode()) + 1


def cut(line, room):
    return line.encode()[:max(room - 5, 0)].decode(errors="ignore") + " ..."


def fitted(parts, room):
    most = max(room // 100, 1)
    if len(parts) > most and sum(size(line) for part in parts for line in part) > room:
        # A part says nothing in under a hundred bytes, so the last parts give way to the first.
        parts = parts[:most - 1] + [[f"... ({len(parts) - most + 1} more left out)"]]
    # A log says at its end what went wrong, so a part that is too long for its share of the bytes loses its middle.
    parts, sizes = list(parts), [sum(size(line) for line in part) for part in parts]
    share, waiting = room, sorted(range(len(parts)), key=lambda i: sizes[i])
    while waiting:
        # What a short part leaves of its share goes to the longer ones.
        share = room // len(waiting)
        if sizes[waiting[0]] > share:
            break
        room -= sizes[waiting.pop(0)]
    for i in waiting:
        first, rest, kept = parts[i][0], parts[i][1:], []
        mark = 40 if rest else 0
        if size(first) > share - mark:
            first = cut(first, share - mark)
        left = share - size(first) - mark
        while rest and left >= size(rest[-1]):
            left -= size(rest[-1])
            kept.insert(0, rest.pop())
        if rest and left >= 40:
            kept.insert(0, cut(rest.pop(), left))
        parts[i] = [first] + ([f"        ... ({len(rest)} lines left out)"] if rest else []) + kept
    return parts


def failure(path, n, room=None):
    # In the order in which the tests ran, so that the failure that others followed from is among the first.
    failed = [name for name, action in leaves_of(results_in(path)).items() if action == "fail"]
    if n > len(failed):
        return 3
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
        parts[-1].append(line if room is None else line[:300 if parts[-1] else 600])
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


def cut_short(path, reason):
    # The test that started last and has no result was under way. A failure gives it a result, as the test program's
    # guard against a stuck test does, so that a fresh machine goes on after it.
    started, ended = [], set()
    for event in events_in(path):
        if event.get("Action") == "run":
            started.append(event["Test"])
        elif event.get("Action") in ("pass", "fail", "skip"):
            ended.add(event["Test"])
    unfinished = [name for name in started if name not in ended]
    if not unfinished:
        return 3
    name = unfinished[-1]
    with open(path, "a", encoding="utf-8") as events:
        events.write(json.dumps({"Action": "output", "Test": name, "Output": f"    {reason}\n"}) + "\n")
        events.write(json.dumps({"Action": "fail", "Test": name}) + "\n")
    print(name)
    return 0


def done(results):
    # A test with a result stands for its subtests; one without is run again for those of them that have none.
    for name in sorted(results):
        if not any(name.startswith(other + "/") for other in results):
            print(name)


if __name__ == "__main__":
    if len(sys.argv) == 3 and sys.argv[1] == "--done":
        done(results_in(sys.argv[2]))
    elif len(sys.argv) in (4, 5) and sys.argv[1] == "--failure" and all(n.isdigit() for n in sys.argv[2:3] + sys.argv[4:]) and int(sys.argv[2]) > 0:
        sys.exit(failure(sys.argv[3], int(sys.argv[2]), int(sys.argv[4]) if len(sys.argv) == 5 else None))
    elif len(sys.argv) == 4 and sys.argv[1] == "--cut-short":
        sys.exit(cut_short(sys.argv[2], sys.argv[3]))
    elif len(sys.argv) == 2:
        summarise(results_in(sys.argv[1]), notes_beside(sys.argv[1], "restarts.txt"), notes_beside(sys.argv[1], "stopped.txt"),
                  notes_in(sys.argv[1]))
    else:
        print(__doc__, file=sys.stderr)
        sys.exit(2)
