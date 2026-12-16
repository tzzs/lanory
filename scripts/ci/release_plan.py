"""Select the build version and release trigger without repository write access."""

from pathlib import Path
import os
import re
import subprocess

NUMBER = r"(?:0|[1-9][0-9]*)"
STABLE = rf"{NUMBER}\.{NUMBER}\.{NUMBER}"
TAG = rf"v({STABLE})(-(?:alpha|beta|rc)\.{NUMBER})?"


def plan(event, ref, current, previous):
    if not re.fullmatch(STABLE, current):
        raise ValueError("VERSION must contain a stable version such as 0.1.7")
    if ref.startswith("refs/tags/"):
        tag = ref.removeprefix("refs/tags/")
        match = re.fullmatch(TAG, tag)
        if not match:
            raise ValueError("expected a SemVer tag such as v0.1.7 or v0.1.8-rc.1")
        return tag[1:], event == "push", bool(match[2])
    bump = previous is not None and previous != current
    if bump and tuple(map(int, current.split("."))) <= tuple(map(int, previous.split("."))):
        raise ValueError("VERSION must increase")
    return current, bump and event == "push" and ref == "refs/heads/main", False


def main():
    event = os.environ["GITHUB_EVENT_NAME"]
    ref = os.environ["GITHUB_REF"]
    base = os.environ.get("BASE_SHA")
    previous = None
    if base and base != "0" * 40 and not ref.startswith("refs/tags/"):
        # Fail if history is missing. Introducing VERSION establishes a baseline.
        if subprocess.check_output(["git", "ls-tree", base, "--", "VERSION"]):
            previous = subprocess.check_output(["git", "show", base + ":VERSION"], text=True).strip()
    version, publish, prerelease = plan(event, ref, Path("VERSION").read_text().strip(), previous)
    if publish and ref.startswith("refs/tags/"):
        subprocess.run(["git", "merge-base", "--is-ancestor", "HEAD", "origin/main"], check=True)
    print(f"version={version}")
    print(f"publish={str(publish).lower()}")
    print(f"prerelease={str(prerelease).lower()}")


if __name__ == "__main__":
    main()
