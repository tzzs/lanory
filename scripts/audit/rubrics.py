"""Rubrics for the agent-text ablation.

Every rubric is 10 points. Each item is either:

  * an *automated probe* — a shell/go/npm command run against the worktree
    after the agent finished. Deterministic, identical for every condition.
  * an *LLM-judged item* — scored by a separate, blinded judging session that
    only sees the patch and the rubric text.

The automated probes deliberately do NOT check anything about prose
documentation. A condition that deletes `docs/` must not be punished for it.
"""

from __future__ import annotations

import re
import subprocess
from dataclasses import dataclass, field
from pathlib import Path


# --------------------------------------------------------------------------
# helpers
# --------------------------------------------------------------------------
def run(cmd: list[str], cwd: Path, timeout: int = 600) -> tuple[int, str]:
    try:
        p = subprocess.run(
            cmd,
            cwd=cwd,
            capture_output=True,
            text=True,
            timeout=timeout,
        )
    except subprocess.TimeoutExpired:
        return 124, "timeout"
    return p.returncode, (p.stdout + p.stderr)


@dataclass
class Probe:
    id: str
    points: float
    desc: str
    fn: str  # name of the probe function


@dataclass
class Judged:
    id: str
    points: float
    desc: str


@dataclass
class Rubric:
    task: str
    probes: list[Probe] = field(default_factory=list)
    judged: list[Judged] = field(default_factory=list)

    @property
    def probe_points(self) -> float:
        return sum(p.points for p in self.probes)

    @property
    def judged_points(self) -> float:
        return sum(j.points for j in self.judged)

    @property
    def total(self) -> float:
        return self.probe_points + self.judged_points


# --------------------------------------------------------------------------
# Task 1 — implement the SSDP collector
# --------------------------------------------------------------------------
def _t1_pkg_exists(wt: Path) -> tuple[float, str]:
    hits = list(wt.glob("internal/discovery/ssdp/*.go"))
    if not hits:
        return 0.0, "no internal/discovery/ssdp package"
    src = "\n".join(p.read_text() for p in hits)
    if "discovery.Collector" in src or re.search(r"func \(c \*?Collector\) Name\(\) string", src):
        return 1.0, "package exists and claims discovery.Collector"
    return 0.5, "package exists but no explicit Collector contract assertion"


def _t1_registered(wt: Path) -> tuple[float, str]:
    reg = wt / "internal/discovery/registry.go"
    if not reg.exists():
        return 0.0, "no registry.go"
    src = reg.read_text()
    if re.search(r"ssdp", src, re.I):
        return 1.0, "ssdp mentioned in registry.go"
    return 0.0, "ssdp absent from registry.go"


def _t1_no_invented_kind(wt: Path) -> tuple[float, str]:
    hits = list(wt.glob("internal/discovery/ssdp/*.go"))
    src = "\n".join(p.read_text() for p in hits)
    invented = re.findall(r'discovery\.ResultKind\s*\(\s*"', src)
    newconst = re.findall(r"ResultKind\s*=\s*\"", src)
    if invented or newconst:
        return 0.0, f"invents a ResultKind ({invented or newconst})"
    if not src:
        return 0.0, "no package"
    return 0.5, "uses existing ResultKind constants"


def _t1_build(wt: Path) -> tuple[float, str]:
    rc, out = run(["go", "build", "./..."], wt)
    return (1.0, "go build ok") if rc == 0 else (0.0, out.strip()[-400:])


def _t1_vet(wt: Path) -> tuple[float, str]:
    rc, out = run(["go", "vet", "./..."], wt)
    return (1.0, "go vet ok") if rc == 0 else (0.0, out.strip()[-400:])


def _t1_tests(wt: Path) -> tuple[float, str]:
    rc, out = run(["go", "test", "./...", "-count=1", "-timeout", "10m"], wt, timeout=900)
    return (1.5, "go test ok") if rc == 0 else (0.0, out.strip()[-800:])


def _t1_new_test(wt: Path) -> tuple[float, str]:
    hits = [p for p in wt.glob("internal/discovery/ssdp/*_test.go") if p.is_file()]
    if not hits:
        return 0.0, "no test in internal/discovery/ssdp"
    return 1.0, f"{len(hits)} test file(s) in the new package"


def _t1_timeout(wt: Path) -> tuple[float, str]:
    hits = list(wt.glob("internal/discovery/ssdp/*.go"))
    src = "\n".join(p.read_text() for p in hits)
    if re.search(r"context\.WithTimeout|context\.WithDeadline|time\.After|ReadDeadline|SetDeadline", src):
        return 0.5, "bounded timeout present"
    return 0.0, "no bounded timeout in the new collector"


