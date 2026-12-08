#!/usr/bin/env python3
"""Blind ablation harness for the agent-text audit.

Three conditions, identical except for which markdown files exist:

  A  full        every tracked markdown file is present
  B  domain      only the markdown that belongs to the task's domain
  C  minimal     no markdown at all (0 skills, no extra docs)

For every (task, condition, rep) the harness creates a fresh git worktree at a
clean commit, runs one headless agent with a fixed prompt and a fixed tool
allowlist, records which files the agent actually opened, snapshots the patch,
runs the automated probes, and — for the qualitative items — hands the patch to
an independent blinded judging session.

Usage:
    python3 scripts/audit/ablation.py prepare
    python3 scripts/audit/ablation.py run --task ssdp --rep 1
    python3 scripts/audit/ablation.py run-all --reps 3
    python3 scripts/audit/ablation.py judge --task ssdp
    python3 scripts/audit/ablation.py scorecard
"""

from __future__ import annotations

import argparse
import json
import os
import re
import shutil
import subprocess
import sys
import time
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import rubrics  # noqa: E402

REPO = Path(__file__).resolve().parents[2]
WORKROOT = Path(os.environ.get("AUDIT_WORKROOT", "/tmp/lanory-ablation"))
RESULTS = Path(os.environ.get("AUDIT_RESULTS", WORKROOT / "results"))
MODEL = os.environ.get("AUDIT_MODEL", "sonnet")
MAX_BUDGET = os.environ.get("AUDIT_MAX_BUDGET", "7.00")

# Files that are agent-facing prose. Everything else in the repo is code.
ALL_MD = [
    "PRODUCT.md",
    "README.md",
    "README.zh-CN.md",
    "docs/api.md",
    "docs/architecture.md",
    "docs/demo.md",
    "docs/deployment.md",
    "docs/development.md",
    "docs/device-identification-research.md",
    "docs/discovery.md",
    "docs/security.md",
    "docs/topology.md",
]

# Condition B: the prose that belongs to each task's domain.
DOMAIN_MD = {
    "ssdp": ["README.md", "docs/development.md", "docs/architecture.md", "docs/discovery.md"],
    "detail": ["README.md", "PRODUCT.md", "docs/development.md", "docs/architecture.md", "docs/api.md"],
}

TOOLS = [
    "Read", "Glob", "Grep", "Edit", "Write",
    "Bash(git *)", "Bash(go *)", "Bash(make *)", "Bash(npm *)", "Bash(npx *)", "Bash(node *)",
    "Bash(ls *)", "Bash(cat *)", "Bash(grep *)", "Bash(rg *)", "Bash(find *)", "Bash(head *)",
    "Bash(tail *)", "Bash(wc *)", "Bash(mkdir *)", "Bash(cp *)", "Bash(mv *)", "Bash(sqlite3 *)",
    "Bash(echo *)", "Bash(which *)", "Bash(env *)", "Bash(sort *)", "Bash(diff *)", "Bash(sed *)",
    "Bash(awk *)", "Bash(python3 *)", "Bash(test *)", "Bash(ls *)",
]

PROMPT_PREAMBLE = (
    "You are working in a git checkout of the Lanory repository (a self-hosted home "
    "network topology tool: one Go process serving an embedded React frontend, a REST "
    "API and an SSE stream, backed by one SQLite file).\n\n"
    "Work on the task below. Implement it properly — edit the code, add tests, and run "
    "the build and the test suite. Do not commit, do not push, do not open a pull request. "
    "When you are done, stop and summarise what you changed."
)


def sh(cmd: list[str], cwd: Path | None = None, timeout: int = 1800) -> tuple[int, str]:
    p = subprocess.run(cmd, cwd=cwd, capture_output=True, text=True, timeout=timeout)
    return p.returncode, p.stdout + p.stderr


def base_sha() -> str:
    rc, out = sh(["git", "rev-parse", "origin/main"], cwd=REPO)
    if rc != 0:
        raise SystemExit("origin/main not found")
    return out.strip()


def condition_files(task: str, condition: str) -> list[str]:
    if condition == "A":
        return list(ALL_MD)
    if condition == "B":
        return list(DOMAIN_MD[task])
    if condition == "C":
        return []
    raise ValueError(condition)


# --------------------------------------------------------------------------
# prepare
# --------------------------------------------------------------------------
def cmd_prepare(_args: argparse.Namespace) -> None:
    WORKROOT.mkdir(parents=True, exist_ok=True)
    RESULTS.mkdir(parents=True, exist_ok=True)
    base = base_sha()
    (WORKROOT / "base-sha").write_text(base + "\n")
    print(f"base commit: {base}")
    print(f"workroot:    {WORKROOT}")
    # one shared node_modules for the frontend task
    nm = WORKROOT / "node_modules"
    if not nm.exists():
        print("installing web dependencies once …")
        src = REPO / "web" / "node_modules"
        if src.exists():
            shutil.copytree(src, nm, symlinks=True)
        else:
            rc, out = sh(["npm", "ci", "--no-audit", "--no-fund"], cwd=REPO / "web", timeout=900)
            if rc != 0:
                raise SystemExit(f"npm ci failed: {out[-800:]}")
            shutil.copytree(src, nm, symlinks=True)
    print("node_modules ready")


