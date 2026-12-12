#!/usr/bin/env python3
"""Print a greeting: Hello, <name> (default: world)."""
import sys


def main():
    name = sys.argv[1] if len(sys.argv) > 1 else "world"
    print(f"Hello, {name}")


if __name__ == "__main__":
    main()