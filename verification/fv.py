#!/usr/bin/env python3
"""fv — run a project's declared formal-verification obligations and report honest results.

Python 3.11+ standard library only. No agent, multiplexer or network is required.

  fv.py [--root DIR] [--manifest PATH] run    [--select ID ...] [--reuse]
  fv.py [--root DIR] [--manifest PATH] gate   [--reuse]
  fv.py [--root DIR] [--manifest PATH] status
  fv.py [--root DIR] [--manifest PATH] lock
  fv.py [--root DIR] [--manifest PATH] attest --obligation ID --artifact PATH
  fv.py [--root DIR] [--manifest PATH] lock-diff --base GIT_REF
  fv.py [--root DIR] [--manifest PATH] controls

Exit codes: 0 success; 1 a required check did not establish its obligation (or attest refused);
2 nothing selected / not applicable (never a pass); 3 manifest, lock or usage error.

Outcome (closed): satisfied violated inconclusive tool-error stale unsupported not-applicable.
Evidence kind (closed, never ranked): machine-checked-theorem finite-model-complete finite-model-trace
bounded-program-check deductive-contract artifact-policy-evaluation test-observation axiom-audit.
(axiom-audit = Lean build + `#print axioms` with no trusted-statement comparison; it never stands in for
machine-checked-theorem.)
"""
import argparse
import datetime as _dt
import glob
import hashlib
import json
import os
import re
import shutil
import signal
import subprocess
import sys
import time
import tempfile
import tomllib
import fnmatch

OUTCOMES = ("satisfied", "violated", "inconclusive", "tool-error", "stale", "unsupported", "not-applicable")
EVIDENCE_KINDS = ("machine-checked-theorem", "finite-model-complete", "finite-model-trace", "bounded-program-check",
                  "deductive-contract", "artifact-policy-evaluation", "test-observation", "axiom-audit")
BACKENDS = ("tlc", "pluscal-tlc", "lean", "kani", "verus", "bend", "conftest", "command")
TLC_FAMILY = ("tlc", "pluscal-tlc")
PROPERTY_KINDS = ("safety", "progress", "pre-post", "relational", "artifact-constraint")
SUBJECTS = ("model", "implementation", "translation", "artifact")
CORRESPONDENCE = ("none", "reviewed-mapping", "tested-observation", "proved-refinement")
# Fields whose change alters what an obligation MEANS. They are digested into laws.lock.
MEANING_FIELDS = ("id", "required", "authority", "law", "interpretation", "property_kind", "subject", "backend",
                  "required_evidence", "properties", "witness", "command", "cwd", "assumptions", "exclusions",
                  "correspondence", "allowed_axioms", "law_inputs", "tool_digests")
FOUNDATIONAL_LEAN_AXIOMS = ("propext", "Classical.choice", "Quot.sound")
LOG_TAIL = 4000


class ManifestError(Exception):
    pass


LOADED_MANIFEST_SHA256 = {}  # realpath -> digest of the exact bytes this process parsed


# ---------------------------------------------------------------- manifest + identity

def load_manifest(root, manifest_path):
    path = manifest_path or os.path.join(root, "verification", "obligations.toml")
    if not os.path.isfile(path):
        raise ManifestError(f"manifest not found: {path}")
    with open(path, "rb") as f:
        raw = f.read()
    LOADED_MANIFEST_SHA256[os.path.realpath(path)] = hashlib.sha256(raw).hexdigest()
    data = tomllib.loads(raw.decode("utf-8"))
    if data.get("schema") != "fv-obligations/1":
        raise ManifestError("manifest schema must be 'fv-obligations/1'")
    obligations = data.get("obligation", [])
    seen = set()
    for ob in obligations:
        for key in ("id", "law", "backend", "required_evidence", "command", "property_kind", "subject"):
            if key not in ob:
                raise ManifestError(f"obligation {ob.get('id', '?')}: missing '{key}'")
        if ob["id"] in seen:
            raise ManifestError(f"duplicate obligation id: {ob['id']}")
        seen.add(ob["id"])
        if ob["backend"] not in BACKENDS:
            raise ManifestError(f"{ob['id']}: unknown backend '{ob['backend']}' (known: {', '.join(BACKENDS)})")
        if ob["property_kind"] not in PROPERTY_KINDS:
            raise ManifestError(f"{ob['id']}: unknown property_kind '{ob['property_kind']}'")
        if ob["subject"] not in SUBJECTS:
            raise ManifestError(f"{ob['id']}: unknown subject '{ob['subject']}'")
        if ob.get("correspondence", "none") not in CORRESPONDENCE:
            raise ManifestError(f"{ob['id']}: unknown correspondence '{ob['correspondence']}'")
        req = ob["required_evidence"]
        for kind in ([req] if isinstance(req, str) else req):
            if kind not in EVIDENCE_KINDS:
                raise ManifestError(f"{ob['id']}: unknown evidence kind '{kind}'")
        if not isinstance(ob["command"], list) or not ob["command"]:
            raise ManifestError(f"{ob['id']}: command must be a non-empty argv list")
        env_inputs = ob.get("env_inputs", [])
        if not (isinstance(env_inputs, list) and all(isinstance(v, str) and v for v in env_inputs)):
            raise ManifestError(f"{ob['id']}: env_inputs must be a list of environment variable names")
        ob.setdefault("required", True)
    # default: evidence/ beside the manifest, so the manifest location is the single owner of both paths
    evidence_dir = os.path.join(root, data["evidence_dir"]) if "evidence_dir" in data \
        else os.path.join(os.path.dirname(os.path.abspath(path)), "evidence")
    return path, evidence_dir, obligations


def expand(value):
    """Expand ${VAR} from the environment. Returns (text, missing-variable-names)."""
    missing = []

    def sub(m):
        name = m.group(1)
        if name not in os.environ:
            missing.append(name)
            return m.group(0)
        return os.environ[name]
    return re.sub(r"\$\{([A-Za-z_][A-Za-z0-9_]*)\}", sub, value), missing


def expand_argv(argv):
    out, missing = [], []
    for a in argv:
        text, miss = expand(a)
        out.append(text)
        missing += miss
    return out, missing


def sha256_file(path):
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def existing_digest(path):
    try:
        return sha256_file(path)
    except FileNotFoundError:
        return None


# This runner's own bytes are part of every run identity: a record classified by another fv.py revision is
# never reused or reported fresh, so upgrading the runner re-executes every obligation once.
RUNNER_DIGEST = sha256_file(os.path.abspath(__file__))


def resolve_inputs(root, patterns, evidence_dir):
    """Resolve declared input patterns to sorted files. Missing pattern -> listed in 'missing'."""
    files, missing = [], []
    ev = os.path.realpath(evidence_dir)
    for pat in patterns or []:
        hits = sorted(glob.glob(os.path.join(root, pat), recursive=True))
        hits = [h for h in hits if os.path.isfile(h)]
        if not hits:
            missing.append(pat)
        for h in hits:
            real = os.path.realpath(h)
            if real == ev or real.startswith(ev + os.sep):
                continue  # generated evidence is never its own input
            files.append(os.path.relpath(h, root))
    return sorted(set(files)), missing


def digest_inputs(root, ob, evidence_dir):
    groups, missing = {}, []
    for group in ("law_inputs", "impl_inputs", "artifact_inputs"):
        files, miss = resolve_inputs(root, ob.get(group, []), evidence_dir)
        missing += miss
        groups[group] = {f: sha256_file(os.path.join(root, f)) for f in files}
    return groups, missing


def exact_case_file(root, rel):
    """True only for a file whose every path component matches in case: a case-insensitive filesystem
    must not resolve `pending.tla` to `Pending.tla` (a lock made on macOS would then differ on Linux)."""
    cur = root
    for part in os.path.normpath(rel).split(os.sep):
        if part in ("", "."):
            continue
        try:
            if part != ".." and part not in os.listdir(cur):
                return False
        except OSError:
            return False
        cur = os.path.join(cur, part)
    return os.path.isfile(cur)


def semantic_closure(root, ob, files):
    """Local modules the law transitively imports (TLA+ EXTENDS/INSTANCE, Lean import). A dependency the
    owner forgot to list still changes meaning, so it is digested too. Other backends: declared-only."""
    if ob["backend"] not in TLC_FAMILY + ("lean",):
        return files, "declared-only"
    tla = ob["backend"] in TLC_FAMILY
    ext = ".tla" if tla else ".lean"
    roots = {os.path.dirname(f) for f in files} | {ob.get("cwd", ".")}
    seen, queue = set(files), [f for f in files if f.endswith(ext)]
    while queue:
        with open(os.path.join(root, queue.pop()), encoding="utf-8", errors="replace") as fh:
            text = fh.read()
        if tla:  # module names only: EXTENDS list (commas may wrap lines) and INSTANCE anywhere; comments dropped
            text = re.sub(r"\(\*.*?\*\)", "", re.sub(r"\\\*[^\n]*", "", text), flags=re.S)
            names = [n for m in re.finditer(r"(?m)^\s*EXTENDS\s+(\w+(?:\s*,\s*\w+)*)", text)
                     for n in re.split(r"\s*,\s*", m.group(1))]
            names += re.findall(r"\bINSTANCE\s+(\w+)", text)
        else:
            names = [n for m in re.finditer(r"(?m)^\s*import\s+([\w.]+(?:[ \t]+[\w.]+)*)", text) for n in m.group(1).split()]
        for name in names:
                rel_mod = name.replace(".", os.sep) + ext if not tla else name + ext
                for base in roots:
                    cand = os.path.normpath(os.path.join(base, rel_mod))
                    if exact_case_file(root, cand) and cand not in seen:
                        seen.add(cand)
                        queue.append(cand)
    return sorted(seen), "discovered-local-imports"


def impl_digest(groups):
    return hashlib.sha256(json.dumps(groups.get("impl_inputs", {}), sort_keys=True).encode()).hexdigest()