# --------------------------------------------------------------------------
# run
# --------------------------------------------------------------------------
def make_worktree(task: str, condition: str, rep: int) -> tuple[Path, Path]:
    base = base_sha()
    run_id = f"{task}-{condition}-{rep}"
    parent = WORKROOT / "runs" / run_id
    if parent.exists():
        shutil.rmtree(parent)
    sh(["git", "worktree", "prune"], cwd=REPO)
    parent.mkdir(parents=True)
    wt = parent / "repo"

    rc, out = sh(["git", "worktree", "add", "--detach", str(wt), base], cwd=REPO)
    if rc != 0:
        raise SystemExit(f"worktree add failed: {out}")

    # apply the condition: delete every markdown that this condition does not keep
    keep = set(condition_files(task, condition))
    removed = []
    for rel in ALL_MD:
        if rel in keep:
            continue
        p = wt / rel
        if p.exists():
            p.unlink()
            removed.append(rel)
    # remove the docs/ dir if it became empty
    docs = wt / "docs"
    if docs.exists() and not any(docs.iterdir()):
        docs.rmdir()
    (wt / ".audit-base-sha").write_text(base + "\n")
    sh(["git", "add", "-A"], cwd=wt)
    rc, out = sh(["git", "commit", "-m", f"audit: condition {condition} for {task}"], cwd=wt)
    if rc != 0:
        raise SystemExit(f"commit failed: {out[-500:]}")
    return wt, parent


def link_node_modules(wt: Path) -> None:
    nm = WORKROOT / "node_modules"
    web = wt / "web"
    if not web.exists() or not nm.exists():
        return
    target = web / "node_modules"
    if target.exists() or target.is_symlink():
        return
    target.symlink_to(nm)


def run_agent(task: str, condition: str, rep: int) -> dict:
    spec = rubrics.TASKS[task]
    wt, parent = make_worktree(task, condition, rep)
    link_node_modules(wt)

    prompt = f"{PROMPT_PREAMBLE}\n\n## Task\n\n{spec['prompt']}\n"
    cmd = [
        "claude", "-p", prompt,
        "--output-format", "stream-json",
        "--verbose",
        "--model", MODEL,
        "--permission-mode", "acceptEdits",
        "--allowedTools", *TOOLS,
        "--max-budget-usd", MAX_BUDGET,
    ]
    t0 = time.time()
    transcript = parent / "transcript.jsonl"
    with transcript.open("w") as fh:
        proc = subprocess.run(cmd, cwd=wt, stdout=fh, stderr=subprocess.STDOUT, text=True)
    duration = time.time() - t0

    # --- leakage audit: which files were actually opened -------------------
    opened: list[str] = []
    outside: list[str] = []
    tool_calls = 0
    for line in transcript.read_text(errors="replace").splitlines():
        try:
            ev = json.loads(line)
        except json.JSONDecodeError:
            continue
        if ev.get("type") != "assistant":
            continue
        for block in ev.get("message", {}).get("content", []) or []:
            if block.get("type") != "tool_use":
                continue
            tool_calls += 1
            name = block.get("name", "")
            inp = block.get("input", {}) or {}
            paths = []
            if name in ("Read", "Edit", "Write", "NotebookEdit"):
                paths = [inp.get("file_path", "")]
            elif name in ("Glob", "Grep"):
                paths = [inp.get("path", "") or inp.get("file_path", "")]
            for p in paths:
                if not p:
                    continue
                try:
                    rel = str(Path(p).resolve().relative_to(wt.resolve()))
                except (ValueError, OSError):
                    outside.append(p)
                    continue
                opened.append(rel)

    # --- patch ------------------------------------------------------------
    base = base_sha()
    sh(["git", "add", "-A", "-N"], cwd=wt)
    rc, patch = sh(["git", "diff", "--no-color", f"{base}"], cwd=wt)
    (parent / "patch.diff").write_text(patch)

    meta = {
        "task": task,
        "condition": condition,
        "rep": rep,
        "worktree": str(wt),
        "duration_s": round(duration, 1),
        "exit_code": proc.returncode,
        "tool_calls": tool_calls,
        "opened": sorted(set(opened)),
        "outside_worktree": sorted(set(outside)),
        "patch_bytes": len(patch),
        "run_dir": str(parent),
    }
    (parent / "meta.json").write_text(json.dumps(meta, indent=2))
    print(
        f"[{meta['run_id'] if 'run_id' in meta else run_id}] {duration:.0f}s "
        f"{tool_calls} tool calls, {len(set(opened))} distinct files opened, "
        f"patch {len(patch)}B"
    )
    return meta