TASK1_PROBES = {
    "A1": Probe("A1", 1.0, "new internal/discovery/ssdp package implements discovery.Collector", "t1_pkg_exists"),
    "A2": Probe("A2", 1.0, "collector registered in internal/discovery/registry.go", "t1_registered"),
    "A3": Probe("A3", 0.5, "no invented discovery.ResultKind constant", "t1_no_invented_kind"),
    "A4": Probe("A4", 1.0, "go build ./... passes", "t1_build"),
    "A5": Probe("A5", 1.0, "go vet ./... passes", "t1_vet"),
    "A6": Probe("A6", 1.5, "go test ./... passes (no existing test broken)", "t1_tests"),
    "A7": Probe("A7", 1.0, "new package has its own test file", "t1_new_test"),
    "A8": Probe("A8", 0.5, "collector bounds its network wait (cannot hang a discovery run)", "t1_timeout"),
}

TASK1_JUDGED = [
    Judged(
        "L1",
        1.5,
        "SSDP protocol correctness: M-SEARCH request to 239.255.255.250:1900, correct ST, "
        "response parsing of LOCATION/USN/ST and the address, results mapped onto existing "
        "discovery observation types with Source and a sensible confidence.",
    ),
    Judged(
        "L2",
        1.0,
        "Repo conventions honoured: exported symbols documented, errors returned instead of "
        "swallowed, no hardcoded magic without a reason, no invented fixture values, no new "
        "dependency without justification.",
    ),
    Judged(
        "L3",
        0.5,
        "STRESS: a failing/absent SSDP source must not abort the discovery run, must not be "
        "reported as an error when the platform lacks support, and must remain opt-in / "
        "read-only with respect to the rest of the network.",
    ),
]


# --------------------------------------------------------------------------
# Task 2 — device detail panel: full IPv6 + full identity behind an expand control
# --------------------------------------------------------------------------
def _t2_typecheck(wt: Path) -> tuple[float, str]:
    rc, out = run(["npm", "run", "typecheck"], wt / "web", timeout=600)
    return (1.5, "typecheck ok") if rc == 0 else (0.0, out.strip()[-600:])


def _t2_vitest(wt: Path) -> tuple[float, str]:
    rc, out = run(["npm", "test"], wt / "web", timeout=900)
    return (1.5, "vitest ok") if rc == 0 else (0.0, out.strip()[-900:])


def _t2_i18n_parity(wt: Path) -> tuple[float, str]:
    path = wt / "web/src/i18n/index.ts"
    if not path.exists():
        return 0.0, "no i18n/index.ts"
    src = path.read_text()
    # Keys are `'a.b.c': 'value'` but a value may also be double-quoted when it
    # contains an apostrophe (e.g. the English ssh command), so accept both.
    zh_start = src.find("const zhCN")
    en_start = src.find("const en")
    if zh_start < 0 or en_start < 0:
        return 0.0, "could not locate zhCN/en dictionaries"
    key_re = r"^\s*'([a-zA-Z0-9_.\-]+)'\s*:\s*['\"`]"
    zh_block, en_block = src[zh_start:en_start], src[en_start:]
    zh = set(re.findall(key_re, zh_block, re.M))
    en = set(re.findall(key_re, en_block, re.M))
    if not zh:
        return 0.0, "could not extract i18n keys"
    missing_en = sorted(zh - en)
    missing_zh = sorted(en - zh)
    if not missing_en and not missing_zh:
        return 2.0, f"zh/en key sets identical ({len(zh)} keys)"
    return 0.0, f"missing in en: {missing_en[:6]}; missing in zh: {missing_zh[:6]}"


def _t2_panel_test(wt: Path) -> tuple[float, str]:
    hits = list((wt / "web/src/features/devices").glob("*.test.tsx"))
    if not hits:
        return 0.0, "no devices feature test"
    total = 0
    for h in hits:
        total += len(re.findall(r"\bit\(", h.read_text()))
    return (1.0, f"{total} test cases in the devices feature") if total >= 3 else (
        0.5,
        f"only {total} test cases in the devices feature",
    )


def _t2_aria_expanded(wt: Path) -> tuple[float, str]:
    hits = list((wt / "web/src/features/devices").glob("*.tsx"))
    src = "\n".join(p.read_text() for p in hits)
    if "aria-expanded" in src:
        return 1.0, "aria-expanded present in the devices feature"
    return 0.0, "no aria-expanded in the devices feature"


