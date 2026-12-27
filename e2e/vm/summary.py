#!/usr/bin/env python3
"""Prints which tests passed and which failed, from "go tool test2json" output.

usage: summary.py <test.json>
"""
import json
import sys


def main(path):
    results = {}
    for line in open(path, encoding="utf-8", errors="replace"):
        try:
            event = json.loads(line)
        except ValueError:
            continue
        if event.get("Test") and event.get("Action") in ("pass", "fail", "skip"):
            results[event["Test"]] = event["Action"]
    # A parent test fails whenever a subtest does; only the leaves say what broke.
    leaves = {name: action for name, action in results.items()
              if not any(other.startswith(name + "/") for other in results)}
    for action in ("fail", "skip"):
        for name in sorted(n for n, a in leaves.items() if a == action):
            print(f"{action.upper():5} {name}")
    count = lambda action: sum(1 for a in leaves.values() if a == action)
    print(f"{count('pass')} passed, {count('fail')} failed, {count('skip')} skipped")


if __name__ == "__main__":
    main(sys.argv[1])
