import os
import subprocess
import sys
from pathlib import Path


def main():
    suffixes = tuple(sys.argv[1].split(","))
    command = sys.argv[2:]
    listing = subprocess.check_output(
        ["git", "ls-files", "--cached", "--others", "--exclude-standard", "-z"]
    )
    generated = set(Path(".prettierignore").read_text().splitlines())
    files = [
        "./" + name
        for name in os.fsdecode(listing).split("\0")
        if name.endswith(suffixes)
        and name not in generated
        and not Path(name).is_symlink()
        and Path(name).is_file()
    ]
    if files:
        sys.exit(subprocess.run([*command, *files]).returncode)


if __name__ == "__main__":
    main()
