#!/usr/bin/env python3
"""Bootstrap lock for Wave 0, step "a" (docs/tdd/wave-0/REVIEW.md section 4).

The real `go run ./tools/freeze lock` is itself frozen-lane code that is not
implemented yet, so lock "a" is written by this script and checked by sha256
plus the owner's signed commit. Lock "b" replaces it with `freeze lock --wave 0`.

Usage (from the repo root):
  python3 scripts/freeze-bootstrap-wave0.py write   # writes spec/FROZEN.lock and docs/tdd/wave-0/lock-a-pending.txt
  python3 scripts/freeze-bootstrap-wave0.py check   # exit 1 if any locked file or test list changed
      (a byte-identical copy of a locked staged fixture in testdata/fixtures/threads/ is accepted)

Output format: tools/freeze/lock/testdata/FROZEN.lock.golden.

What is hashed:
  * every file that matches a glob in spec/frozen.globs and is not ignored by git;
  * the staged fixtures in docs/tdd/wave-0/staged-fixtures/** (promoted at lock "b").
What is NOT hashed (listed in lock-a-pending.txt instead):
  * spec/FROZEN.lock itself;
  * frozen-lane implementation code: non-test .go files outside testdata/ under
    metafake/, internal/testkit/, tools/freeze/ and spec/internal/cicheck/.
    The frozen-lane subagents implement these between lock "a" and lock "b".
    tools/freeze/internal/repotest/ is a test helper and IS hashed.
"""
import hashlib
import os
import re
import subprocess
import sys

LOCK = "spec/FROZEN.lock"
PENDING = "docs/tdd/wave-0/lock-a-pending.txt"
GLOBS = "spec/frozen.globs"
EXTRA = ["docs/tdd/wave-0/staged-fixtures/**"]
IMPL_ROOTS = ("metafake/", "internal/testkit/", "tools/freeze/", "spec/internal/cicheck/")
HASHED_HELPERS = ("tools/freeze/internal/repotest/",)
TEST_FUNC = re.compile(r"^(Test|Fuzz)")


def glob_re(g):
    out, i = "", 0
    while i < len(g):
        if g.startswith("**/", i):
            out += "(?:.*/)?"
            i += 3
        elif g.startswith("**", i):
            out += ".*"
            i += 2
        elif g[i] == "*":
            out += "[^/]*"
            i += 1
        elif g[i] == "?":
            out += "[^/]"
            i += 1
        else:
            out += re.escape(g[i])
            i += 1
    return re.compile("^" + out + "$")


def read_globs():
    with open(GLOBS, encoding="utf-8") as f:
        globs = [l.strip() for l in f if l.strip() and not l.lstrip().startswith("#")]
    if not globs:
        sys.exit(f"{GLOBS} is empty")
    return globs


def candidate_files():
    out = subprocess.run(
        ["git", "ls-files", "-co", "--exclude-standard", "-z"],
        check=True, capture_output=True,
    ).stdout.decode()
    return sorted(p for p in out.split("\0") if p and os.path.isfile(p))


AGENT_STATE = re.compile(r"(^|/)(\.omc|\.clawhip)/|(^|/)\.claude/(sessions|state)/")


def is_agent_state(p):
    return bool(AGENT_STATE.search(p))


def is_pending(p):
    if p == LOCK:
        return True
    if not p.endswith(".go") or p.endswith("_test.go") or "/testdata/" in p:
        return False
    if p.startswith(HASHED_HELPERS):
        return False
    return p.startswith(IMPL_ROOTS)


def sha256(p):
    h = hashlib.sha256()
    with open(p, "rb") as f:
        for chunk in iter(lambda: f.read(1 << 16), b""):
            h.update(chunk)
    return h.hexdigest()


def go_tests():
    pkgs = subprocess.run(
        ["go", "list", "-f", "{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}", "./..."],
        check=True, capture_output=True, text=True,
    ).stdout.split()
    mod = subprocess.run(["go", "list", "-m"], check=True, capture_output=True, text=True).stdout.strip()
    tests = {}
    for pkg in pkgs:
        res = subprocess.run(["go", "test", "-list", ".", pkg], capture_output=True, text=True)
        if res.returncode != 0:
            sys.exit(f"go test -list failed for {pkg}:\n{res.stdout}{res.stderr}")
        names = sorted(n for n in res.stdout.split() if TEST_FUNC.match(n))
        if names:
            rel = "." if pkg == mod else pkg[len(mod) + 1:]
            tests[rel] = names
    return tests


def build():
    regs = [glob_re(g) for g in read_globs() + EXTRA]
    hashed, pending = [], []
    for p in candidate_files():
        if is_agent_state(p) or not any(r.match(p) for r in regs):
            continue
        (pending if is_pending(p) else hashed).append(p)
    lines = ["version: 1", "wave: 0", "files:"]
    lines += [f"  sha256:{sha256(p)}  {p}" for p in hashed]
    lines.append("tests:")
    lines += [f"  {pkg}: {', '.join(names)}" for pkg, names in sorted(go_tests().items())]
    lines.append("apisnap:")
    return "\n".join(lines) + "\n", pending


STAGED_SRC = "docs/tdd/wave-0/staged-fixtures/threads/"
PROMOTE_DST = "testdata/fixtures/threads/"


def promoted_fixture_lines(old, new):
    """Lines of `new` that add testdata/fixtures/threads/X whose hash equals the locked staged X."""
    locked = {}
    for l in old.splitlines():
        if l.startswith("  sha256:") and STAGED_SRC in l:
            h, path = l.strip().split("  ", 1)
            locked[path[len(STAGED_SRC):]] = h
    old_lines = set(old.splitlines())
    out = []
    for l in new.splitlines():
        if l in old_lines or not l.startswith("  sha256:"):
            continue
        h, path = l.strip().split("  ", 1)
        if path.startswith(PROMOTE_DST) and locked.get(path[len(PROMOTE_DST):]) == h:
            out.append(l)
    return out


def strip_lines(text, drop):
    drop = set(drop)
    return "".join(l + "\n" for l in text.splitlines() if l not in drop)


def main():
    if len(sys.argv) != 2 or sys.argv[1] not in ("write", "check"):
        sys.exit(__doc__)
    lock, pending = build()
    if sys.argv[1] == "write":
        with open(LOCK, "w", encoding="utf-8") as f:
            f.write(lock)
        with open(PENDING, "w", encoding="utf-8") as f:
            f.write("# Wave 0 lock \"a\": frozen-glob files NOT hashed (implemented before lock \"b\").\n")
            f.write("# Generated by scripts/freeze-bootstrap-wave0.py.\n")
            f.writelines(p + "\n" for p in pending)
        n_files = lock.count("  sha256:")
        body = lock.splitlines()
        tests = body[body.index("tests:") + 1:body.index("apisnap:")]
        n_tests = sum(len(l.split(": ", 1)[1].split(", ")) for l in tests)
        print(f"wrote {LOCK}: {n_files} files, {n_tests} top-level tests; {len(pending)} pending in {PENDING}")
        return
    with open(LOCK, encoding="utf-8") as f:
        old = f.read()
    if old == lock:
        print("lock a: OK")
        return
    promoted = promoted_fixture_lines(old, lock)
    if promoted and strip_lines(lock, promoted) == old:
        print(f"lock a: OK ({len(promoted)} staged fixtures promoted byte-identical into {PROMOTE_DST})")
        return
    import difflib
    sys.stdout.writelines(difflib.unified_diff(old.splitlines(True), lock.splitlines(True), LOCK, "recomputed"))
    sys.exit(1)


if __name__ == "__main__":
    main()
