#!/usr/bin/env python3
"""Verify dialect route removal in an isolated scratch copy (never mutates real repo source).

Checks:
1) Dependency policy: removing a route still referenced by a surviving route's code_deps is
   refused non-zero BEFORE any file is touched; --cascade-dependents is covered by topological
   leaf-first removal order (each leaf removed individually succeeds).
2) Leaf-first partial removals over every route in patchset.ROUTES in an isolated scratch copy:
   - surviving code compiles in model_center and engine (incl. engine dialect & dialect-cli while surviving)
   - affected model-center unit tests pass (incl. TestDialectLedgerMatchesCompiledRegistries)
   - removed model/component/scene IDs are gone while survivors remain
3) After last route removal (core auto-removed), all pre-existing Go files and touched files match
   `git rev-parse <BASE_REF>:<path>` byte-for-byte and no new dialect files remain.
4) Disk cleanup scope on synthetic lab directories under W:/QoderCN:
   - exclusive route assets removed;
   - cross-route shared models/model_dirs/venvs (referenced via surviving routes' uses_* or models)
     are preserved while referenced and deleted once their last user route is removed;
   - manifest entries and execution bindings cleaned surgically;
   - protected path guardrails enforced.
"""
from __future__ import annotations

import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import time

SCRIPT_DIR = Path(__file__).resolve().parent
REPO = SCRIPT_DIR.parents[3]
PY = sys.executable
GO = r"C:\Program Files\Go\bin\go.exe" if Path(r"C:\Program Files\Go\bin\go.exe").is_file() else "go"

# Pre-dialect r4 baseline from which feature/dialect-conversion branched (before dialect code was committed).
BASE_REF = os.environ.get("DIALECT_BASE_REF", "a959a183")

GO_ENV = dict(os.environ)
GO_ENV["GOTOOLCHAIN"] = "go1.25.5"
GO_ENV["GOPROXY"] = "https://goproxy.cn,direct"
GO_ENV["GOFLAGS"] = "-mod=readonly"
GO_ENV.pop("HTTP_PROXY", None)
GO_ENV.pop("HTTPS_PROXY", None)


def run(args, cwd=None, env=None):
    r = subprocess.run([str(a) for a in args], cwd=str(cwd) if cwd else None, env=env or GO_ENV, capture_output=True, text=True, encoding="utf-8", errors="replace")
    return r.returncode, r.stdout + r.stderr


def copy_module_tree(dst_root: Path):
    for mod_rel in ("src/model_center", "src/engine"):
        src_base = (REPO / mod_rel).resolve()
        dst = dst_root / mod_rel

        def ignore_cb(directory, names, _base=src_base):
            cur = Path(directory).resolve()
            out = {n for n in names if n in ("__pycache__", ".git")}
            if cur == _base:
                out.update(n for n in names if n in ("build", "bin"))
            return list(out)

        shutil.copytree(REPO / mod_rel, dst, ignore=ignore_cb)


def assert_route_presence(repo_dir: Path, must_have_models=(), must_not_have_models=(), must_have_scenes=(), must_not_have_scenes=()):
    cat_dir = repo_dir / "src/model_center"
    probe = cat_dir / "dialect_presence_probe_test.go"
    probe.write_text(
        "package main\n"
        "import (\"testing\"; \"github.com/aura-bootstrap/apexgod_model_center/internal/integration\")\n"
        f"func TestDialectPresenceProbe(t *testing.T) {{\n"
        "  ids := map[string]bool{}; for _, m := range catalog() { ids[m.ID] = true }\n"
        "  scenes := map[string]bool{}; for _, s := range integration.RuntimeScenes() { scenes[s.ID] = true }\n"
        f"  for _, m := range {json.dumps(list(must_have_models))} {{ if !ids[m] {{ t.Errorf('missing model %s', m) }} }}\n"
        f"  for _, m := range {json.dumps(list(must_not_have_models))} {{ if ids[m] {{ t.Errorf('leftover model %s', m) }} }}\n"
        f"  for _, s := range {json.dumps(list(must_have_scenes))} {{ if !scenes[s] {{ t.Errorf('missing scene %s', s) }} }}\n"
        f"  for _, s := range {json.dumps(list(must_not_have_scenes))} {{ if scenes[s] {{ t.Errorf('leftover scene %s', s) }} }}\n"
        "}\n",
        encoding="utf-8",
        newline="\n",
    )
    try:
        rc, out = run([GO, "test", "-count=1", "-run", "TestDialectPresenceProbe", "."], cwd=cat_dir / "cmd" / "apexgod-model-center")
        if rc != 0:
            raise AssertionError(f"presence probe failed: {out[-3000:]}")
    finally:
        if probe.exists():
            probe.unlink()