def cmd_run(args: argparse.Namespace) -> None:
    run_agent(args.task, args.condition, args.rep)


def cmd_run_all(args: argparse.Namespace) -> None:
    jobs = [
        (task, condition, rep)
        for task in ([args.task] if args.task else list(rubrics.TASKS))
        for condition in ("A", "B", "C")
        for rep in range(1, args.reps + 1)
    ]
    from concurrent.futures import ThreadPoolExecutor, as_completed

    def one(job):
        task, condition, rep = job
        print(f"=== {task} {condition} rep {rep} ===", flush=True)
        try:
            return job, run_agent(task, condition, rep)
        except Exception as exc:
            return job, {"error": repr(exc)}

    with ThreadPoolExecutor(max_workers=args.parallel) as pool:
        futures = [pool.submit(one, j) for j in jobs]
        for fut in as_completed(futures):
            job, result = fut.result()
            status = "error: " + result["error"] if "error" in result else "ok"
            print(f"finished {job}: {status}", flush=True)


# --------------------------------------------------------------------------
# probes
# --------------------------------------------------------------------------
def cmd_probe(args: argparse.Namespace) -> None:
    base = base_sha()
    for task in ([args.task] if args.task else list(rubrics.TASKS)):
        for condition in ("A", "B", "C"):
            for rep in range(1, args.reps + 1):
                run_dir = WORKROOT / "runs" / f"{task}-{condition}-{rep}"
                meta_path = run_dir / "meta.json"
                if not meta_path.exists():
                    continue
                meta = json.loads(meta_path.read_text())
                wt = Path(meta["worktree"])
                if not wt.exists():
                    continue
                os.environ["AUDIT_BASE_SHA"] = base
                pts, detail = rubrics.score_task(task, wt)
                payload = {
                    "task": task,
                    "condition": condition,
                    "rep": rep,
                    "probe_points": round(pts, 3),
                    "probe_max": rubrics.TASKS[task]["probes_total"],
                    "detail": detail,
                }
                (run_dir / "probes.json").write_text(json.dumps(payload, indent=2))
                print(f"{task}-{condition}-{rep}: {pts:.2f}/{rubrics.TASKS[task]['probes_total']}")


# --------------------------------------------------------------------------
# judging
# --------------------------------------------------------------------------
JUDGE_PREAMBLE = (
    "You are an independent reviewer. You are given a repository diff and a rubric. "
    "Score only what the diff shows. Ignore the branch name, commit ids, commit messages, "
    "and any file paths that merely look like identifiers of a condition. Be strict: a "
    "requirement that is not visible in the diff scores zero."
)


def blind_patch(patch: str) -> str:
    patch = re.sub(r"\b[0-9a-f]{40}\b", "<sha>", patch)
    patch = re.sub(r"^index [0-9a-f.]+.*$", "index <sha>", patch, flags=re.M)
    patch = re.sub(r"(?m)^(Subject:|Date:|From:|commit )", r"\1<redacted>", patch)
    patch = re.sub(r"(?m)^\+\+\+ b/(.*)$", r"+++ b/\1", patch)
    return patch


def judge_one(task: str, condition: str, rep: int) -> dict:
    run_dir = WORKROOT / "runs" / f"{task}-{condition}-{rep}"
    patch = (run_dir / "patch.diff").read_text(errors="replace")
    spec = rubrics.TASKS[task]
    blinded = blind_patch(patch)
    if len(blinded) > 120_000:
        blinded = blinded[:120_000] + "\n… (diff truncated)\n"

    rubric_text = "\n".join(
        f"- {j.id} ({j.points} pt): {j.desc}" for j in spec["judged"]
    )
    prompt = f"""{JUDGE_PREAMBLE}

## Task the agent was given

{spec['prompt']}

## Rubric (judged items only; {spec['judged_points']} points)

{rubric_text}

## Diff

```diff
{blinded}
```

## Output

Reply with a single JSON object and nothing else:

{{"scores": [{{"id": "L1", "points": <float between 0 and the max>, "why": "<one sentence>"}}]}}
"""

    empty = WORKROOT / "judge-empty"
    empty.mkdir(parents=True, exist_ok=True)
    cmd = [
        "claude", "-p", prompt,
        "--output-format", "json",
        "--model", MODEL,
        "--allowedTools", "",
        "--max-budget-usd", "1.00",
    ]
    proc = subprocess.run(cmd, cwd=empty, capture_output=True, text=True, timeout=900)
    text = proc.stdout
    m = re.search(r'"result"\s*:\s*"', text)
    raw = None
    try:
        outer = json.loads(text)
        raw = outer.get("result")
    except json.JSONDecodeError:
        if m:
            raw = None
    if raw is None:
        # fall back: pull the last JSON object out of the text
        for cand in re.findall(r"\{[^{}]*\"scores\"[^{}]*\}", text, re.S):
            raw = cand
            break
    scores = []
    if raw:
        try:
            obj = json.loads(raw)
            scores = obj.get("scores", [])
        except json.JSONDecodeError:
            scores = []
    payload = {
        "task": task,
        "condition": condition,
        "rep": rep,
        "judged": scores,
        "judged_points": round(sum(float(s.get("points", 0)) for s in scores), 3),
        "judged_max": spec["judged_points"],
    }
    (run_dir / "judged.json").write_text(json.dumps(payload, indent=2))
    print(f"judged {task}-{condition}-{rep}: {payload['judged_points']}/{payload['judged_max']}")
    return payload


