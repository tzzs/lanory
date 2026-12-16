import unittest

from release_plan import plan

MAIN = "refs/heads/main"


class ReleasePlanTests(unittest.TestCase):
    def test_only_an_increase_on_main_publishes(self):
        for event, ref, previous, expected in [
            ("push", MAIN, None, False),
            ("push", MAIN, "0.1.10", False),
            ("pull_request", "refs/pull/4/merge", "0.1.9", False),
            ("workflow_dispatch", MAIN, "0.1.9", False),
            ("push", "refs/heads/other", "0.1.9", False),
            ("push", MAIN, "0.1.9", True),
        ]:
            self.assertEqual(plan(event, ref, "0.1.10", previous), ("0.1.10", expected, False))

    def test_tags(self):
        self.assertEqual(plan("push", "refs/tags/v1.2.3", "1.2.2", None), ("1.2.3", True, False))
        ref = "refs/tags/v1.2.3-rc.1"
        self.assertEqual(plan("push", ref, "1.2.2", None), ("1.2.3-rc.1", True, True))
        self.assertFalse(plan("workflow_dispatch", ref, "1.2.2", None)[1])

    def test_reject_invalid_versions(self):
        for tag in ("v1", "v1.0.01", "v1.2.3-01", "v1.2.3-rc.01", "v1.2.3+build.2", "v1.2.3+bad/path", "v1.2.3\npublish=true"):
            with self.assertRaises(ValueError):
                plan("push", "refs/tags/" + tag, "1.2.2", None)
        for version in ("0.1.9", "0.1.11-rc", "01.2.3", "1.0"):
            with self.assertRaises(ValueError):
                plan("pull_request", "refs/pull/4/merge", version, "0.1.10")