def leaf_first_order(routes: dict, active_keys: list[str]) -> list[str]:
    remaining = list(active_keys)
    order = []
    while remaining:
        picked = None
        for rk in sorted(remaining):
            dependents = [o for o in remaining if o != rk and rk in (routes[o].get("code_deps") or [])]
            if not dependents:
                picked = rk
                break
        if picked is None:
            raise AssertionError(f"code_deps cycle among remaining routes: {sorted(remaining)}")
        order.append(picked)
        remaining.remove(picked)
    return order


def sha256_bytes(b: bytes) -> str:
    return hashlib.sha256(b).hexdigest()


def main():
    sys.path.insert(0, str(SCRIPT_DIR))
    import patchset
    import remove_dialect_routes as rdr

    patchset.validate_routes_table()
    all_keys = sorted(patchset.ROUTES.keys())
    order = leaf_first_order(patchset.ROUTES, all_keys)

    # Choose a dependency pair for negative tests if any route has code_deps.
    dep_pair = None
    for rk in all_keys:
        deps = [d for d in (patchset.ROUTES[rk].get("code_deps") or []) if d in patchset.ROUTES]
        if deps:
            dep_pair = (deps[0], rk)  # removing deps[0] while rk survives must be refused
            break

    scratch_base = Path(rf"W:\QoderCN\dialect-removal-verify-{int(time.time())}")
    if scratch_base.exists():
        shutil.rmtree(scratch_base)
    results = {
        "scratch": str(scratch_base),
        "base_ref": BASE_REF,
        "removal_order": order,
        "steps": [],
        "negative_dependency_checks": [],
        "disk_checks": [],
    }
    try:
        # ---- Negative code-removal check on a dedicated scratch copy (never mutates files on refusal) ----
        if dep_pair is not None:
            neg_root = scratch_base / "neg_code"
            copy_module_tree(neg_root)
            shutil.copy2(SCRIPT_DIR / "dialect_experiment_ledger.json", neg_root / "src/model_center/external/dialect/dialect_experiment_ledger.json")
            ps_neg = neg_root / "src/model_center/external/dialect/patchset.py"
            ledger_neg = neg_root / "src/model_center/external/dialect/dialect_experiment_ledger.json"
            types_rel = neg_root / "src/model_center/internal/runtimejobs/types.go"
            before = (sha256_bytes(ledger_neg.read_bytes()), sha256_bytes(types_rel.read_bytes()))
            target, dependent = dep_pair
            rc, out = run([PY, str(ps_neg), "remove", "--routes", target, "--reason", "负向验证：不得删除仍被依赖的路线"],
                          env=dict(os.environ, PYTHONIOENCODING="utf-8"))
            if rc == 0:
                raise AssertionError(f"patchset remove {target} unexpectedly succeeded while {dependent} depends on it")
            after = (sha256_bytes(ledger_neg.read_bytes()), sha256_bytes(types_rel.read_bytes()))
            if before != after:
                raise AssertionError("refused patchset removal still modified files!")
            results["negative_dependency_checks"].append({
                "target": target, "dependent": dependent, "refused_rc": rc, "files_unchanged": True,
            })
            shutil.rmtree(neg_root, ignore_errors=True)

        # ---- Part A: topological leaf-first partial code removals ----
        code_root = scratch_base / "code"
        copy_module_tree(code_root)
        shutil.copy2(SCRIPT_DIR / "dialect_experiment_ledger.json", code_root / "src/model_center/external/dialect/dialect_experiment_ledger.json")

        removed_so_far: list[str] = []
        for step_idx, rk in enumerate(order):
            removed_so_far.append(rk)
            patchset_py = code_root / "src/model_center/external/dialect/patchset.py"
            rc, out = run([PY, str(patchset_py), "remove", "--routes", rk, "--reason", f"自动验证模拟淘汰 {rk}"],
                          env=dict(os.environ, PYTHONIOENCODING="utf-8"))
            if rc != 0:
                raise AssertionError(f"patchset remove {rk} failed:\n{out[-4000:]}")
            results["steps"].append({"removed": rk, "patchset_log_tail": out[-400:]})

            rc, out = run([GO, "build", "./..."], cwd=code_root / "src/model_center")
            if rc != 0:
                raise AssertionError(f"go build model_center after removing {rk} failed:\n{out[-4000:]}")
            rc, out = run([GO, "build", "./modelclient/..."], cwd=code_root / "src/engine")
            if rc != 0:
                raise AssertionError(f"go build engine modelclient after removing {rk} failed:\n{out[-4000:]}")

            rc, out = run([GO, "test", "-count=1", "./internal/runtimejobs", "./internal/integration", "./internal/components", "./cmd/apexgod-model-center"],
                          cwd=code_root / "src/model_center")
            if rc != 0:
                raise AssertionError(f"go test after removing {rk} failed:\n{out[-5000:]}")

            surviving_models, removed_models, surviving_scenes, removed_scenes = [], [], [], []
            for k2, meta in patchset.ROUTES.items():
                if k2 in removed_so_far:
                    removed_models += meta["models"]
                    removed_scenes += meta["scenes"]
                else:
                    surviving_models += meta["models"]
                    surviving_scenes += meta["scenes"]
            assert_route_presence(
                code_root,
                must_have_models=surviving_models, must_not_have_models=removed_models,
                must_have_scenes=surviving_scenes, must_not_have_scenes=removed_scenes,
            )
            results["steps"][-1]["build_and_tests"] = "PASS"

            if step_idx < len(order) - 1:
                rc, out = run([GO, "build", "./internal/dialect/...", "./cmd/dialect-cli"], cwd=code_root / "src/engine")
                if rc != 0:
                    raise AssertionError(f"engine dialect compile failed after partial removal {rk}:\n{out[-4000:]}")
                rc, out = run([GO, "test", "-count=1", "./internal/dialect"], cwd=code_root / "src/engine")
                if rc != 0:
                    raise AssertionError(f"engine dialect go test failed after partial removal {rk}:\n{out[-4000:]}")

        # Full removal: check BASE_REF byte equality & .go file set equality.
        rc, out = run(["git", "ls-tree", "-r", "--name-only", BASE_REF], cwd=REPO, env=os.environ)
        if rc != 0:
            raise AssertionError(f"git ls-tree BASE_REF failed: {out}")
        base_files = {line.strip().replace("\\", "/") for line in out.splitlines() if line.strip()}
        base_go = {f for f in base_files if f.endswith(".go") and (f.startswith("src/model_center/") or f.startswith("src/engine/"))}
        actual_go = set()
        for base_rel in ("src/model_center", "src/engine"):
            for p in (code_root / base_rel).rglob("*.go"):
                rel = str(p.relative_to(code_root)).replace("\\", "/")
                actual_go.add(rel)
        if actual_go != base_go:
            extra = sorted(actual_go - base_go)
            missing = sorted(base_go - actual_go)
            raise AssertionError(f".go file set mismatch after full removal vs BASE_REF: extra={extra[:20]} missing={missing[:20]}")

        touched_preexisting = sorted({it["file"] for it in patchset.HOOKS if it["file"] in base_files})
        check_set = sorted(set(actual_go) | set(touched_preexisting))
        checked = 0
        for rel in check_set:
            p = code_root / rel
            if not p.is_file():
                raise AssertionError(f"file missing after full removal: {rel}")
            want = subprocess.run(["git", "rev-parse", f"{BASE_REF}:{rel}"], cwd=REPO, capture_output=True, text=True).stdout.strip()
            got = subprocess.run(["git", "hash-object", f"--path={rel}", str(p)], cwd=REPO, capture_output=True, text=True).stdout.strip()
            if not want or want != got:
                raise AssertionError(f"file content (git blob id) differs from BASE_REF after full removal: {rel} want={want} got={got}")
            checked += 1
        results["touched_preexisting_files_checked"] = len(touched_preexisting)
        new_files_expected_gone = set(patchset.CORE_NEW_FILES)
        for meta in patchset.ROUTES.values():
            new_files_expected_gone.update(meta.get("new_files") or [])
        still_present_new = sorted(rel for rel in new_files_expected_gone if rel not in base_files and (code_root / rel).exists())
        if still_present_new:
            raise AssertionError(f"new files still exist after full removal: {still_present_new[:20]}")
        results["new_files_absence_checked"] = len(new_files_expected_gone)
        for d in ("src/engine/internal/dialect", "src/engine/cmd/dialect-cli", "src/model_center/cmd/dialect-runtime"):
            if (code_root / d).exists():
                raise AssertionError(f"directory still exists after full removal: {d}")
        # Also ensure no new *dialect* paths remain except the empty external/dialect dir holding only audit ledger JSON.
        ext_root_rel = "src/model_center/external/dialect"
        audit_rel = f"{ext_root_rel}/dialect_experiment_ledger.json"
        leftover = []
        for base_rel in ("src/model_center", "src/engine"):
            for p in (code_root / base_rel).rglob("*dialect*"):
                rel = str(p.relative_to(code_root)).replace("\\", "/")
                if rel in base_files or rel in (ext_root_rel, audit_rel):
                    continue
                leftover.append(rel)
        if leftover:
            raise AssertionError(f"non-BASE_REF dialect-named paths left behind after full removal: {leftover}")
        ext_dir = code_root / ext_root_rel
        if ext_dir.exists():
            entries = sorted(x.name for x in ext_dir.iterdir())
            if entries != ["dialect_experiment_ledger.json"]:
                raise AssertionError(f"external/dialect still holds non-audit entries after full removal: {entries}")
            audit_obj = json.loads((ext_dir / "dialect_experiment_ledger.json").read_text(encoding="utf-8"))
            if audit_obj.get("routes"):
                raise AssertionError("audit ledger still lists active routes after full removal")
            if len(audit_obj.get("removed_routes") or []) < len(all_keys):
                raise AssertionError("audit ledger missing removed_routes entries")
        results["external_audit_ledger_preserved_only"] = True
        results["full_removal_byte_identical_go_files_checked"] = checked
        results["code_removal"] = "PASS"

        # ---- Part B: synthetic lab disk cleanup scope (in-process file cleaner, no PowerShell) ----
        def build_sim_lab(tag: str) -> Path:
            sim = Path(rf"W:\QoderCN\dialect-remove-sim-{int(time.time() * 1000)}-{tag}")
            sim.mkdir(parents=True, exist_ok=False)
            (sim / ".dialect-lab-root").write_text("sim\n")
            entries = []
            for rk, meta in patchset.ROUTES.items():
                for cid in meta.get("component_dirs") or []:
                    d = sim / "components" / cid
                    d.mkdir(parents=True, exist_ok=True)
                    (d / "dummy.txt").write_text(rk, encoding="utf-8")
                for md in meta.get("model_dirs") or []:
                    d = sim / "assets/models" / md
                    d.mkdir(parents=True, exist_ok=True)
                    (d / "dummy.bin").write_bytes(b"0" * 16)
                for vd in meta.get("venv_dirs") or []:
                    d = sim / vd
                    d.mkdir(parents=True, exist_ok=True)
                    (d / "pyvenv.cfg").write_text("sim\n")
                for mid in meta.get("models") or []:
                    mdir = mid
                    assert mdir in (meta.get("model_dirs") or []), f"model {mid} lacks matching model_dir in {rk}"
                    fp = sim / "assets/models" / mdir / f"{mid}.bin"
                    fp.parent.mkdir(parents=True, exist_ok=True)
                    fp.write_bytes(b"W" * 32)
                    entries.append({"role": "weight", "model_id": mid, "path": str(fp), "bytes": 32})
            # Base non-dialect model entries must never be touched.
            base_dir = sim / "assets/models/demucs-existing"
            base_dir.mkdir(parents=True, exist_ok=True)
            (base_dir / "demucs.bin").write_bytes(b"D" * 8)
            entries.append({"role": "weight", "model_id": "demucs", "path": str(base_dir / "demucs.bin"), "bytes": 8})
            (sim / "state/model-center/execution-bindings").mkdir(parents=True, exist_ok=True)
            (sim / "state/assets_manifest.json").write_text(json.dumps({"schema": 1, "root": str(sim / "assets"), "entries": entries}, ensure_ascii=False), encoding="utf-8")
            bindings = {"timbre.separate": {"scene": "timbre.separate", "component": {"id": "demucs-runner"}, "files": [{"model_id": "demucs"}]}}
            for rk, meta in patchset.ROUTES.items():
                scene_mids = list(meta.get("models") or [])[:1] + list(meta.get("uses_models") or [])
                for sc in meta.get("scenes") or []:
                    cid = (meta.get("components") or [f"sim-comp-{rk}"])[0]
                    bindings[sc] = {"scene": sc, "component": {"id": cid}, "files": [{"model_id": m} for m in scene_mids]}
            (sim / "state/model-center/execution-bindings/bindings.json").write_text(
                json.dumps({"schema_version": 1, "revision": 1, "bindings": bindings}, ensure_ascii=False), encoding="utf-8")
            return sim

        # B1: remove one exclusive route at a time from full lab with all other routes surviving.
        def assert_disk_invariant(sim_dir: Path, surviving: set[str], label: str) -> None:
            def norm(xs):
                return {str(x).replace("\\", "/").strip("/").lower() for x in xs}

            surv_meta = [patchset.ROUTES[s] for s in surviving]
            ref_md = norm(d for m in surv_meta for d in (m.get("model_dirs") or []) + (m.get("uses_model_dirs") or []))
            ref_cd = norm(d for m in surv_meta for d in (m.get("component_dirs") or []) + (m.get("uses_component_dirs") or []))
            ref_vd = norm(v for m in surv_meta for v in (m.get("venv_dirs") or []) + (m.get("uses_venvs") or []))
            ref_mid = {mm for m in surv_meta for mm in (m.get("models") or []) + (m.get("uses_models") or [])}
            all_md = sorted({d for m in patchset.ROUTES.values() for d in (m.get("model_dirs") or [])})
            all_cd = sorted({d for m in patchset.ROUTES.values() for d in (m.get("component_dirs") or [])})
            all_vd = sorted({v for m in patchset.ROUTES.values() for v in (m.get("venv_dirs") or [])})
            all_mid = sorted({mm for m in patchset.ROUTES.values() for mm in (m.get("models") or [])})
            for md in all_md:
                exp = md.replace("\\", "/").strip("/").lower() in ref_md
                got = (sim_dir / "assets/models" / md).exists()
                assert got == exp, f"{label}: model_dir {md} exists={got} expected={exp}"
            for cd in all_cd:
                exp = cd.replace("\\", "/").strip("/").lower() in ref_cd
                got = (sim_dir / "components" / cd).exists()
                assert got == exp, f"{label}: component_dir {cd} exists={got} expected={exp}"
            for vd in all_vd:
                exp = vd.replace("\\", "/").strip("/").lower() in ref_vd
                got = (sim_dir / vd).exists()
                assert got == exp, f"{label}: venv {vd} exists={got} expected={exp}"
            m = json.loads((sim_dir / "state/assets_manifest.json").read_text(encoding="utf-8"))
            mids = {e.get("model_id") for e in m["entries"]}
            for mid in all_mid:
                assert (mid in mids) == (mid in ref_mid), f"{label}: manifest {mid} presence={mid in mids} expected={mid in ref_mid}"
            assert "demucs" in mids, f"{label}: base demucs model dropped from manifest"
            b = json.loads((sim_dir / "state/model-center/execution-bindings/bindings.json").read_text(encoding="utf-8"))["bindings"]
            assert "timbre.separate" in b, f"{label}: base binding timbre.separate dropped"
            for s in surviving:
                for sc in patchset.ROUTES[s].get("scenes") or []:
                    assert sc in b, f"{label}: surviving scene binding {sc} dropped"

        sim = build_sim_lab("b1")
        try:
            all_set = set(all_keys)
            for rk in order:
                rdr._clean_lab_files(sim, [rk], set(all_set) - {rk}, remaining_ledger_routes=set(all_set) - {rk})
                all_set.discard(rk)
                assert_disk_invariant(sim, set(all_set), f"B1 after removing {rk}")
            # Everything removed -> no dialect weight entries remain, base demucs remains, base binding remains, bindings cleaned.
            m = json.loads((sim / "state/assets_manifest.json").read_text(encoding="utf-8"))
            mids = {e.get("model_id") for e in m["entries"]}
            all_owned = {mm for meta in patchset.ROUTES.values() for mm in meta["models"]}
            assert not (mids & all_owned), f"leftover owned model_ids in manifest after removing all: {mids & all_owned}"
            b = json.loads((sim / "state/model-center/execution-bindings/bindings.json").read_text(encoding="utf-8"))
            assert set(b["bindings"].keys()) == {"timbre.separate"}, f"unexpected bindings left: {list(b['bindings'].keys())}"
            results["disk_checks"].append("sequential_removal_all_routes_with_sharing: PASS")

            # B2: explicit shared-model / shared-venv pair preservation & eventual deletion once last user removed.
            shared_pair = None
            for owner in all_keys:
                for user in all_keys:
                    if user == owner:
                        continue
                    om = set(patchset.ROUTES[owner].get("models") or []) & set(patchset.ROUTES[user].get("uses_models") or [])
                    od = set(patchset.ROUTES[owner].get("model_dirs") or []) & set(patchset.ROUTES[user].get("uses_model_dirs") or [])
                    if om or od:
                        shared_pair = (owner, user)
                        break
                if shared_pair:
                    break
            if shared_pair:
                owner, user = shared_pair
                sim2 = build_sim_lab("b2")
                try:
                    surviving = set(all_keys) - {owner}
                    rdr._clean_lab_files(sim2, [owner], surviving, remaining_ledger_routes=surviving)
                    assert_disk_invariant(sim2, surviving, f"B2 after removing owner {owner} first")
                    om = set(patchset.ROUTES[owner].get("models") or [])
                    od = {d.lower() for d in patchset.ROUTES[owner].get("model_dirs") or []}
                    refs = [
                        u for u in sorted(surviving)
                        if (om & set(patchset.ROUTES[u].get("uses_models") or []))
                        or (od & {d.lower() for d in patchset.ROUTES[u].get("uses_model_dirs") or []})
                    ]
                    for u in refs:
                        surviving.discard(u)
                        rdr._clean_lab_files(sim2, [u], set(surviving), remaining_ledger_routes=set(surviving))
                        assert_disk_invariant(sim2, surviving, f"B2 after removing referencing user {u}")
                    for u in sorted(surviving):
                        surviving.discard(u)
                        rdr._clean_lab_files(sim2, [u], set(surviving), remaining_ledger_routes=set(surviving))
                        assert_disk_invariant(sim2, surviving, f"B2 after removing remaining route {u}")
                    results["disk_checks"].append(f"shared_owner_first_then_users owner={owner} pair_user={user} all_users={refs}: PASS")
                finally:
                    shutil.rmtree(sim2, ignore_errors=True)
            else:
                results["disk_checks"].append("no cross-route uses_models/uses_model_dirs pair configured (skipped B2 pair case)")

            # B3: path guardrails
            for bad in (r"C:\Users\someone", str(REPO), str(Path(r"W:\QoderCN"))):
                try:
                    rdr.validate_lab_root(bad)
                    raise AssertionError(f"validate_lab_root unexpectedly accepted {bad}")
                except SystemExit:
                    pass
            nomark = Path(rf"W:\QoderCN\dialect-nomark-{int(time.time() * 1000)}")
            nomark.mkdir(parents=True, exist_ok=True)
            try:
                try:
                    rdr.validate_lab_root(str(nomark))
                    raise AssertionError("validate_lab_root accepted dir without marker")
                except SystemExit:
                    pass
            finally:
                shutil.rmtree(nomark, ignore_errors=True)
            results["disk_checks"].append("guardrails: PASS")
            results["disk_cleanup"] = "PASS"
        finally:
            shutil.rmtree(sim, ignore_errors=True)

        out_path = SCRIPT_DIR / "dialect_removal_verification.json"
        results["passed_at"] = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())
        out_path.write_text(json.dumps(results, ensure_ascii=False, indent=2) + "\n", encoding="utf-8", newline="\n")
        print("REMOVAL VERIFICATION ALL PASS ->", out_path)
        print(json.dumps({k: v for k, v in results.items() if k not in ("steps",)}, ensure_ascii=False, indent=2)[:6000])
    finally:
        shutil.rmtree(scratch_base, ignore_errors=True)


if __name__ == "__main__":
    main()
