"""Run the workflow shell with synthetic events and a local gh stand-in."""

import json
import os
from pathlib import Path
import subprocess
import tempfile
import textwrap
import unittest

WORKFLOWS = Path(__file__).resolve().parents[2] / ".github/workflows"


def step(workflow, name):
    body = (WORKFLOWS / workflow).read_text().split("- name: " + name, 1)[1].split("run: |\n", 1)[1]
    return textwrap.dedent("\n".join(take_indented(body.splitlines())))


def take_indented(lines):
    for line in lines:
        if line.strip() and not line.startswith("          "):
            break
        yield line


FAKE_GH = """#!/bin/bash
set -eu
echo "$*" >> requests
case "$*" in
  "api "*"/issues/"*) cat issue.json ;;
  "api "*"/git/ref/tags/"*) [[ $CASE != fresh ]] ;;
  "api "*"git/refs "*) [[ "$*" == *"sha=$GITHUB_SHA"* ]] ;;
  "api "*"/commits/refs/tags/"*) if [[ $CASE == conflict ]]; then echo other; else echo "$GITHUB_SHA"; fi ;;
  "release view"*"--jq .databaseId") echo 17 ;;
  "release view"*)
    case "$CASE" in
      published) echo '{"isDraft":false}' ;;
      other) echo '{"isDraft":true,"body":"maintainer draft"}' ;;
      resume) echo '{"isDraft":true,"body":"<!-- lanory-ci:abc123 -->"}' ;;
      *) exit 1 ;;
    esac ;;
  "release create"*) [[ "$*" == *"--draft"* ]] ;;
  "release upload"*) cp "${!#}" remote/ ;;
  "release edit"*) [[ "$*" == *"--draft=false"* ]] ;;
  "api "*"releases/17/assets"*digest*)
    (cd remote; sha256sum -- *)
    if [[ $CASE == corrupt ]]; then echo "unexpected"; fi ;;
  "api "*"releases/17/assets"*) ls remote ;;
  *) exit 99 ;;
esac
"""


class WorkflowTests(unittest.TestCase):
    def setUp(self):
        d = tempfile.TemporaryDirectory()
        self.addCleanup(d.cleanup)
        self.root = Path(d.name)
        gh = self.root / "gh"
        gh.write_text(FAKE_GH)
        gh.chmod(0o700)

    def invoke(self, script, **kwargs):
        env = dict(PATH=str(self.root) + os.pathsep + os.environ["PATH"],
                   GITHUB_REPOSITORY="example/test", GITHUB_REF="refs/heads/main",
                   GITHUB_SHA="abc123", TAG="v0.2.0", PRERELEASE="false",
                   GITHUB_OUTPUT="output", **kwargs)
        return subprocess.run(["bash", "-eo", "pipefail", "-c", script],
                              cwd=self.root, env=env, capture_output=True, text=True)

    def test_approval(self):
        script = step("develop.yml", "Require an approved open issue")
        issue = dict(state="open", body="Test change", updated_at="now",
                     labels=[{"name": "lanory:develop"}], assignees=[])
        for change in [{}, {"body": " "}, {"state": "closed"}, {"labels": []},
                       {"updated_at": "later"}, {"pull_request": {}},
                       {"assignees": [{"login": "copilot-swe-agent[bot]"}]}]:
            with self.subTest(change=change):
                (self.root / "issue.json").write_text(json.dumps(issue | change))
                result = self.invoke(script, ISSUE="42", LABELED="true", EVENT_REVISION="now")
                self.assertEqual(result.returncode == 0, not change, result.stderr)
        self.assertEqual((self.root / "output").read_text(), "revision=now\n")

    def test_incomplete_download_never_tags(self):
        script = step("ci.yml", "Verify assets and publish")
        (self.root / "test.ipk").write_text("IPK")
        (self.root / "test.apk").write_text("APK")
        subprocess.run(["bash", "-ec", "sha256sum -- *.ipk *.apk > SHA256SUMS"],
                       cwd=self.root, check=True)
        for extra in ("extra.apk", "extra.ipk"):
            with self.subTest(extra=extra):
                (self.root / extra).write_text("extra")
                self.assertNotEqual(self.invoke(script, CASE="fresh").returncode, 0)
                (self.root / extra).unlink()
        (self.root / "test.apk").unlink()
        self.assertNotEqual(self.invoke(script, CASE="fresh").returncode, 0)
        self.assertFalse((self.root / "requests").exists())

    def test_publish(self):
        script = step("ci.yml", "Verify assets and publish")
        for i in range(10):
            (self.root / (str(i) + (".apk" if i < 5 else ".ipk"))).write_text(str(i))
        subprocess.run(["bash", "-ec", "sha256sum -- *.ipk *.apk > SHA256SUMS"],
                       cwd=self.root, check=True)
        remote = self.root / "remote"
        remote.mkdir()
        for case in ("conflict", "published", "other", "fresh", "resume", "corrupt"):
            with self.subTest(case=case):
                if case == "resume":
                    (remote / "1.apk").unlink()
                log = self.root / "requests"
                log.write_text("")
                result = self.invoke(script, CASE=case)
                calls = log.read_text()
                self.assertEqual(result.returncode == 0, case in ("fresh", "resume", "published"), result)
                self.assertEqual("release edit" in calls, case in ("fresh", "resume"), calls)
                if case == "resume":
                    self.assertEqual(calls.count("release upload"), 1, calls)
