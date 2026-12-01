#!/usr/bin/env python3
"""Compatibility shim for the native adpm build command."""

import os
import sys


def main():
    argv = ["adpm", "build", *sys.argv[1:]]
    try:
        os.execvp(argv[0], argv)
    except OSError as exc:
        print(f"adpm build: {exc}", file=sys.stderr)
        return 127
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