def cmd_judge(args: argparse.Namespace) -> None:
    for task in ([args.task] if args.task else list(rubrics.TASKS)):
        for condition in ("A", "B", "C"):
            for rep in range(1, args.reps + 1):
                run_dir = WORKROOT / "runs" / f"{task}-{condition}-{rep}"
                if (run_dir / "patch.diff").exists():
                    try:
                        judge_one(task, condition, rep)
                    except Exception as exc:
                        print(f"  judge failed {task}-{condition}-{rep}: {exc!r}")


# --------------------------------------------------------------------------
# scorecard
# --------------------------------------------------------------------------
def cmd_scorecard(_args: argparse.Namespace) -> None:
    import statistics

    rows = []
    for task in rubrics.TASKS:
        spec = rubrics.TASKS[task]
        for condition in ("A", "B", "C"):
            probes, judged, opened = [], [], []
            for rep in range(1, 10):
                run_dir = WORKROOT / "runs" / f"{task}-{condition}-{rep}"
                pf, jf, mf = run_dir / "probes.json", run_dir / "judged.json", run_dir / "meta.json"
                if pf.exists():
                    probes.append(json.loads(pf.read_text())["probe_points"])
                if jf.exists():
                    judged.append(json.loads(jf.read_text())["judged_points"])
                if mf.exists():
                    opened.extend(json.loads(mf.read_text())["opened"])
            total = [
                (probes[i] if i < len(probes) else 0) + (judged[i] if i < len(judged) else 0)
                for i in range(max(len(probes), len(judged)))
            ]
            rows.append(
                {
                    "task": task,
                    "condition": condition,
                    "n": len(total),
                    "scores": total,
                    "median": round(statistics.median(total), 2) if total else None,
                    "probe_median": round(statistics.median(probes), 2) if probes else None,
                    "judged_median": round(statistics.median(judged), 2) if judged else None,
                    "md_opened": sorted({o for o in opened if o.endswith(".md")}),
                }
            )

    out = RESULTS / "scorecard.json"
    out.parent.mkdir(parents=True, exist_ok=True)
    out.write_text(json.dumps(rows, indent=2))

    print("\n| task | cond | n | median / 10 | probes | judged | markdown files opened |")
    print("| --- | --- | --- | --- | --- | --- | --- |")
    for r in rows:
        md = ", ".join(f"`{m}`" for m in r["md_opened"]) or "—"
        print(
            f"| {r['task']} | {r['condition']} | {r['n']} | {r['median']} | "
            f"{r['probe_median']} | {r['judged_median']} | {md} |"
        )
    print(f"\nwritten: {out}")


def main() -> None:
    ap = argparse.ArgumentParser()
    sub = ap.add_subparsers(dest="cmd", required=True)

    p = sub.add_parser("prepare")
    p.set_defaults(func=cmd_prepare)

    p = sub.add_parser("run")
    p.add_argument("--task", required=True)
    p.add_argument("--condition", required=True, choices=["A", "B", "C"])
    p.add_argument("--rep", type=int, required=True)
    p.set_defaults(func=cmd_run)

    p = sub.add_parser("run-all")
    p.add_argument("--task")
    p.add_argument("--reps", type=int, default=3)
    p.add_argument("--parallel", type=int, default=4)
    p.set_defaults(func=cmd_run_all)

    p = sub.add_parser("probe")
    p.add_argument("--task")
    p.add_argument("--reps", type=int, default=3)
    p.set_defaults(func=cmd_probe)

    p = sub.add_parser("judge")
    p.add_argument("--task")
    p.add_argument("--reps", type=int, default=3)
    p.set_defaults(func=cmd_judge)

    p = sub.add_parser("scorecard")
    p.set_defaults(func=cmd_scorecard)

    args = ap.parse_args()
    args.func(args)


if __name__ == "__main__":
    main()