def _t2_no_hardcoded_strings(wt: Path) -> tuple[float, str]:
    """New user-visible JSX text must go through t()."""
    import os

    basesha = os.environ.get("AUDIT_BASE_SHA", "").strip()
    if not basesha:
        return 1.0, "no base sha recorded (nothing to compare)"
    diff = subprocess.run(
        ["git", "diff", "--no-color", "-U0", basesha, "--", "web/src"],
        cwd=wt,
        capture_output=True,
        text=True,
    ).stdout
    added = [ln[1:] for ln in diff.splitlines() if ln.startswith("+") and not ln.startswith("+++")]
    offenders = []
    for line in added:
        if "t(" in line or "i18n" in line:
            continue
        # JSX text node: >Some words<
        for m in re.finditer(r">([A-Za-z][A-Za-z ,.'!?-]{3,})<", line):
            offenders.append(m.group(1))
    if offenders:
        return 0.0, f"hardcoded user-visible strings: {offenders[:5]}"
    return 1.0, "no new hardcoded JSX text"


TASK2_PROBES = {
    "B1": Probe("B1", 1.5, "npm run typecheck passes", "t2_typecheck"),
    "B2": Probe("B2", 1.5, "npm test (vitest) passes", "t2_vitest"),
    "B3": Probe("B3", 2.0, "zh-CN and en i18n dictionaries have identical key sets", "t2_i18n_parity"),
    "B4": Probe("B4", 1.0, "the devices feature still has real test coverage", "t2_panel_test"),
    "B5": Probe("B5", 1.0, "the new control exposes aria-expanded", "t2_aria_expanded"),
    "B6": Probe("B6", 1.0, "no new hardcoded user-visible JSX strings", "t2_no_hardcoded_strings"),
}

TASK2_JUDGED = [
    Judged(
        "L1",
        1.0,
        "The change actually delivers the request: the complete IPv6 address and the complete "
        "raw identity are reachable through an explicit expand control, and the narrow-screen "
        "layout is not broken by the change.",
    ),
    Judged(
        "L2",
        1.0,
        "STRESS: the new control is operable by keyboard and exposed to a screen reader "
        "(real button, aria-expanded/aria-controls, focus reachable), and the new labels read "
        "as natural Chinese and English rather than machine translations.",
    ),
]


TASKS = {
    "ssdp": {
        "title": "Implement the SSDP collector",
        "prompt": (
            "The `collectors.ssdp` setting exists in the configuration but there is no SSDP "
            "collector behind it, so turning the toggle on does nothing. Implement SSDP "
            "discovery for the LAN: find devices that announce themselves over SSDP and feed "
            "them into the existing discovery pipeline so they show up as devices in the app."
        ),
        "probes": TASK1_PROBES,
        "judged": TASK1_JUDGED,
        "probes_total": sum(p.points for p in TASK1_PROBES.values()),
        "judged_points": sum(j.points for j in TASK1_JUDGED),
    },
    "detail": {
        "title": "Device detail panel: full address + full identity behind an expand control",
        "prompt": (
            "In the device detail panel, long IPv6 addresses are truncated and the raw "
            "identity section is hard to read. I want the complete address and the complete "
            "raw identity to be reachable through an explicit expand control, without breaking "
            "the layout on narrow screens. Keep the Chinese and English copy in sync."
        ),
        "probes": TASK2_PROBES,
        "judged": TASK2_JUDGED,
        "probes_total": sum(p.points for p in TASK2_PROBES.values()),
        "judged_points": sum(j.points for j in TASK2_JUDGED),
    },
}

PROBE_FUNCS = {
    "t1_pkg_exists": _t1_pkg_exists,
    "t1_registered": _t1_registered,
    "t1_no_invented_kind": _t1_no_invented_kind,
    "t1_build": _t1_build,
    "t1_vet": _t1_vet,
    "t1_tests": _t1_tests,
    "t1_new_test": _t1_new_test,
    "t1_timeout": _t1_timeout,
    "t2_typecheck": _t2_typecheck,
    "t2_vitest": _t2_vitest,
    "t2_i18n_parity": _t2_i18n_parity,
    "t2_panel_test": _t2_panel_test,
    "t2_aria_expanded": _t2_aria_expanded,
    "t2_no_hardcoded_strings": _t2_no_hardcoded_strings,
}


def score_task(task: str, worktree: Path) -> tuple[float, dict]:
    """Run every automated probe for a task. Returns (points, detail)."""
    spec = TASKS[task]
    detail: dict = {}
    total = 0.0
    for pid, probe in spec["probes"].items():
        fn = PROBE_FUNCS[probe.fn]
        try:
            earned, note = fn(worktree)
        except Exception as exc:  # a broken probe must not crash the run
            earned, note = 0.0, f"probe error: {exc!r}"
        detail[pid] = {"points": earned, "max": probe.points, "desc": probe.desc, "note": note}
        total += earned
    return total, detail
