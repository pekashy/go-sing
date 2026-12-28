#!/usr/bin/env python3
"""Prints which tests passed and which failed, from "go tool test2json" output.

usage: summary.py <test.json>
       summary.py --done <test.json>       the tests that need not run again, one name a line
       summary.py --failures <test.json>   each failed test with the first lines that it wrote

A run that went on in a fresh machine has the output of every part in the file; a
test's last result counts. Beside the file, restarts.txt says why each fresh
machine was needed, and stopped.txt why the rest of the tests did not run.
"""
import json
import os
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


def summarise(results, restarts, stopped):
    leaves = leaves_of(results)
    for action in ("fail", "skip"):
        for name in sorted(n for n, a in leaves.items() if a == action):
            print(f"{action.upper():5} {name}")
    for reason in restarts:
        print(f"FRESH MACHINE  {reason}")
    for reason in stopped:
        print(f"STOPPED EARLY  {reason}")
    count = lambda action: sum(1 for a in leaves.values() if a == action)
    machines = f", {len(restarts)} fresh machine(s) needed" if restarts else ""
    early = ", stopped early" if stopped else ""
    print(f"{count('pass')} passed, {count('fail')} failed, {count('skip')} skipped{machines}{early}")


def failures(path, tests=10, lines=8):
    wrote = {}
    for event in events_in(path):
        if event.get("Action") == "run":
            # A test that ran again in a fresh machine counts with what it wrote there.
            wrote[event["Test"]] = []
        elif event.get("Action") == "output":
            wrote.setdefault(event["Test"], []).append(event.get("Output", ""))
    failed = sorted(name for name, action in leaves_of(results_in(path)).items() if action == "fail")
    for name in failed[:tests]:
        print(f"FAIL  {name}")
        said = [line.rstrip() for line in wrote.get(name, [])
                if line.strip() and not line.lstrip("\x16 \t").startswith(("=== ", "--- "))]
        # A test says first what it expected; what follows is its report of go-sing's state, which the log has in full.
        for line in said[:lines]:
            print(line[:300])
    if len(failed) > tests:
        print(f"and {len(failed) - tests} more failed tests")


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
    elif len(sys.argv) == 3 and sys.argv[1] == "--failures":
        failures(sys.argv[2])
    elif len(sys.argv) == 2:
        summarise(results_in(sys.argv[1]), notes_beside(sys.argv[1], "restarts.txt"), notes_beside(sys.argv[1], "stopped.txt"))
    else:
        print(__doc__, file=sys.stderr)
        sys.exit(2)