def correspondence_state(ob, groups, lock):
    """current | stale | unreviewed for a declared mapping; None when no correspondence is claimed."""
    if ob.get("correspondence", "none") == "none":
        return None
    reviewed = ((lock or {}).get("correspondence") or {}).get(ob["id"])
    if reviewed is None:
        return "unreviewed"
    return "current" if reviewed == impl_digest(groups) else "stale"


JVM_HEAP_FLAG = re.compile(r"^-Xm[sx]\d+[kKmMgG]?$")


def meaning_command(command):
    """The command as law meaning: identical except a validated JVM heap size (-Xmx/-Xms) on a direct `java`
    invocation, which changes the resource budget, not what is checked. Run identity keeps the full argv."""
    if command and os.path.basename(command[0]) == "java":
        return [command[0]] + [a for a in command[1:] if not JVM_HEAP_FLAG.match(a)]
    return command


def law_digest(root, ob, evidence_dir):
    meaning = {k: ob.get(k) for k in MEANING_FIELDS}
    meaning["command"] = meaning_command(ob.get("command"))
    for key in ("kani_assertions", "kani_covers", "verus_version", "verus_replay"):
        if key in ob:
            meaning[key] = ob[key]
    if ob.get("witness_signature"):  # digested only when declared, so locks written before it stay current
        meaning["witness_signature"] = ob["witness_signature"]
    files, _ = resolve_inputs(root, ob.get("law_inputs", []), evidence_dir)
    files, _mode = semantic_closure(root, ob, files)
    meaning["law_input_bytes"] = {f: sha256_file(os.path.join(root, f)) for f in files}
    return hashlib.sha256(json.dumps(meaning, sort_keys=True).encode()).hexdigest()


def tool_version(root, ob):
    cmd = ob.get("tool_version_cmd")
    if not cmd and is_go_test(ob.get("command")):  # the Go event schema the classifier reads depends on it
        cmd = ["go", "version"]
    if not cmd:
        return "undeclared"
    argv, missing = expand_argv(cmd)
    if missing:
        return "unavailable: unset " + ",".join(missing)
    try:
        p = subprocess.run(argv, cwd=os.path.join(root, ob.get("cwd", ".")), capture_output=True, text=True, timeout=120)
        return (p.stdout + p.stderr).strip()[:2000] or f"exit {p.returncode}"
    except (OSError, subprocess.TimeoutExpired) as exc:
        return f"unavailable: {exc.__class__.__name__}"


def tool_digest_state(ob):
    """(problem-or-None, {name: actual sha256}) for every digest-pinned tool. Replaced bytes under the same
    path and version text are a different checker."""
    actual, problem = {}, None
    for name, pinned in (ob.get("tool_digests") or {}).items():
        path = os.environ.get(name) or shutil.which(name) or ""
        pins = [pinned] if isinstance(pinned, str) else list(pinned)
        actual[name] = sha256_file(path) if os.path.isfile(path) else "missing"
        if actual[name] not in pins and problem is None:
            problem = f"untrusted tool: {name} sha256 {actual[name][:12]} not in pinned digests"
    return problem, actual


# Environment that selects or builds what a test runner executes; always bound to run identity for that runner
# (a manifest adds more through env_inputs). Changing one makes earlier evidence stale instead of reusable.
RUNNER_ENV = {"go": ("GOFLAGS", "GOOS", "GOARCH", "CGO_ENABLED", "GOEXPERIMENT", "GOWORK"),
              "cargo": ("RUSTFLAGS", "CARGO_BUILD_TARGET", "CARGO_ENCODED_RUSTFLAGS"),
              "pytest": ("PYTEST_ADDOPTS",)}


def bound_env(ob, argv):
    names = list(ob.get("env_inputs", []))
    for a in argv[:3]:
        names += RUNNER_ENV.get(os.path.basename(a), ())
    return {k: os.environ.get(k) for k in sorted(set(names))}


def identity(root, ob, evidence_dir, version_text):
    groups, missing = digest_inputs(root, ob, evidence_dir)
    argv, _ = expand_argv(ob["command"])
    law_hash = law_digest(root, ob, evidence_dir)
    body = {"inputs": groups, "command": argv, "cwd": ob.get("cwd", "."), "tool_version": version_text,
            "law_digest": law_hash, "tool_digests": tool_digest_state(ob)[1],
            "env": bound_env(ob, argv), "runner": RUNNER_DIGEST}
    return hashlib.sha256(json.dumps(body, sort_keys=True).encode()).hexdigest(), groups, missing, law_hash


# ---------------------------------------------------------------- property presence

TLC_CFG_DIRECTIVES = {"CONSTANT", "CONSTANTS", "INIT", "NEXT", "SPECIFICATION", "INVARIANT", "INVARIANTS", "PROPERTY",
                      "PROPERTIES", "SYMMETRY", "VIEW", "CONSTRAINT", "CONSTRAINTS", "ACTION_CONSTRAINT",
                      "ACTION_CONSTRAINTS", "CHECK_DEADLOCK", "POSTCONDITION", "ALIAS"}


def tlc_cfg_properties(text):
    """Names TLC will actually check: identifiers listed after an INVARIANT(S)/PROPERTY(IES) directive, up to
    the next directive, on any lines. Comments and string literals never contribute, so a name inside another
    directive's value (e.g. a CONSTANT assignment) is not selected."""
    text = re.sub(r"\(\*.*?\*\)", " ", text, flags=re.S)
    text = re.sub(r"\\\*[^\n]*", " ", text)
    selected, mode = set(), None
    for tok in re.findall(r'"(?:[^"\\]|\\.)*"|[A-Za-z_][A-Za-z0-9_]*|\S', text):
        if tok in TLC_CFG_DIRECTIVES:
            mode = tok
        elif mode in ("INVARIANT", "INVARIANTS", "PROPERTY", "PROPERTIES") and re.match(r"[A-Za-z_]", tok):
            selected.add(tok)
    return selected


def properties_present(root, ob, argv):
    """Each declared property must appear in the surface that the actual invocation checks."""
    props = ob.get("properties", [])
    absent = []
    cwd = os.path.join(root, ob.get("cwd", "."))
    if ob["backend"] in TLC_FAMILY:
        cfg_text = ""
        cfgs = [argv[i + 1] for i, a in enumerate(argv[:-1]) if a == "-config"]
        if len(cfgs) > 1:  # TLC reads one configuration; checking a union would credit an unread file
            return [f"{p} (ambiguous: {len(cfgs)} -config flags; declare exactly one)" for p in props]
        if not cfgs:  # TLC default: <Spec>.cfg beside the spec
            specs = [a for a in argv if a.endswith(".tla")]
            cfgs = [s[:-4] + ".cfg" for s in specs[-1:]]
        for c in cfgs:
            p = os.path.join(cwd, c)
            if os.path.isfile(p):
                cfg_text += open(p, encoding="utf-8", errors="replace").read()
        selected = tlc_cfg_properties(cfg_text)
        absent = [p for p in props if p not in selected]
    elif ob["backend"] == "kani":
        opts = argv[:argv.index("--")] if "--" in argv else argv
        harnesses = {opts[i + 1] for i, a in enumerate(opts[:-1]) if a == "--harness"} | \
            {a.split("=", 1)[1] for a in opts if a.startswith("--harness=") and len(a) > len("--harness=")}
        absent = [p for p in props if p not in harnesses]
    elif ob["backend"] == "verus":
        # Only the native executable query report identifies the selected functions.
        return []
    elif ob["backend"] == "lean" and "comparator" in " ".join(argv):
        # the comparator checks only the theorems its config selects; law-file text is not the selection
        cfg = next((a.split("=", 1)[1] for a in argv if a.startswith("--config=")), None) or \
            next((argv[i + 1] for i, a in enumerate(argv[:-1]) if a == "--config"), None)
        try:
            with open(os.path.join(cwd, cfg or "")) as f:
                selected = set(json.load(f).get("theorem_names", []))
        except (OSError, ValueError, TypeError):
            selected = set()
        absent = [p for p in props if p not in selected]
    else:
        text = " ".join(argv)
        files, _ = resolve_inputs(root, ob.get("law_inputs", []), os.path.join(root, ".fv-none"))
        for f in files:
            text += "\n" + open(os.path.join(root, f), encoding="utf-8", errors="replace").read()
        absent = [p for p in props if not re.search(r"(?<![\w.])" + re.escape(p) + r"(?![\w])", text)]
    return absent


# ---------------------------------------------------------------- classifiers
# Each returns (outcome, evidence_kind_or_None, reason, details). They read the tool's own
# completion semantics; a reassuring line without the matching exit status is never success.

def classify_tlc(rc, out, ob):
    d = {}
    # Only the closing summary starts a line this way. A slow run also prints Progress lines, whose queue is
    # not empty yet.
    m = re.search(r"^([\d,]+) states generated, ([\d,]+) distinct states found, ([\d,]+) states left on queue", out, re.M)
    if m:
        d["states_generated"], d["distinct_states"], d["queue_left"] = (int(x.replace(",", "")) for x in m.groups())
    m = re.search(r"depth of the complete state graph search is (\d+)", out)
    if m:
        d["depth"] = int(m.group(1))
    m = re.search(r"Finished computing initial states: ([\d,]+) distinct state", out)
    if m:
        d["initial_states"] = int(m.group(1).replace(",", ""))
    d["violated"] = re.findall(r"Invariant (\S+) is violated", out)
    # A decisive violation outranks a later completion banner (`-continue` keeps exploring and still ends
    # "completed"), so violation markers are read before completion.
    decisive = d["violated"] or "Temporal properties were violated" in out or "Deadlock reached" in out
    if not decisive and "Model checking completed. No error has been found." in out and rc == 0:
        if d.get("initial_states") == 0:
            return "violated", None, "vacuous model: zero initial states (Init is unsatisfiable), nothing was explored", d
        if "initial_states" not in d or d.get("queue_left") != 0:  # a missing statistic is unknown, not zero
            return "inconclusive", None, "completion reported without a positive initial-state count and an observed empty queue", d
        return "satisfied", "finite-model-complete", "complete exploration of the configured finite model", d
    if d["violated"] or rc == 12:
        return "violated", "finite-model-trace", "safety invariant violated (counterexample trace in log)", d
    if "Temporal properties were violated" in out or rc == 13:
        return "violated", "finite-model-trace", "temporal property violated (lasso trace in log)", d
    if "Deadlock reached" in out or rc == 11:
        return "violated", "finite-model-trace", "deadlock reached", d
    if re.search(r"Assumption .* is false|assumption.*violated", out, re.I) or rc == 10:
        return "violated", None, "ASSUME is false: model has no valid instance", d
    if re.search(r"(?i)error.*(pars|semantic|lexical)|Parsing or semantic analysis failed", out) or rc in (150, 151):
        return "tool-error", None, "specification or configuration did not parse", d
    return "tool-error", None, f"unrecognized TLC result (exit {rc})", d


def classify_lean(rc, out, ob):
    """Two native routes. (1) `lake comparator`: checks the submission against a trusted challenge statement
    and permitted axioms with the configured kernels. (2) a `#print axioms` audit transcript (weaker: no
    trusted-statement comparison). Generic build/parse errors are tool-errors, never proof rejection."""
    allowed = set(FOUNDATIONAL_LEAN_AXIOMS) | set(ob.get("allowed_axioms", []))
    d = {"axioms": {}}
    if "comparator" in " ".join(ob["command"]):
        d["route"] = "comparator"
        m = re.search(r"Illegal axiom detected: '([^']+)'", out)
        if rc == 1 and m:
            d["violated"] = [m.group(1)]
            what = "an admission (sorryAx)" if m.group(1) == "sorryAx" else f"an unpermitted axiom ({m.group(1)})"
            return "violated", None, f"proof depends on {what}", d
        m = re.search(r"theorem statement do not match: '([^']+)'", out)
        if rc == 1 and m:
            d["violated"] = [m.group(1)]
            return "violated", None, f"submitted statement differs from the trusted challenge: {m.group(1)}", d
        if rc == 0 and "Your solution is okay!" in out:
            d["kernels_accepting"] = len(re.findall(r"kernel accepts the solution", out))
            return "satisfied", "machine-checked-theorem", "comparator: trusted statements proved with permitted axioms", d
        if rc == 2:
            return "tool-error", None, "comparator could not run (exit 2; e.g. sandbox unavailable)", d
        return "tool-error", None, f"comparator gave no verdict (exit {rc}): build/parse/spawn failure is not proof rejection", d
    d["route"] = "axiom-audit"
    for m in re.finditer(r"'([^']+)' depends on axioms: \[([^\]]*)\]", out):
        d["axioms"][m.group(1)] = [a.strip() for a in m.group(2).split(",") if a.strip()]
    for m in re.finditer(r"'([^']+)' does not depend on any axioms", out):
        d["axioms"][m.group(1)] = []
    if rc != 0:
        return "tool-error", None, f"Lean exited {rc}: build/parse failure is not proof rejection", d
    used = {a for axs in d["axioms"].values() for a in axs}
    if "sorryAx" in used:
        return "violated", None, "proof depends on an admission (sorryAx)", d
    extra = sorted(used - allowed)
    if extra:
        return "violated", None, "proof depends on unaccepted axioms: " + ", ".join(extra), d
    missing = [p for p in ob.get("properties", []) if p not in d["axioms"]]
    if missing:
        return "inconclusive", None, "no axiom audit printed for: " + ", ".join(missing), d
    return "satisfied", "axiom-audit", "axiom audit only (no trusted-statement comparison)", d


def rust_profile_problem(ob, argv, groups):
    """Fail closed on legacy or ambiguous Rust selections, without invalidating unrelated locks."""
    if ob.get("witness"):
        return "witness inversion is unsupported for Rust proofs; use a named cover or a checked caller"
    props = ob.get("properties")
    if not unique_names(props):
        return "declare nonempty, unique properties"
    if ob["backend"] == "kani":
        opts = argv[:argv.index("--")] if "--" in argv else argv
        if len(props) != 1 or "--exact" not in opts:
            return "select one exact Kani harness per obligation with --harness and --exact"
        if not unique_names(ob.get("kani_assertions")) or not unique_names(ob.get("kani_covers")):
            return "declare kani_assertions and kani_covers (nonempty, distinct labels), review and relock"
        if any(a.startswith(("--no-", "--disable-", "--cbmc-args")) for a in argv):
            return "Kani check suppression or raw CBMC arguments outside the supported profile"
    else:
        if len(argv) != 6 or sorted(argv[1:-1]) != [
                "--crate-type=lib", "--no-cheating", "--output-json", "--time-expanded"]:
            return "use the whole-crate Verus library profile with --no-cheating --output-json --time-expanded"
        src = os.path.normpath(os.path.join(ob.get("cwd", "."), argv[-1]))
        if argv[-1].startswith("-") or not src.endswith(".rs") or src not in groups["law_inputs"]:
            return "the Verus crate root containing the independent caller must be a locked law input"
        if not isinstance(ob.get("verus_version"), str) or not ob["verus_version"].strip() or \
                expand_argv(ob.get("tool_version_cmd") or [])[0] != [argv[0], "--version"]:
            return "pin verus_version and use the same Verus launcher for --version"
    if not groups["law_inputs"] or not groups["impl_inputs"]:
        return "declare law_inputs and impl_inputs for Rust verification"
    return None


def unique_names(names):
    return (isinstance(names, list) and bool(names) and all(isinstance(n, str) and n.strip() for n in names)
            and len(names) == len(set(names)))


def classify_verus(rc, out, ob):
    """Use whole-crate completion AND named executable solver queries. func-details includes unchecked items."""
    d = {}
    try:
        # Diagnostics precede JSON on a failed proof. Reject trailing or conflicting reports.
        start = re.search(r"(?m)^\{", out).start()
        report = json.loads(out[start:])
        result = report["verification-results"]
        version = d["version"] = report["verus"]["version"]
        if version != ob["verus_version"]:
            return "unsupported", None, "unexpected Verus version: " + str(version), d
        if result.get("encountered-vir-error") is not False:
            return "tool-error", None, "Verus translation or trust check failed", d
        if result.get("is-verifying-entire-crate") is not True:
            return "inconclusive", None, "partial Verus selection", d
        modules = report["times-ms"]["smt"]["smt-run-module-times"]
        queries = [q for module in modules for q in module["function-breakdown"]]
        passed = {q["function"] for q in queries if q["mode:"] == "exec" and q["success"] is True}
        failed = [q["function"] for q in queries if q["success"] is False]
        d["checked_exec"] = sorted(passed)
        d["failed_queries"] = failed
        missing = sorted(set(ob["properties"]) - passed)
        if rc == 0 and not out[:start].strip() and result["success"] is True and result["encountered-error"] is False \
                and result["errors"] == 0 and result["verified"] > 0 and all(q["success"] is True for q in queries):
            if missing:
                return "inconclusive", None, "missing Verus exec queries: " + ", ".join(missing), d
            return "satisfied", "deductive-contract", "whole crate completed with all named exec queries", d
        if rc == 1 and result["success"] is False and result["encountered-error"] is True:
            # One specific failed postcondition can discriminate a planted mutant. It is not a counterexample.
            if (result["errors"] == 1 and len(failed) == 1 and failed == missing
                    and out.startswith("error: postcondition not satisfied\n")):
                d["unproved_postcondition"] = failed[0]
            return "inconclusive", None, "Verus proof not discharged", d
    except (AttributeError, KeyError, TypeError, ValueError):
        pass
    return "tool-error", None, "missing, malformed or conflicting Verus report", d


def classify_kani(rc, out, ob):
    """Kani reports FAILURE for real violations and for insufficient unwinding alike, and SUCCESSFUL even
    when a required cover is UNSATISFIABLE. Classify per check block, not by the summary line."""
    d = {}
    m = re.search(r"Complete - (\d+) successfully verified harnesses, (\d+) failures", out)
    if m:
        d["verified"], d["failures"] = int(m.group(1)), int(m.group(2))
    blocks = re.findall(r'(?m)^Check \d+: (.+)\n\s*- Status: (\w+)\n\s*- Description: "(.*)"', out)
    failed = [(n, desc) for n, st, desc in blocks if st == "FAILURE"]
    unsat = [(n, desc) for n, st, desc in blocks if st in ("UNSATISFIABLE", "UNREACHABLE") and ".cover." in n]
    undetermined = [(n, desc) for n, st, desc in blocks if st == "UNDETERMINED"]
    harnesses = set(ob.get("properties", []))
    unreached = [(n, desc) for n, st, desc in blocks
                 if st == "UNREACHABLE" and ".assertion." in n and n.split(".")[0] in harnesses]
    d["failed_checks"] = [f"{n}: {desc}" for n, desc in failed]
    d["unsatisfied_covers"] = [f"{n}: {desc}" for n, desc in unsat]
    if not blocks and not m:
        return "tool-error", None, f"no Kani check results (exit {rc})", d
    if "kani_assertions" in ob:
        harness, = ob["properties"]
        observed = re.findall(r"(?m)^Checking harness (.+)\.\.\.$", out)
        summaries = re.findall(r"(?m)^Complete - .*", out)
        results = re.findall(r"(?m)^VERIFICATION:- .*", out)
        expected = "FAILED" if failed else "SUCCESSFUL"
        errors = int(bool(failed))
        if (rc != errors or observed != [harness] or results != ["VERIFICATION:- " + expected]
                or summaries != [f"Complete - {1-errors} successfully verified harnesses, {errors} failures, 1 total."]
                or len(blocks) != len(re.findall(r"(?m)^Check \d+:", out))
                or any(st not in {"SUCCESS", "SATISFIED", "UNREACHABLE", "FAILURE", "UNSATISFIABLE", "UNDETERMINED"}
                       for _, st, _ in blocks)):
            return "inconclusive", None, "incomplete or conflicting Kani harness report", d
    if failed and all("unwinding assertion" in desc for _, desc in failed):
        return "inconclusive", None, "unwinding bound insufficient: " + "; ".join(d["failed_checks"]), d
    if failed:
        d["failed_assertions"] = [f"{n}: {desc}" for n, desc in failed
                                  if n.rsplit(".assertion.", 1)[0] in harnesses and desc in ob.get("kani_assertions", [])]
        return "violated", "bounded-program-check", "failed checks: " + "; ".join(d["failed_checks"])[:500], d
    if unreached:
        return "violated", None, "required assertion unreachable (vacuous, never evaluated): " + \
            "; ".join(f"{n}: {x}" for n, x in unreached), d
    if unsat:
        return "violated", None, "cover property unsatisfiable: admitted domain no longer reaches declared cases: " + "; ".join(d["unsatisfied_covers"]), d
    if undetermined:
        return "inconclusive", None, "undetermined checks: " + "; ".join(f"{n}: {x}" for n, x in undetermined), d
    if "VERIFICATION:- SUCCESSFUL" in out and rc == 0 and blocks:
        if "kani_assertions" in ob:
            for key, tag, status in (("kani_assertions", "assertion", "SUCCESS"), ("kani_covers", "cover", "SATISFIED")):
                names = [desc for n, st, desc in blocks if n.startswith(f"{harness}.{tag}.") and st == status]
                d[key] = names
                missing = [label for label in ob[key] if names.count(label) != 1]
                if missing:
                    return "inconclusive", None, f"missing or ambiguous {key}: " + ", ".join(missing), d
        return "satisfied", "bounded-program-check", "all checks and covers passed for the admitted input domain and bounds", d
    return "tool-error", None, f"unrecognized Kani result (exit {rc})", d


def classify_bend(rc, out, ob):
    """Bend 2: only the kernel route (`--verdict`) can give a theorem; the default checker prints the same
    success line plus a 'Use --verdict' hint, so that line alone is weaker evidence."""
    if "--verdict" not in ob["command"]:
        return "unsupported", None, "not the BendTT kernel route (--verdict missing)", {}
    if "BendTT infrastructure:" in out:
        return "tool-error", None, "BendTT kernel could not run (infrastructure)", {}
    if "BendTT: out of scope" in out:
        return "unsupported", None, "construct out of BendTT scope", {}
    if "TODO found" in out or "not a valid proof yet" in out:
        return "inconclusive", None, "unfinished proof (TODO)", {}
    if re.search(r"must import \S+", out):
        return "violated", None, "required law import missing (coverage)", {}
    if "SOME PROOFS FAIL" in out:
        loc = re.findall(r"Location: (\S+)", out)
        return "violated", "machine-checked-theorem", "kernel rejected the law: " + ", ".join(loc), {"violated": loc}
    if rc == 0 and "ALL PROOFS CHECK" in out and "Use --verdict for mathematical validity" not in out:
        return "satisfied", "machine-checked-theorem", "BendTT kernel checked the declared laws", {}
    return "tool-error", None, f"unrecognized Bend result (exit {rc})", {}


def classify_conftest(rc, out, ob):
    d = {}
    try:
        results = json.loads(out[out.index("["):])
    except (ValueError, json.JSONDecodeError):
        return "tool-error", None, f"conftest output not JSON (exit {rc})", d
    fails, warns = [], []
    for r in results:
        fails += [x.get("msg", "") for x in r.get("failures") or []]
        warns += [x.get("msg", "") for x in r.get("warnings") or []]
    d["failures"], d["warnings"] = fails, warns
    if fails:
        return "violated", "artifact-policy-evaluation", "; ".join(fails)[:500], d
    inconclusive = [w for w in warns if w.startswith("INCONCLUSIVE")]
    if inconclusive:
        return "inconclusive", None, "; ".join(inconclusive)[:500], d
    if rc == 0:
        return "satisfied", "artifact-policy-evaluation", "saved plan satisfied the declared envelope predicates", d
    return "tool-error", None, f"conftest exit {rc}", d


def classify_command(rc, out, ob):
    if rc == 0:
        return "satisfied", "test-observation", "command exited 0", {}
    if rc == 1:
        return "violated", "test-observation", "command reported a failure (exit 1)", {}
    return "tool-error", None, f"command exited {rc}", {}


GO_TERMINAL = ("pass", "fail", "skip")
# Go's text test output. In a genuine `go test -json` stream every such line is wrapped in an output event, so
# finding one unwrapped means text mode or a mixed stream; neither says which package a result belongs to.
GO_TEXT = re.compile(r"(?m)^\s*--- (PASS|SKIP|FAIL): |^ok\s+\S+\s+(\d|\(cached\))")
SKIP_WORD = re.compile(r"\b(skip|skipped|SKIP|SKIPPED|ignored|expected failure|xfail|XFAIL|xfailed|XPASS)\b")
GO_CRASH = re.compile(r"(?m)^(panic: |WARNING: DATA RACE)")  # runtime output starts at column 0; t.Log lines are indented


def go_test_events(out):
    """`go test -json` events in the output. Other lines (stderr merged in, tool chatter) are ignored, so one
    stray line never switches the classification back to name presence."""
    events = []
    for line in out.splitlines():
        line = line.strip()
        if not line.startswith("{"):
            continue
        try:
            e = json.loads(line)
        except ValueError:
            continue
        if isinstance(e, dict) and isinstance(e.get("Action"), str) and isinstance(e.get("Package"), str):
            events.append(e)
    return events


def is_go_test(argv):
    return bool(argv) and os.path.basename(argv[0]) == "go" and "test" in argv[1:4]


def classify_go_events(rc, events, props, witness, fallback, witness_signature=None):
    """A declared Go test is observed only when every terminal event for it, in every package and every
    repetition (-count, -cpu, internal and external test packages), is `pass`, none of its subtests skipped and
    no result was replayed from the test cache. A compile failure is a tool error, never a detection."""
    runs, sub_skips, crash, said = {}, {}, {}, {}
    for e in events:
        t, a = e.get("Test"), e["Action"]
        if not t:
            continue
        for p in props:
            if t == p or t.startswith(p + "/"):
                if a == "output" and e.get("OutputType") != "frame":  # not the === RUN / --- FAIL boilerplate
                    said[p] = said.get(p, "") + e.get("Output", "")
                    if GO_CRASH.search(e.get("Output", "")):
                        crash.setdefault(p, e["Output"].strip()[:120])
                if t == p and a in GO_TERMINAL:
                    runs.setdefault(p, {}).setdefault(e["Package"], []).append(a)
                elif t != p and a == "skip":
                    sub_skips.setdefault(p, []).append(f"{t} in {e['Package']}")
    details = {"go_tests": {p: runs.get(p, {}) for p in props}, "go_crash": crash}
    packages = sorted({e["Package"] for e in events if e["Action"] in ("start", "run")})
    if len(packages) > 1:  # names match per package; another package's same-named test would stand in
        return "inconclusive", None, "go test selected more than one package (" + ", ".join(packages) + \
            "): run one package per obligation", details
    cached = sorted({e["Package"] for e in events if e["Action"] == "output" and
                     re.search(r"\(cached\)", e.get("Output", "")) and not e.get("Test")})
    if cached:  # a replayed result is a past run of other bytes, not an observation of this one
        return "inconclusive", None, "cached test result, not an observation (add -count=1): " + ", ".join(cached), details
    failed = [f"{p} in {pkg}" for p in props for pkg, acts in runs.get(p, {}).items() if "fail" in acts]
    if failed and witness and any(p in crash for p in props):  # a crash is not the intended behaviour found
        return "inconclusive", None, "declared Go test crashed: " + "; ".join(crash.values()), details
    if failed and witness and not (witness_signature and any(re.search(witness_signature, said.get(p, ""))
                                                             for p in props)):
        # any failure (a missing fixture, a setup error) would otherwise count as the behaviour reached
        return "inconclusive", None, ("Go witness failed without its declared witness_signature in the test's "
                                      "own output: not shown to be the intended behaviour"), details
    if failed:
        return "violated", "test-observation", "declared Go test failed: " + ", ".join(failed), details
    build = sorted({e.get("FailedBuild") for e in events if e.get("FailedBuild")})
    if build:
        return "tool-error", None, "build failed: " + ", ".join(build), details
    problems = [f"{p}: no result (never ran)" for p in props if p not in runs]
    problems += [f"{p}: {'/'.join(acts)} in {pkg}" for p in props for pkg, acts in runs.get(p, {}).items()
                 if set(acts) != {"pass"}]
    problems += [f"{p}: subtest skip: {x}" for p in props for x in sub_skips.get(p, [])]
    if problems:
        return "inconclusive", None, "declared Go test not observed passing: " + "; ".join(problems), details
    if rc != 0:  # every declared test passed: another test, TestMain or the package failed — not this law
        return "inconclusive", None, f"declared Go tests passed but go test exited {rc}: " + fallback[2], details
    return fallback[0], fallback[1], fallback[2], details


CLASSIFIERS = {"tlc": classify_tlc, "pluscal-tlc": classify_tlc, "lean": classify_lean, "kani": classify_kani,
               "verus": classify_verus, "bend": classify_bend,
               "conftest": classify_conftest, "command": classify_command}


# ---------------------------------------------------------------- execution

def now():
    return _dt.datetime.now(_dt.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def make_snapshot(root, evidence_dir, ob):
    """Copy the project into a run-owned directory so the checker consumes exactly the hashed bytes."""
    excludes = [".git", os.path.relpath(evidence_dir, root)] + list(ob.get("snapshot_exclude", []))

    def ignore(directory, names):
        rel_dir = os.path.relpath(directory, root)
        out = set()
        for n in names:
            rel = os.path.normpath(os.path.join(rel_dir, n))
            if any(rel == e.rstrip("/") or fnmatch.fnmatch(rel, e) or rel.startswith(e.rstrip("/*") + os.sep)
                   for e in excludes):
                out.add(n)
        return out
    base = tempfile.mkdtemp(prefix="fv-snapshot-")
    snap = os.path.join(base, "root")
    shutil.copytree(root, snap, symlinks=True, ignore=ignore)
    return base, snap


def execute(argv, cwd, timeout_s):
    start = time.monotonic()
    try:
        proc = subprocess.Popen(argv, cwd=cwd, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                                start_new_session=True)
    except OSError as exc:
        return None, f"cannot start: {exc}", False, 0.0
    try:
        out, _ = proc.communicate(timeout=timeout_s)
        timed_out = False
    except subprocess.TimeoutExpired:
        for sig in (signal.SIGTERM, signal.SIGKILL):  # only this run's process group
            try:
                os.killpg(proc.pid, sig)
            except ProcessLookupError:
                break
            try:
                proc.wait(timeout=10)
                break
            except subprocess.TimeoutExpired:
                continue
        out, _ = proc.communicate()  # collect what the run printed before the limit: diagnostics survive
        timed_out = True
    return proc.returncode, out.decode("utf-8", errors="replace"), timed_out, time.monotonic() - start


def record_path(evidence_dir, ob_id):
    return os.path.join(evidence_dir, ob_id, "latest.json")


def load_record(evidence_dir, ob_id):
    p = record_path(evidence_dir, ob_id)
    if os.path.isfile(p):
        with open(p) as f:
            return json.load(f)
    return None


def required_kinds(ob):
    req = ob["required_evidence"]
    return [req] if isinstance(req, str) else list(req)


def run_obligation(root, ob, evidence_dir, reuse=False, lock=None):
    version = tool_version(root, ob)
    ident, groups, missing_inputs, law_hash = identity(root, ob, evidence_dir, version)
    isolation = ob.get("isolation", "snapshot")
    tool_problem, _ = tool_digest_state(ob)
    prev = load_record(evidence_dir, ob["id"])
    ratified_law = ((lock or {}).get("obligations") or {}).get(ob["id"])
    if reuse and not tool_problem and prev and prev.get("identity") == ident and prev.get("outcome") == "satisfied" \
            and not prev.get("source_changed_during_run") and prev.get("law_digest") == law_hash == ratified_law:
        prev = dict(prev, reused=True, reused_at=now(), correspondence_state=correspondence_state(ob, groups, lock))
        return prev
    rec = {"schema": "fv-run/1", "obligation": ob["id"], "required": ob["required"], "law": ob["law"],
           "subject": ob["subject"], "property_kind": ob["property_kind"], "backend": ob["backend"],
           "required_evidence": required_kinds(ob), "assumptions": ob.get("assumptions", []),
           "exclusions": ob.get("exclusions", []), "correspondence": ob.get("correspondence", "none"),
           "identity": ident, "runner": RUNNER_DIGEST, "inputs": groups, "tool_version": version,
           "law_digest": law_hash, "started_at": now(), "reused": False,
           "isolation": "snapshot" if isolation == "snapshot" else "in-place (endpoint-hash-only)",
           "semantic_closure": semantic_closure(root, ob, resolve_inputs(root, ob.get("law_inputs", []), evidence_dir)[0])[1],
           "correspondence_state": correspondence_state(ob, groups, lock)}
    argv, unset = expand_argv(ob["command"])
    rec["command"] = argv
    rec["cwd"] = ob.get("cwd", ".")

    def finish(outcome, kind, reason, details=None, rc=None, log=None):
        rec.update(outcome=outcome, evidence_kind=kind, reason=reason, details=details or {}, exit_code=rc,
                   finished_at=now())
        if log is not None:
            stamp = rec["started_at"].replace(":", "")
            os.makedirs(os.path.join(evidence_dir, ob["id"]), exist_ok=True)
            log_rel = os.path.join(ob["id"], stamp + ".log")
            with open(os.path.join(evidence_dir, log_rel), "w") as f:
                f.write(log)
            rec["log"] = log_rel
            rec["log_tail"] = log[-LOG_TAIL:]
        os.makedirs(os.path.join(evidence_dir, ob["id"]), exist_ok=True)
        with open(record_path(evidence_dir, ob["id"]), "w") as f:
            json.dump(rec, f, indent=1, sort_keys=True)
        return rec

    if unset:
        return finish("tool-error", None, "tool-unavailable: unset " + ",".join(sorted(set(unset))))
    if missing_inputs:
        return finish("tool-error", None, "declared inputs missing: " + ", ".join(missing_inputs))
    if tool_problem:
        return finish("tool-error", None, tool_problem)
    exe = argv[0]
    if not (shutil.which(exe) or (os.path.sep in exe and os.access(os.path.join(root, ob.get("cwd", "."), exe), os.X_OK))):
        return finish("tool-error", None, f"tool-unavailable: {exe}")
    if ob.get("witness") and ob["backend"] not in TLC_FAMILY + ("command",):
        return finish("unsupported", None, "witness inversion is only supported for TLC and command witnesses")
    if ob["backend"] in ("kani", "verus"):
        problem = rust_profile_problem(ob, argv, groups)
        if problem:
            return finish("unsupported", None, problem)
    if ob["backend"] == "verus" and not re.search(
            r"(?m)^  Version: " + re.escape(ob["verus_version"]) + r"$", version):
        return finish("unsupported", None, "Verus launcher version missing or differs from verus_version")
    absent = properties_present(root, ob, argv)
    if absent:
        return finish("violated", None, "property-omitted from the actual invocation: " + ", ".join(absent))
    run_root, snap_base = root, None
    if isolation == "snapshot":
        snap_base, run_root = make_snapshot(root, evidence_dir, ob)
        snap_ident, _, _, _ = identity(run_root, ob, os.path.join(run_root, ".fv-no-evidence"), version)
        if snap_ident != ident:  # source moved while copying: bind to neither
            shutil.rmtree(snap_base, ignore_errors=True)
            return finish("inconclusive", None, "inputs-changed-during-run: source changed while snapshotting")
    try:
        run_cwd = os.path.join(run_root, ob.get("cwd", "."))
        if ob["backend"] == "verus":
            if len(ob["properties"]) < 2:
                return finish("unsupported", None, "name both the independent caller and the Verus implementation")
            # --no-cheating alone permits explicit trust. Check the actual crate before execution.
            with open(os.path.join(run_cwd, argv[-1]), "rb") as src:
                if src.readline().strip() != b"#![verus::untrusted]":
                    return finish("unsupported", None, "start the locked crate root with #![verus::untrusted]")
        rc, out, timed_out, secs = execute(argv, run_cwd, ob.get("timeout_s", 600))
        rec["seconds"] = round(secs, 2)
        if rc is None:
            return finish("tool-error", None, out)
        after, _, _, _ = identity(run_root, ob, os.path.join(run_root, ".fv-no-evidence") if snap_base else evidence_dir, version)
    finally:
        if snap_base:
            shutil.rmtree(snap_base, ignore_errors=True)
    if snap_base:
        source_now, _, _, _ = identity(root, ob, evidence_dir, version)
        rec["source_changed_during_run"] = source_now != ident
    if timed_out:
        return finish("inconclusive", None, f"timeout after {ob.get('timeout_s', 600)}s: exploration incomplete", rc=rc, log=out)
    outcome, kind, reason, details = CLASSIFIERS[ob["backend"]](rc, out, ob)
    go_cmd = ob["backend"] == "command" and bool(ob.get("properties"))
    events = go_test_events(out) if go_cmd else []
    text = go_cmd and GO_TEXT.search(out)
    if events and text:  # a forged event line beside text output must not switch the run into event mode
        outcome, kind, reason = "inconclusive", None, "mixed go test output: JSON events beside unwrapped text lines"
    elif events:  # go test -json, directly or through an adapter that passes its events through
        outcome, kind, reason, details = classify_go_events(rc, events, ob["properties"], bool(ob.get("witness")),
                                                            (outcome, kind, reason), ob.get("witness_signature"))
    elif text or (go_cmd and is_go_test(argv)):
        outcome, kind, reason = "inconclusive", None, ("go test text output names a skipped test and exits 0, "
                                                       "and carries no package: run go test -json")
    elif ob["backend"] == "command" and outcome == "satisfied" and ob.get("properties"):
        lines = out.splitlines()
        named = {p: [" ".join(lines[i:i + 2]) for i, ln in enumerate(lines)  # verbose runners may wrap to the next line
                     if re.search(r"(?<![\w.])" + re.escape(p) + r"(?![\w])", ln)] for p in ob["properties"]}
        unseen = [p for p, lines in named.items() if not lines]
        skipped = [p for p, lines in named.items() if any(SKIP_WORD.search(ln) for ln in lines)]
        if unseen:  # exit 0 with nothing selected (e.g. go test -skip, an empty -run) is not an observation
            outcome, kind, reason = "inconclusive", None, "declared check(s) not observed in the command output: " + ", ".join(unseen)
        elif skipped:  # unittest/pytest/cargo report a skipped or ignored test on the line that names it
            outcome, kind, reason = "inconclusive", None, "declared check(s) reported skipped: " + ", ".join(skipped)
    if ob.get("witness"):
        # A feasibility witness must be FOUND (the tool reports the 'never X' property violated) by an
        # execution, not by a seeded initial state.
        declared = set(ob.get("properties", []))
        hit = sorted(declared & set(details.get("violated", [])))
        if ob["backend"] in TLC_FAMILY and outcome == "violated" and kind and not (rc == 12 and hit):
            outcome, kind, reason = "violated", None, f"witness not established: {reason} is not a violation of a declared witness property"
        elif outcome == "violated" and kind and ob["backend"] in TLC_FAMILY and not re.search(r"(?m)^State 2:", out):
            outcome, kind, reason = "violated", None, "witness violated in an initial state (seeded), not reached by any action"
        elif outcome == "violated" and kind and ob["backend"] == "command" and not details.get("go_tests") and not (
                ob.get("witness_signature") and re.search(ob["witness_signature"], out)):
            # any failure (an import error, a missing fixture) would otherwise count as the behaviour reached
            outcome, kind, reason = "inconclusive", None, ("command witness failed without its declared "
                                                           "witness_signature in the output: not shown to be the intended behaviour")
        elif outcome == "violated" and kind:
            outcome, reason = "satisfied", "witness reached: " + reason
        elif outcome == "satisfied":
            outcome, kind, reason = "violated", None, "witness unreachable: intended behavior is impossible in the model (vacuity)"
    if after != ident:
        return finish("inconclusive", None, "inputs-changed-during-run: result not bound to either tree", details, rc, out)
    return finish(outcome, kind, reason, details, rc, out)


# ---------------------------------------------------------------- lock, status, gate, attest

def lock_path(manifest_path):
    return os.path.join(os.path.dirname(manifest_path), "laws.lock")


def read_lock(manifest_path):
    try:
        with open(lock_path(manifest_path), "rb") as f:
            raw = f.read()
    except FileNotFoundError:
        return None, None
    return json.loads(raw), hashlib.sha256(raw).hexdigest()


def lock_findings(root, manifest_path, obligations, evidence_dir, lock):
    if lock is None:
        return {"*": "laws-lock-missing"}
    locked = lock.get("obligations", {})
    out = {}
    for ob in obligations:
        if ob["id"] not in locked:
            out[ob["id"]] = "law-added-unratified"
        elif locked[ob["id"]] != law_digest(root, ob, evidence_dir):
            out[ob["id"]] = "law-changed-unratified"
    declared = {ob["id"] for ob in obligations}
    for oid in locked:
        if oid not in declared:
            out[oid] = "law-removed-unratified"
    out.update(live_control_findings(manifest_path, lock))
    return out


def gate_verdict(rec, ob, lockf):
    if "*" in lockf:
        return False, lockf["*"]
    if ob["id"] in lockf:
        return False, lockf[ob["id"]]
    if rec.get("source_changed_during_run"):
        return False, "inputs-changed-during-run: the checked snapshot is not the current tree"
    if ob["subject"] == "implementation" and rec.get("correspondence_state") not in (None, "current"):
        return False, (f"correspondence-{rec.get('correspondence_state')}: implementation inputs differ from the "
                       "reviewed mapping; re-review the mapping, then `fv.py lock`")
    if rec["outcome"] != "satisfied":
        return False, rec["outcome"] + ": " + rec.get("reason", "")
    if rec.get("evidence_kind") not in required_kinds(ob):
        return False, f"weaker-than-required: produced {rec.get('evidence_kind')}, required {required_kinds(ob)}"
    return True, ("reused: " if rec.get("reused") else "") + rec.get("reason", "")


def print_table(rows):
    w = max([len(r[0]) for r in rows] + [10])
    for r in rows:
        print(f"{r[0]:<{w}}  {r[1]:<14} {r[2]:<28} {r[3]}")


def cmd_run(args, root, manifest_path, evidence_dir, obligations, gate=False):
    if gate and args.select:
        print("gate refuses --select: a partial selection is not the required suite", file=sys.stderr)
        return 3
    selected = [o for o in obligations if not args.select or o["id"] in args.select]
    unknown = sorted(set(args.select or []) - {o["id"] for o in obligations})
    if unknown:
        print("unknown obligation ids: " + ", ".join(unknown), file=sys.stderr)
        return 3
    if gate:
        selected = list(obligations)  # optional ones run and are reported, never gate
    if not selected or (gate and not any(o["required"] for o in obligations)):
        print("not-applicable: no required obligations selected (this is not a pass)")
        return 2
    lock, lock_at_start = read_lock(manifest_path)
    if lock is None:
        print(f"{'gate' if gate else 'run'}: laws.lock missing — run `fv.py lock` and have the owner review it",
              file=sys.stderr)
        return 1
    locked_laws = lock.get("obligations", {})
    lockf = lock_findings(root, manifest_path, obligations, evidence_dir, lock)
    parsed_manifest = LOADED_MANIFEST_SHA256[os.path.realpath(manifest_path)]
    rows, summary, identities = [], [], []
    ok_all = True
    for ob in selected:
        rec = run_obligation(root, ob, evidence_dir, reuse=args.reuse, lock=lock)
        identities.append(rec["identity"])
        if rec["law_digest"] != locked_laws.get(ob["id"]):
            lockf.setdefault(ob["id"], "law-changed-unratified")
        ok, why = gate_verdict(rec, ob, lockf)
        if (ob["required"] or ob["id"] in lockf) and not ok:
            ok_all = False  # an unratified law change fails the gate even on optional obligations
        rows.append((ob["id"], rec["outcome"], rec.get("evidence_kind") or "-",
                     ("PASS " if ok else "FAIL ") + ("" if ob["required"] else "[optional] ") + why[:160]))
        summary.append({"obligation": ob["id"], "required": ob["required"], "outcome": rec["outcome"],
                        "evidence_kind": rec.get("evidence_kind"), "gate_ok": ok, "why": why,
                        "check_reason": rec.get("reason", ""),
                        "reused": rec.get("reused", False)})
    stale = {}
    for i, ob in enumerate(selected):
        if summary[i]["gate_ok"]:
            now_ident, _, _, _ = identity(root, ob, evidence_dir, tool_version(root, ob))
            if now_ident != identities[i]:
                stale[ob["id"]] = "stale-at-summary: inputs changed after this obligation was checked"
    # Re-check all declared laws after freshness probes (which can run tool version commands).
    final_findings = lock_findings(root, manifest_path, obligations, evidence_dir, lock)
    ok_all = ok_all and not final_findings
    for i, ob in enumerate(selected):
        why = final_findings.get(ob["id"], stale.get(ob["id"]))
        if why is not None:
            summary[i].update(gate_ok=False, why=why)
            rows[i] = (rows[i][0], rows[i][1], rows[i][2], "FAIL " + ("" if ob["required"] else "[optional] ") + why)
            if ob["required"]:
                ok_all = False
    # A lock finding decides the gate, but must not hide why a check itself failed.
    for i, record in enumerate(summary):
        reason = record["check_reason"]
        if record["outcome"] != "satisfied" and reason and reason not in record["why"]:
            rows[i] = (*rows[i][:3], f"{rows[i][3]} | check: {reason[:160]}")
    for label, before, path in (("manifest", parsed_manifest, manifest_path),
                                ("laws.lock", lock_at_start, lock_path(manifest_path))):
        if before != existing_digest(path):
            ok_all = False
            rows.append(("*", "-", "-", f"FAIL {label}-changed-during-run: results belong to the bytes parsed at start"))
    selected_ids = {ob["id"] for ob in selected}
    for oid, why in (lockf | final_findings).items():
        if oid not in selected_ids:
            ok_all = False
            rows.append((oid, "-", "-", "FAIL " + why))
    print_table(rows)
    scope = "required-suite" if gate else ("partial-selection" if args.select else "all-declared")
    result = {"schema": "fv-summary/1", "scope": scope, "manifest": os.path.relpath(manifest_path, root),
              "manifest_sha256": parsed_manifest, "at": now(), "pass": ok_all, "obligations": summary}
    os.makedirs(evidence_dir, exist_ok=True)
    with open(os.path.join(evidence_dir, "summary.json"), "w") as f:
        json.dump(result, f, indent=1)
    print(f"scope={scope} pass={str(ok_all).lower()}")
    return 0 if ok_all else 1


def cmd_status(root, manifest_path, evidence_dir, obligations):
    lock, _ = read_lock(manifest_path)
    lockf = lock_findings(root, manifest_path, obligations, evidence_dir, lock)
    rows = []
    for ob in obligations:
        rec = load_record(evidence_dir, ob["id"])
        if rec is None:
            state = "no-evidence"
        else:
            ident, groups, _, _ = identity(root, ob, evidence_dir, tool_version(root, ob))
            state = "fresh" if ident == rec.get("identity") else "stale"
            if state == "stale" and rec.get("runner") != RUNNER_DIGEST:
                state += " (runner)"  # the vendored fv.py changed: rerun once, inputs may be unchanged
            mapping = correspondence_state(ob, groups, lock)
            if mapping not in (None, "current"):
                state += f" (mapping {mapping})"
        rows.append((ob["id"], state, rec.get("outcome", "-") if rec else "-", lockf.get(ob["id"], lockf.get("*", "lock-ok"))))
    print_table(rows)
    return 0


def cmd_lock(root, manifest_path, evidence_dir, obligations):
    data = {"schema": "fv-laws-lock/1", "manifest": os.path.relpath(manifest_path, root),
            "obligations": {o["id"]: law_digest(root, o, evidence_dir) for o in obligations},
            "correspondence": {o["id"]: impl_digest(digest_inputs(root, o, evidence_dir)[0])
                               for o in obligations if o.get("correspondence", "none") != "none"},
            "controls": controls_digests(read_controls(manifest_path))}
    old, _ = read_lock(manifest_path)
    with open(lock_path(manifest_path), "w") as f:
        json.dump(data, f, indent=1, sort_keys=True)
        f.write("\n")
    changed = sorted(k for k in set(data["obligations"]) | set((old or {}).get("obligations", {}))
                     if data["obligations"].get(k) != (old or {}).get("obligations", {}).get(k))
    changed += sorted("control " + k for k in set(data["controls"]) | set((old or {}).get("controls", {}))
                      if data["controls"].get(k) != (old or {}).get("controls", {}).get(k))
    print("laws.lock written; changed obligations: " + (", ".join(changed) or "none"))
    print("This is a proposed law-meaning change until the owner reviews the lock diff.")
    return 0


def cmd_attest(args, root, manifest_path, evidence_dir, obligations):
    ob = next((o for o in obligations if o["id"] == args.obligation), None)
    if ob is None:
        print(f"refused: unknown obligation {args.obligation}")
        return 1
    rec = load_record(evidence_dir, ob["id"])
    if rec is None:
        print("refused: no evidence record")
        return 1
    art = os.path.relpath(os.path.realpath(args.artifact), os.path.realpath(root))
    recorded = rec.get("inputs", {}).get("artifact_inputs", {})
    if len(recorded) != 1:
        print(f"refused: {ob['id']} must declare exactly one evaluated artifact to attest (found {len(recorded)})")
        return 1
    if art not in recorded:
        print(f"refused: {art} is not an artifact input of {ob['id']}")
        return 1
    actual = sha256_file(args.artifact)
    if actual != recorded[art]:
        print(f"refused: artifact digest {actual[:12]} != checked {recorded[art][:12]} (substituted or changed)")
        return 1
    lock, _ = read_lock(manifest_path)
    lockf = lock_findings(root, manifest_path, obligations, evidence_dir, lock)
    ident, _, _, _ = identity(root, ob, evidence_dir, tool_version(root, ob))
    if ident != rec.get("identity"):
        print("refused: evidence is stale for the current inputs/configuration")
        return 1
    ok, why = gate_verdict(rec, ob, lockf)
    print(("accepted: " if ok else "refused: ") + why + f" [artifact sha256 {actual}]")
    return 0 if ok else 1


def cmd_lock_diff(args, root, manifest_path):
    rel = os.path.relpath(lock_path(manifest_path), root)
    p = subprocess.run(["git", "-C", root, "show", f"{args.base}:{rel}"], capture_output=True, text=True)
    base = json.loads(p.stdout).get("obligations", {}) if p.returncode == 0 else {}
    lock, _ = read_lock(manifest_path)
    cur = (lock or {}).get("obligations", {})
    changes = [(k, "added" if k not in base else "removed" if k not in cur else "meaning-changed")
               for k in sorted(set(base) | set(cur)) if base.get(k) != cur.get(k)]
    base_map = json.loads(p.stdout).get("correspondence", {}) if p.returncode == 0 else {}
    cur_map = (lock or {}).get("correspondence", {})
    changes += [(k, "mapping-reviewed-against-new-implementation") for k in sorted(set(base_map) | set(cur_map))
                if base_map.get(k) != cur_map.get(k)]
    base_c = json.loads(p.stdout).get("controls", {}) if p.returncode == 0 else {}
    cur_c = (lock or {}).get("controls", {})
    changes += [("control " + k, "control-" + ("added" if k not in base_c else "removed" if k not in cur_c else "changed"))
                for k in sorted(set(base_c) | set(cur_c)) if base_c.get(k) != cur_c.get(k)]
    for k, kind in changes:
        print(f"law-change {kind}: {k} (requires owner review through the repository's review mechanism)")
    if not changes:
        print(f"no law-meaning change vs {args.base}")
    return 1 if changes else 0


CONTROL_KEYS = {"id", "obligation", "property", "expect_outcome", "expect_signature", "expect_replay", "edit", "why"}


def controls_path(manifest_path):
    return os.path.join(os.path.dirname(manifest_path), "controls.toml")


def read_controls(manifest_path):
    p = controls_path(manifest_path)
    if not os.path.isfile(p):
        return []
    with open(p, "rb") as f:
        return tomllib.load(f).get("control", [])


def controls_digests(controls):
    if not isinstance(controls, list) or not all(isinstance(c, dict) for c in controls):
        raise ManifestError("controls.toml must contain [[control]] entries")
    out = {}
    for c in controls:
        cid = c.get("id")
        if not isinstance(cid, str) or cid in out:
            raise ManifestError("every control must have a unique string id")
        out[cid] = hashlib.sha256(json.dumps(c, sort_keys=True, default=str).encode()).hexdigest()
    return out


def control_findings(current, lock):
    if lock is None:
        return {"*": "laws-lock-missing"}
    locked = lock.get("controls", {})
    out = {}
    for cid in sorted(current.keys() | locked.keys()):
        if current.get(cid) != locked.get(cid):
            kind = "added" if cid not in locked else "removed" if cid not in current else "changed"
            out["control:" + cid] = f"control-{kind}-unratified"
    return out


def live_control_findings(manifest_path, lock):
    try:
        return control_findings(controls_digests(read_controls(manifest_path)), lock)
    except (OSError, ManifestError, tomllib.TOMLDecodeError, UnicodeError) as exc:
        return {"control:*": f"controls-invalid: {exc}"}


def editable_files(root, ob, evidence_dir):
    """A control mutates the subject, never the law: implementation/artifact inputs, minus law inputs (for a
    model subject the model IS the law input and the subject)."""
    law, _ = resolve_inputs(root, ob.get("law_inputs", []), evidence_dir)
    subj, _ = resolve_inputs(root, ob.get("impl_inputs", []) + ob.get("artifact_inputs", []), evidence_dir)
    return set(law) if ob["subject"] == "model" else set(subj) - set(law)


def check_controls(root, controls, obligations, evidence_dir):
    """Static rules: each control names the law's own failure, cannot match it from its own edit text, and edits
    only the subject. Returns the controls or raises ManifestError."""
    by_id, seen = {o["id"]: o for o in obligations}, set()
    if not controls:
        raise ManifestError("controls.toml has no [[control]] entries")
    for c in controls:
        cid = c.get("id", "?")
        unknown = sorted(set(c) - CONTROL_KEYS)
        if unknown:  # a misspelt key would be a silent no-op oracle
            raise ManifestError(f"control {cid}: unknown keys {unknown}")
        for key in ("id", "obligation", "expect_outcome", "edit"):
            if key not in c:
                raise ManifestError(f"control {cid}: missing {key}")
        if cid in seen:
            raise ManifestError(f"control {cid}: duplicate id")
        seen.add(cid)
        ob = by_id.get(c["obligation"])
        if ob is None:
            raise ManifestError(f"control {cid}: unknown obligation {c['obligation']}")
        allowed_outcomes = ("unproved", "satisfied") if ob["backend"] == "verus" else ("violated", "satisfied")
        if c["expect_outcome"] not in allowed_outcomes:
            raise ManifestError(f"control {cid}: expect_outcome must be one of {allowed_outcomes} (an error never detects)")
        if ob["backend"] == "verus":
            before = ob.get("verus_replay")
            if not isinstance(before, str) or not before.strip():
                raise ManifestError(f"control {cid}: declare verus_replay for the locked executable example")
            if c["expect_outcome"] == "unproved":
                if not unique_names([before, c.get("expect_replay")]):
                    raise ManifestError(f"control {cid}: expect_replay must name a distinct forbidden output")
            elif "expect_replay" in c:
                raise ManifestError(f"control {cid}: valid neighbor must keep the original output")
        elif "expect_replay" in c:
            raise ManifestError(f"control {cid}: expect_replay is only supported for Verus")
        edits = c["edit"]
        if not isinstance(edits, list) or not edits or not all(
                isinstance(e, dict) and {"file", "find", "replace"} <= set(e) <= {"file", "find", "replace", "count"}
                and isinstance(e.get("count", 1), int) and e.get("count", 1) >= 1 for e in edits):
            raise ManifestError(f"control {cid}: edit must be a non-empty list of {{file, find, replace[, count]}}")
        allowed = editable_files(root, ob, evidence_dir)
        for e in edits:
            if os.path.normpath(e["file"]) not in allowed:
                raise ManifestError(f"control {cid}: {e['file']} is not an implementation input of {ob['id']} "
                                    "(a control edits the subject, never the law's own check)")
        if c["expect_outcome"] == "satisfied":
            continue
        props = ob.get("properties", [])
        if props and not ob.get("witness") and c.get("property") not in props:
            raise ManifestError(f"control {cid}: property must name which of {props} the defect violates")
        sig = c.get("expect_signature")
        if not isinstance(sig, str) or not sig or re.search(sig, ""):
            raise ManifestError(f"control {cid}: expect_signature must name the law's own failure (and not match "
                                "an empty log); otherwise any failure, a compile error included, would count")
        if any(re.search(sig, e["find"]) or re.search(sig, e["replace"]) for e in edits):
            raise ManifestError(f"control {cid}: expect_signature matches the control's own edit text; a crash "
                                "that echoes the mutated line would count as the law's failure")
    return controls


def replay_verus(copy, base, ob, rec, ev):
    """Observe the locked example on these bytes. This path can never establish a proof."""
    cwd = os.path.join(copy, rec["cwd"])
    exe = os.path.join(base, "replay")
    argv = rec["command"]
    compile_cmd = [argv[0], "--crate-type=bin", "--no-verify", "--compile", argv[-1], "-o", exe]
    for phase, cmd in (("compile", compile_cmd), ("execute", [exe])):
        rc, output, timeout, _ = execute(cmd, cwd, ob.get("timeout_s", 600))
        if timeout or rc != 0:
            return f"Verus replay {phase} failed (exit {rc}, timeout={timeout})"
    if identity(copy, ob, ev, rec["tool_version"])[0] != rec["identity"]:
        return "inputs changed during Verus replay"
    rec["replay"] = output.removesuffix("\n")
    return None


def run_in_copy(root, evidence_dir, ob, edits=()):
    """Run one obligation in a disposable copy, after applying edits. Returns (record, log) or (None, why)."""
    base, copy = make_snapshot(root, evidence_dir, ob)
    try:
        copy = os.path.realpath(copy)
        for e in edits:
            target = os.path.realpath(os.path.join(copy, e["file"]))
            if not target.startswith(copy + os.sep) or not os.path.isfile(target):
                return None, f"{e['file']}: not a file inside the project"
            with open(target, encoding="utf-8", newline="") as f:  # keep CRLF bytes as they are
                text = f.read()
            n, want = (text.count(e["find"]) if e["find"] else 0), e.get("count", 1)
            if n != want or e["find"] == e["replace"]:  # an unexpected match may hit the wrong site
                return None, (f"{e['file']}: anchor matches {n} times, declared {want}; it must match exactly that "
                              "often and change the text (update this control)")
            with open(target, "w", encoding="utf-8", newline="") as f:
                f.write(text.replace(e["find"], e["replace"]))
        ev = os.path.join(copy, os.path.relpath(evidence_dir, root))
        rec = run_obligation(copy, ob, ev)
        if ob["backend"] == "verus" and (rec["outcome"] == "satisfied" or rec["details"].get("unproved_postcondition")):
            problem = replay_verus(copy, base, ob, rec, ev)
            if problem:
                return None, problem
        log = ""
        if rec.get("log") and os.path.isfile(os.path.join(ev, rec["log"])):
            with open(os.path.join(ev, rec["log"]), encoding="utf-8", errors="replace") as f:
                log = f.read()
        return rec, log + "\n" + rec.get("reason", "")
    finally:
        shutil.rmtree(base, ignore_errors=True)


def attributed(c, rec, log, props):
    """Did the declared property itself fail? The classifier's per-property details decide where it records
    them (Go events, TLC invariants); elsewhere a log line must match the signature AND name the property."""
    prop, d = c.get("property"), rec.get("details") or {}
    if not prop:
        return True
    if rec.get("backend") == "kani":
        return prop in props and any(re.search(c["expect_signature"], label) for label in d.get("failed_assertions", []))
    if "go_tests" in d:
        return any("fail" in acts for acts in d["go_tests"].get(prop, {}).values())
    if d.get("violated"):
        return prop in d["violated"]
    if "violated" in d and len(props) == 1:  # TLC temporal violations name no property; one declared property
        return True                           # is then the only one that can have failed (residual: extra .cfg properties)
    named = re.compile(r"(?<![\w.])" + re.escape(prop) + r"(?![\w])")
    return any(re.search(c["expect_signature"], ln) and named.search(ln) for ln in log.splitlines())


def control_verdict(c, rec, log, baseline_log, ob_props=()):
    outcome, why = rec["outcome"], f"{rec['outcome']}: {rec.get('reason', '')}"
    if c["expect_outcome"] == "satisfied":
        return ("HELD", why) if outcome == "satisfied" else ("REJECTED-VALID", why)
    if outcome == "satisfied":
        return "SURVIVED", why
    if c["expect_outcome"] == "unproved":
        if (rec.get("backend") == "verus" and outcome == "inconclusive" and c.get("property")
                and rec["details"].get("unproved_postcondition") == c["property"]
                and re.search(c["expect_signature"], log) and not re.search(c["expect_signature"], baseline_log)):
            return "KILLED", "named Verus postcondition unproved on planted mutant (no counterexample inferred)"
        return "MISMATCH", "expected the named Verus postcondition failure: " + why
    if outcome != "violated":  # a mutant that stops the check from reaching a verdict detected nothing
        return ("TOOL-ERROR" if outcome == "tool-error" else outcome.upper()), why
    crash = ((rec.get("details") or {}).get("go_crash") or {}).get(c.get("property"))
    if crash and not re.search(c["expect_signature"], crash):  # a crash shows the product can crash, not the law
        return "TOOL-ERROR", "the declared test crashed (" + crash + "); declare the crash in expect_signature if it is the law"
    if not re.search(c["expect_signature"], log) or re.search(c["expect_signature"], baseline_log) \
            or not attributed(c, rec, log, ob_props):
        return "MISMATCH", "violated, but not by the declared property and signature: " + why
    return "KILLED", why


def cmd_controls(root, manifest_path, evidence_dir, obligations):
    if not os.path.isfile(controls_path(manifest_path)):
        print(f"not-applicable: no controls at {os.path.relpath(controls_path(manifest_path), root)} (this is not a pass)")
        return 2
    lock, lock_at_start = read_lock(manifest_path)
    try:
        controls = read_controls(manifest_path)
        if not isinstance(controls, list) or not all(isinstance(c, dict) for c in controls):
            raise ManifestError("controls.toml must contain [[control]] entries")
        check_controls(root, controls, obligations, evidence_dir)
        parsed_digests = controls_digests(controls)
    except (ManifestError, tomllib.TOMLDecodeError, re.error) as exc:
        print(f"controls error: {exc}", file=sys.stderr)
        return 3
    unratified = control_findings(parsed_digests, lock)
    for ob in obligations:
        if ob["backend"] in ("verus", "kani") and (lock or {}).get("obligations", {}).get(ob["id"]) != law_digest(root, ob, evidence_dir):
            print(f"FAIL {ob['id']}: Rust controls require a current law lock")
            return 1
    for k, v in unratified.items():
        print(f"FAIL {k}: {v} (run `fv.py lock` and have the owner review the lock diff)")
    by_id, baselines, results = {o["id"]: o for o in obligations}, {}, []
    for c in controls:
        if "*" in unratified or "control:" + c["id"] in unratified:
            continue
        ob = by_id[c["obligation"]]
        if ob["id"] not in baselines:  # the unmutated subject must pass, or every mutant 'fails' for free
            baselines[ob["id"]] = run_in_copy(root, evidence_dir, ob)
        base_rec, base_log = baselines[ob["id"]]
        if base_rec is None or base_rec["outcome"] != "satisfied":
            verdict, why = "BASELINE-RED", base_log if base_rec is None else "the unmutated project does not satisfy this obligation"
        elif ob["backend"] == "verus" and base_rec["replay"] != ob["verus_replay"]:
            verdict, why = "BASELINE-RED", "original executable does not reproduce verus_replay"
        else:
            rec, log = run_in_copy(root, evidence_dir, ob, c["edit"])
            if rec is None:
                verdict, why = "NOT-APPLIED", log
            elif ob["backend"] == "verus" and "replay" in rec and rec["replay"] != c.get("expect_replay", ob["verus_replay"]):
                verdict, why = "MISMATCH", "executable did not reproduce the declared output"
            else:
                verdict, why = control_verdict(c, rec, log, base_log, ob.get("properties", []))
                if verdict in ("KILLED", "HELD") and "replay" in rec:
                    why = f"replayed {rec['replay']!r} | {why}"
        results.append((c["id"], ob["id"], verdict, why))

    drift = live_control_findings(manifest_path, lock)
    lock_changed = lock_at_start != existing_digest(lock_path(manifest_path))
    for key, reason in drift.items():
        if key not in unratified:
            print(f"FAIL {key}: {reason}")
    if lock_changed:
        print("FAIL laws.lock-changed-during-run: results belong to the bytes parsed at start")
    ok_all, killed, held = not (unratified or drift or lock_changed), set(), set()
    for cid, oid, verdict, why in results:
        # A prospective kill counts only while its executed definition is still ratified.
        if lock_changed:
            verdict, why = "RATIFICATION-DRIFT", "laws.lock-changed-during-run"
        elif "control:" + cid in drift or "control:*" in drift:
            verdict, why = "RATIFICATION-DRIFT", drift.get("control:" + cid, drift.get("control:*"))
        ok_all = ok_all and verdict in ("KILLED", "HELD")
        if verdict == "KILLED":
            killed.add(oid)
        elif verdict == "HELD":
            held.add(oid)
        print(f"{verdict} {cid} ({oid}): {why[:200]}")
    for ob in obligations:  # an established law needs a known-bad variant it rejects
        if ob["required"] and ob["id"] not in killed:
            ok_all = False
            print(f"UNCONTROLLED {ob['id']}: no control was killed by this required obligation")
        if ob["required"] and ob["backend"] in ("kani", "verus") and ob["id"] not in held:
            ok_all = False
            print(f"UNCONTROLLED {ob['id']}: no valid Rust neighbor held")
    print(f"controls pass={str(ok_all).lower()}")
    return 0 if ok_all else 1


def main(argv=None):
    ap = argparse.ArgumentParser(description="Run declared formal-verification obligations.")
    ap.add_argument("--root", default=".")
    ap.add_argument("--manifest")
    sub = ap.add_subparsers(dest="cmd", required=True)
    r = sub.add_parser("run")
    r.add_argument("--select", nargs="*")
    r.add_argument("--reuse", action="store_true")
    g = sub.add_parser("gate")
    g.add_argument("--reuse", action="store_true")
    g.add_argument("--select", nargs="*")
    sub.add_parser("status")
    sub.add_parser("lock")
    ld = sub.add_parser("lock-diff")
    ld.add_argument("--base", required=True)
    a = sub.add_parser("attest")
    a.add_argument("--obligation", required=True)
    a.add_argument("--artifact", required=True)
    sub.add_parser("controls")
    args = ap.parse_args(argv)
    root = os.path.realpath(args.root)
    try:
        manifest_path, evidence_dir, obligations = load_manifest(root, args.manifest and os.path.realpath(args.manifest))
    except (ManifestError, tomllib.TOMLDecodeError) as exc:
        print(f"manifest error: {exc}", file=sys.stderr)
        return 3
    if args.cmd == "run":
        return cmd_run(args, root, manifest_path, evidence_dir, obligations)
    if args.cmd == "gate":
        return cmd_run(args, root, manifest_path, evidence_dir, obligations, gate=True)
    if args.cmd == "status":
        return cmd_status(root, manifest_path, evidence_dir, obligations)
    if args.cmd == "lock":
        return cmd_lock(root, manifest_path, evidence_dir, obligations)
    if args.cmd == "lock-diff":
        return cmd_lock_diff(args, root, manifest_path)
    if args.cmd == "controls":
        return cmd_controls(root, manifest_path, evidence_dir, obligations)
    return cmd_attest(args, root, manifest_path, evidence_dir, obligations)


if __name__ == "__main__":
    sys.exit(main())
