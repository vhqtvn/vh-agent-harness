"""Regression + acceptance suite for the shipped review-tiers.json against the
Python cascade loader (``CascadeConfig.from_file`` / ``from_dict``) and the
bounded-B roster machinery in ``tier_cascade.py``.

History: the original defer-018 parse-baseline pinned that the schema-v2
``panel`` block was ACCEPTED-but-IGNORED (no panel-derived field on
CascadeConfig). The bounded-B 5-seat slice upgraded that contract CONSCIOUSLY
— exactly the reactivation condition the old pin documented: the loader now
parses ``panel.roles`` / ``panel.lenses`` / ``panel.leaf_roles`` for ROSTER
VALIDATION and LIGHTWEIGHT SEAT SELECTION. ``panel.class_ownership`` and
``panel.quorum`` remain UNCONSUMED by this module (aggregation semantics are
unchanged), which keeps the per-class-quorum consumption upgrade condition
unfired; the specialist-floor condition (a second leaf taking a specialist
role) is now machine-surfaced as the DOMAIN-FREE fixture-prerequisite warning
at M>=2. Shipped core surfaces never name an adopting project's backlog IDs —
the warning text itself pins that contract below by asserting the exact
generic wording.

Stdlib-only (no pytest): this repo has no Python test convention, so the file
is a standalone runnable module.

Compiled roster (opt-in core/review-roster): ``CompiledRosterLoadingTest``
pins that ``CascadeConfig.from_file`` reads the GENERATED effective roster
(``.opencode/config/effective-review-roster.json``) as the single source when
it exists and says ``roster.compiled: true`` — skipping the base + override
merge, validating against the roster's own registered seats, attributing by
FULL agent ID (same-suffix seats never collide), and running an unresolved
seat on the calling session's model under the session-model fallback with a
non-droppable disclosure. The "shipped config" classes load the base file
with ``compiled_path=False`` so they keep pinning the LEGACY path whatever
the adopting repo's own roster state is.

Run::

    python3 .opencode/sys-scripts/tier_cascade_test.py
"""

from __future__ import annotations

import json
import sys
import tempfile
import unittest
from pathlib import Path

# Make the sibling tier_cascade.py importable regardless of CWD. Both the
# template source (templates/core/.opencode/sys-scripts/) and the rendered
# copy (.opencode/sys-scripts/) keep tier_cascade.py as a sibling.
_HERE = Path(__file__).resolve().parent
if str(_HERE) not in sys.path:
    sys.path.insert(0, str(_HERE))

import tier_cascade  # noqa: E402  (sys.path set up above)
from tier_cascade import (  # noqa: E402
    EFFECTIVE_ROSTER_FILENAME,
    SESSION_MODEL_DISCLOSURE,
    SPECIALIST_FLOOR_PREREQUISITE,
    CascadeConfig,
    Confidence,
    LeafResult,
    ModelPreflightError,
    Risk,
    Verdict,
    preflight_models,
    run_cascade,
    seat_routing,
    select_lightweight_leaf,
    session_model_seats,
    validate_roster,
)

# The REAL shipped config lives at <root>/.opencode/config/review-tiers.json.
# From <root>/.opencode/sys-scripts/ that is ../config/review-tiers.json.
CONFIG_PATH = _HERE.parent / "config" / "review-tiers.json"

# Lever E panel: the active "free" tier carries a fixed 4-leaf count, with
# commit-reviewer-a as the contract/data-integrity specialist seat and
# b/c/d as independently-attributable redundant generalists (3+1 default).
_EXPECTED_FREE_LEAVES = [
    "commit-reviewer-a",
    "commit-reviewer-b",
    "commit-reviewer-c",
    "commit-reviewer-d",
]

_ALL_LEAVES = [f"commit-reviewer-{s}" for s in "abcde"]

_SPECIALIST_A = {"commit-reviewer-a": {"role": "r2_contract_data", "lens": "contract_data"}}


def _key(leaf: str, tier: int = 1) -> str:
    """The per-leaf result key: the tier prefix plus the FULL leaf id."""
    return f"tier{tier}_{leaf}"


def _shaped_config(
    leaves: list[str],
    leaf_roles: dict | None = None,
    disabled_leaves: list[str] | None = None,
) -> dict:
    """A shipped-shaped schema-v2 config dict for tests.

    Roles/lenses mirror the shipped panel; *leaf_roles* defaults to the
    Lever-E shape (a specialist, everyone else generalist) over *leaves*.
    The disabled "premium" tier is included ONLY when *disabled_leaves* is
    given (the loader rejects tiers with empty leaves lists).
    """
    roles = {
        leaf: {"role": "r1_redundant", "lens": "block_finder"}
        for leaf in leaves
    }
    if leaf_roles is not None:
        roles = dict(roles, **leaf_roles)
    tiers = [
        {"name": "free", "leaves": leaves, "within_tier_aggregation": "strict_consensus"},
    ]
    if disabled_leaves is not None:
        tiers.append({
            "name": "premium",
            "leaves": disabled_leaves,
            "within_tier_aggregation": "strict_consensus",
            "disabled": True,
        })
    return {
        "schema_version": 2,
        "tiers": tiers,
        "fail_fast": True,
        "escalation_policy": "all_approve",
        "findings_combination": "merge_across_tiers",
        "panel": {
            "roles": {
                "r1_redundant": {"description": "redundant generalist"},
                "r1_backup_secondary": {"description": "backup generalist"},
                "r2_contract_data": {"description": "contract/data specialist"},
                "r3_security": {"description": "security specialist"},
            },
            "lenses": {
                "block_finder": {"description": "generalist", "finding_classes": ["*"]},
                "contract_data": {"description": "contract/data", "finding_classes": ["contract_drift", "data_integrity"]},
                "security": {"description": "security", "finding_classes": ["security"]},
            },
            "leaf_roles": roles,
        },
        "lightweight_review": {
            "doc_globs": ["docs/**/*.md", "docs/*.md"],
            "mode": "single_leaf",
            "leaf_selector": "first",
        },
    }


def _shipped_legacy() -> CascadeConfig:
    """The shipped base config through the LEGACY loader.

    ``compiled_path=False`` disables the compiled-roster lookup beside the
    base file, so these tests pin the shipped base (and the legacy path)
    whatever the adopting repo's own roster state is — an adopter running
    this suite with core/review-roster selected has a compiled artifact
    there, and ``from_file`` would rightly read it instead.
    """
    return CascadeConfig.from_file(CONFIG_PATH, compiled_path=False)


def _compiled_config(
    leaves: list[str],
    registered: list[str] | None = None,
    leaf_roles: dict | None = None,
    models: dict[str, dict] | None = None,
    session_model_fallback: bool = False,
) -> dict:
    """A compiled-roster document in the shape the roster compiler emits.

    ``leaves`` are the ACTIVE seats (the single, non-disabled "free" tier);
    ``registered`` defaults to them and may also name INACTIVE seats, which
    the compiler keeps registered but leaves off every tier. Empty tiers are
    omitted (the compiler never emits a tier without leaves). ``models`` maps
    a seat to its ``roster.seats[].model`` object; an unlisted seat is
    ``unresolved`` (no model of its own).
    """
    doc = _shaped_config(leaves=leaves, leaf_roles=leaf_roles)
    registered = list(registered if registered is not None else leaves)
    roles = doc["panel"]["leaf_roles"]
    models = models or {}
    seats = []
    for index, leaf in enumerate(registered):
        entry = roles.setdefault(leaf, {"role": "r1_redundant", "lens": "block_finder"})
        seats.append({
            "id": leaf,
            "declared": leaf not in _ALL_LEAVES,
            "active": leaf in leaves,
            "tier": "free",
            "role": entry["role"],
            "lens": entry["lens"],
            "order": (index + 1) * 10,
            "model": models.get(leaf, {"binding": "unresolved"}),
            "sources": {"active": "shipped", "role": "shipped", "lens": "shipped",
                        "order": "shipped", "alias": "", "model": "unresolved"},
        })
    generalists = sum(
        1 for leaf in leaves if roles[leaf]["role"] in ("r1_redundant", "r1_backup_secondary")
    )
    doc["generated"] = {
        "by": "vh-agent-harness update",
        "compiler": "review-roster/1",
        "note": "GENERATED effective reviewer roster — do not hand-edit",
    }
    doc["roster"] = {
        "schema_version": 1,
        "compiled": True,
        "mode": "inherit",
        "session_model_fallback": session_model_fallback,
        "active_count": len(leaves),
        "generalist_count": generalists,
        "layers": {"user": {"source": "", "present": False},
                   "repo": {"source": ".opencode/repo-configs/review-roster.json", "present": False}},
        "seats": seats,
    }
    return doc


def _leaf_result(
    leaf: str,
    verdict: Verdict = Verdict.APPROVE,
    findings: list[dict] | None = None,
) -> LeafResult:
    return LeafResult(
        leaf_key=leaf,
        verdict=verdict,
        confidence=Confidence.HIGH,
        risk=Risk.LOW,
        findings=findings or [],
        reviewed_files=[],
        validation_notes="",
    )


def _seed_models(
    tmpdir: Path,
    leaves: list[str],
    empty: list[str] | None = None,
) -> Path:
    """Seed operator-style model files under *tmpdir*; returns the repo root.

    Every leaf in *leaves* gets ``.local/config/agent-model/<leaf>``; leaves
    listed in *empty* get a ZERO-BYTE file (still present, unusable). Keeps
    the suite self-contained — run_cascade's mechanical preflight never
    depends on the adopting repo's real .local state.
    """
    d = tmpdir / ".local" / "config" / "agent-model"
    d.mkdir(parents=True, exist_ok=True)
    for leaf in leaves:
        (d / leaf).write_text("" if leaf in (empty or []) else "stub-model\n")
    return tmpdir


class _TrackingSimulator(dict):
    """A leaf_simulator that records whether ANY leaf was consulted.

    run_cascade consults the simulator via ``in`` / ``[]`` — overriding both
    lets the preflight-wiring tests assert the refusal fired BEFORE any
    simulated leaf executed.
    """

    def __init__(self, *args, **kwargs):
        super().__init__(*args, **kwargs)
        self.accessed = False

    def __contains__(self, key):
        self.accessed = True
        return super().__contains__(key)

    def __getitem__(self, key):
        self.accessed = True
        return super().__getitem__(key)


_EVIDENCED_BLOCK = {
    "id": "F1",
    "axis": "standards",
    "severity": "critical",
    "category": "security",
    "disposition": "block",
    "location": "app.py:L7",
    "issue": "Auth bypass",
    "suggestion": "Add role check",
    "evidence": {
        "type": "security_path",
        "reference": "app.py:L7",
        "description": "Any authenticated user can delete any resource.",
    },
}


class ShippedConfigParseTest(unittest.TestCase):
    """The real, committed review-tiers.json must load through the real LEGACY
    loader (compiled_path=False — see _shipped_legacy)."""

    def setUp(self):
        self.assertTrue(
            CONFIG_PATH.exists(),
            f"missing shipped config: {CONFIG_PATH}",
        )
        with open(CONFIG_PATH) as f:
            self.raw = json.load(f)

    def test_loads_cleanly(self):
        # THE load-bearing crux: the shipped config parses with no exception.
        cfg = _shipped_legacy()
        self.assertIsNotNone(cfg)
        # The legacy path carries no compiled roster.
        self.assertIsNone(cfg.compiled_roster)

    def test_schema_version_supported_and_declared_v2(self):
        # SUPPORTED_SCHEMA_VERSIONS must include both 1 and 2 (v2 = panel capacity).
        self.assertEqual(CascadeConfig.SUPPORTED_SCHEMA_VERSIONS, {1, 2})
        # The shipped config declares schema_version 2.
        self.assertEqual(self.raw.get("schema_version"), 2)
        cfg = _shipped_legacy()
        self.assertEqual(cfg.schema_version, 2)

    def test_free_tier_seats_resolve(self):
        # Representative field: the active "free" tier resolves with the
        # 4-leaf Lever-E panel (specialist seat + three redundant generalists).
        cfg = _shipped_legacy()
        free = next((t for t in cfg.tiers if t.name == "free"), None)
        self.assertIsNotNone(free, "shipped config must define a 'free' tier")
        self.assertFalse(free.disabled, "'free' tier must be active")
        self.assertEqual(free.leaves, _EXPECTED_FREE_LEAVES)
        self.assertIn("commit-reviewer-a", free.leaves)

    def test_lightweight_review_resolves(self):
        # Representative field: lightweight_review doc_globs are non-empty and
        # the mode parses.
        cfg = _shipped_legacy()
        self.assertIsNotNone(cfg.lightweight_review)
        self.assertTrue(cfg.lightweight_review.doc_globs)
        self.assertEqual(cfg.lightweight_review.mode, "single_leaf")

    def test_panel_parsed_roster_fields_only(self):
        # CONTRACT PIN (upgraded consciously by the bounded-B slice — the
        # original defer-018 pin required the panel to stay inert, and its
        # docstring named this exact upgrade path): the loader now PARSES the
        # roster-relevant panel keys. CascadeConfig exposes a panel whose
        # leaf_roles resolve the Lever-E shape (a = specialist, b/c/d =
        # generalists) plus the registered-but-inactive seat e's generalist
        # DEFAULT entry. class_ownership/quorum stay UNPARSED — pinned below
        # so aggregation semantics cannot drift without this test failing.
        cfg = _shipped_legacy()
        self.assertIsNotNone(cfg.panel)
        self.assertFalse(cfg.panel.is_generalist("commit-reviewer-a"))
        for leaf in ("commit-reviewer-b", "commit-reviewer-c", "commit-reviewer-d"):
            self.assertTrue(cfg.panel.is_generalist(leaf))
        # Seat e: registered with a generalist default entry; INACTIVE in the
        # shipped tiers (premium disabled) — registered != active.
        self.assertTrue(cfg.panel.is_generalist("commit-reviewer-e"))
        self.assertNotIn("commit-reviewer-e", cfg.tiers[0].leaves)
        # Boundary pin: no class_ownership / quorum fields — the
        # per-class-quorum consumption upgrade condition stays unfired
        # (aggregation semantics cannot drift without this test failing).
        self.assertFalse(hasattr(cfg.panel, "class_ownership"))
        self.assertFalse(hasattr(cfg.panel, "quorum"))
        # The legacy registered pool is the shipped a..e set, read at call
        # time (RosterValidatorTest extends the module global to prove the
        # capacity logic).
        self.assertEqual(cfg.registered_leaves(), frozenset(_ALL_LEAVES))


class ShippedRosterValidationTest(unittest.TestCase):
    """The shipped 3+1 default roster validates clean under the new validators."""

    def test_shipped_default_validates_clean(self):
        cfg = _shipped_legacy()
        warnings = validate_roster(cfg)  # must not raise
        self.assertEqual(warnings, [], "shipped 3+1 default must produce no warnings")


class RosterValidatorTest(unittest.TestCase):
    """Hard rejections fire BEFORE dispatch; warnings surface, never silently pass."""

    def _cfg(self, **kwargs) -> CascadeConfig:
        return CascadeConfig.from_dict(_shaped_config(**kwargs))

    def test_two_generalists_zero_specialists_valid(self):
        # 2+0 minimal roster validates clean.
        cfg = self._cfg(leaves=["commit-reviewer-b", "commit-reviewer-c"])
        warnings = validate_roster(cfg)
        self.assertEqual(warnings, [])

    def test_duplicate_leaf_id_rejects(self):
        dup = _shaped_config(leaves=["commit-reviewer-b", "commit-reviewer-c"])
        dup["tiers"].append({"name": "free2", "leaves": ["commit-reviewer-b", "commit-reviewer-d"]})
        with self.assertRaisesRegex(ValueError, "more than once"):
            validate_roster(CascadeConfig.from_dict(dup))

    def test_unknown_leaf_id_rejects(self):
        bad = _shaped_config(leaves=["commit-reviewer-b", "commit-reviewer-z"])
        bad["panel"]["leaf_roles"].pop("commit-reviewer-z")
        with self.assertRaisesRegex(ValueError, "unknown leaf"):
            validate_roster(CascadeConfig.from_dict(bad))

    def test_fewer_than_two_generalists_rejects(self):
        # One specialist + one generalist = 1 generalist -> hard reject.
        cfg = self._cfg(
            leaves=["commit-reviewer-a", "commit-reviewer-b"],
            leaf_roles={"commit-reviewer-a": {"role": "r2_contract_data", "lens": "contract_data"}},
        )
        with self.assertRaisesRegex(ValueError, "at least 2"):
            validate_roster(cfg)

    def test_over_five_active_leaves_rejects(self):
        # The cap is unreachable through the real 5-seat registered pool
        # (unique+known IDs cap active at 5), so prove the cap logic itself
        # by extending the pool with a hypothetical 6th seat.
        original = tier_cascade.REGISTERED_LEAVES
        try:
            tier_cascade.REGISTERED_LEAVES = original + ("commit-reviewer-f",)
            data = _shaped_config(
                leaves=[
                    "commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-c",
                    "commit-reviewer-d", "commit-reviewer-e", "commit-reviewer-f",
                ],
                leaf_roles={"commit-reviewer-a": {"role": "r2_contract_data", "lens": "contract_data"}},
            )
            cfg = CascadeConfig.from_dict(data)
            with self.assertRaisesRegex(ValueError, "at most 5"):
                validate_roster(cfg)
        finally:
            tier_cascade.REGISTERED_LEAVES = original

    def test_incomplete_leaf_roles_entry_rejects(self):
        bad = _shaped_config(leaves=["commit-reviewer-b", "commit-reviewer-c"])
        bad["panel"]["leaf_roles"]["commit-reviewer-b"] = {"role": "r1_redundant"}  # lens missing
        with self.assertRaisesRegex(ValueError, "incomplete"):
            CascadeConfig.from_dict(bad)

    def test_unknown_role_rejects(self):
        bad = _shaped_config(leaves=["commit-reviewer-b", "commit-reviewer-c"])
        bad["panel"]["leaf_roles"]["commit-reviewer-b"] = {"role": "r9_nonexistent", "lens": "block_finder"}
        with self.assertRaisesRegex(ValueError, "not defined in panel.roles"):
            CascadeConfig.from_dict(bad)

    def test_unknown_lens_rejects(self):
        bad = _shaped_config(leaves=["commit-reviewer-b", "commit-reviewer-c"])
        bad["panel"]["leaf_roles"]["commit-reviewer-b"] = {"role": "r1_redundant", "lens": "no_such_lens"}
        with self.assertRaisesRegex(ValueError, "not defined in panel.lenses"):
            CascadeConfig.from_dict(bad)

    def test_leaf_roles_entry_for_unregistered_leaf_rejects(self):
        bad = _shaped_config(leaves=["commit-reviewer-b", "commit-reviewer-c"])
        bad["panel"]["leaf_roles"]["commit-reviewer-z"] = {"role": "r1_redundant", "lens": "block_finder"}
        with self.assertRaisesRegex(ValueError, "unknown leaf"):
            CascadeConfig.from_dict(bad)

    def test_run_cascade_rejects_invalid_roster_before_dispatch(self):
        # The gate is pre-dispatch: an invalid roster raises before ANY leaf
        # would be invoked (even when a full simulator is supplied).
        cfg = self._cfg(
            leaves=["commit-reviewer-a", "commit-reviewer-b"],
            leaf_roles={"commit-reviewer-a": {"role": "r2_contract_data", "lens": "contract_data"}},
        )
        simulator = {leaf: _leaf_result(leaf) for leaf in ("commit-reviewer-a", "commit-reviewer-b")}
        with self.assertRaises(ValueError):
            run_cascade(cfg, simulator)

    def test_m_ge_2_specialists_surface_fixture_prerequisite(self):
        # M>=2 specialists: NOT a rejection — a documented gate. The warning
        # is the DOMAIN-FREE specialist-floor wording (no adopting-project
        # backlog IDs in shipped surfaces) and reaches the cascade result's
        # notes. The exact-equality pin means any re-introduction of a
        # project-specific literal into the shipped warning fails here.
        cfg = self._cfg(
            leaves=["commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-c", "commit-reviewer-d"],
            leaf_roles={
                "commit-reviewer-a": {"role": "r2_contract_data", "lens": "contract_data"},
                "commit-reviewer-b": {"role": "r3_security", "lens": "security"},
            },
        )
        warnings = validate_roster(cfg)  # 2 generalists + 2 specialists: valid
        self.assertEqual(len(warnings), 1)
        self.assertEqual(
            warnings[0],
            SPECIALIST_FLOOR_PREREQUISITE.format(
                n=2, leaves="commit-reviewer-a, commit-reviewer-b"
            ),
        )
        simulator = {leaf: _leaf_result(leaf) for leaf in _EXPECTED_FREE_LEAVES}
        with tempfile.TemporaryDirectory() as raw:
            root = _seed_models(Path(raw), _EXPECTED_FREE_LEAVES)
            result = run_cascade(cfg, simulator, repo_root=root)
        self.assertIn("specialist-floor fixture prerequisite", result.validation_notes)
        self.assertIn("M>=2", result.validation_notes)


class V1DispatchPreservationTest(unittest.TestCase):
    """tier1_c/F1 regression (round 2): a panel-less config (schema_version 1,
    no ``panel`` section) must parse AND DISPATCH exactly as it did before the
    bounded-B slice. The bounded-B roster rules — registered-pool membership,
    the >=2 generalist floor, the 5-seat cap, duplicate-seat rejection — are
    gated on panel presence; an unconditional validate_roster inside
    run_cascade retrofitted them onto pre-panel rosters (custom leaf IDs,
    single-leaf tiers) that always dispatched. v2 strictness is unchanged
    (RosterValidatorTest above still pins every rejection)."""

    _CUSTOM_LEAF = "night-watch-reviewer"  # outside the registered a..e pool

    def _v1_config(self) -> dict:
        # Single-leaf tier + custom leaf ID: doubly invalid under bounded-B,
        # perfectly valid schema_version 1.
        return {
            "schema_version": 1,
            "tiers": [
                {
                    "name": "solo",
                    "leaves": [self._CUSTOM_LEAF],
                    "within_tier_aggregation": "strict_consensus",
                }
            ],
            "fail_fast": True,
            "escalation_policy": "all_approve",
            "findings_combination": "merge_across_tiers",
        }

    def test_v1_roster_validation_is_noop(self):
        # No raise, no warnings — including for roster shapes bounded-B
        # rejects (unknown leaf IDs, single-leaf rosters, duplicated seats).
        cfg = CascadeConfig.from_dict(self._v1_config())
        self.assertIsNone(cfg.panel)
        self.assertEqual(validate_roster(cfg), [])
        dup = self._v1_config()
        dup["tiers"].append({
            "name": "solo2",
            "leaves": [self._CUSTOM_LEAF],
            "within_tier_aggregation": "strict_consensus",
        })
        self.assertEqual(validate_roster(CascadeConfig.from_dict(dup)), [])

    def test_v1_custom_leaf_single_leaf_tier_dispatches(self):
        # THE dispatch-level crux: the no-panel roster actually DISPATCHES
        # and returns ATTRIBUTED results (verdict, per-leaf result key,
        # findings, deferred ids, reviewed files) — not merely a clean
        # parse. Today's pre-slice v1 rosters must keep dispatching.
        cfg = CascadeConfig.from_dict(self._v1_config())
        finding = {
            "id": "V1-1",
            "axis": "standards",
            "severity": "major",
            "category": "correctness",
            "disposition": "defer",
            "location": "legacy.py:L9",
            "issue": "pre-panel roster finding",
            "suggestion": "kept as advisory",
        }
        leaf = _leaf_result(self._CUSTOM_LEAF, Verdict.APPROVE, [finding])
        leaf.reviewed_files = ["legacy.py"]
        with tempfile.TemporaryDirectory() as raw:
            root = _seed_models(Path(raw), [self._CUSTOM_LEAF])
            result = run_cascade(cfg, {self._CUSTOM_LEAF: leaf}, repo_root=root)
        self.assertEqual(result.verdict, Verdict.APPROVE)
        self.assertEqual(result.tiers_executed, ["solo"])
        self.assertFalse(result.lightweight)
        # Attribution: the key carries the FULL custom id.
        self.assertEqual(set(result.leaf_results), {"tier1_night-watch-reviewer"})
        self.assertEqual(result.leaf_results["tier1_night-watch-reviewer"]["verdict"], "approve")
        self.assertEqual(result.leaf_results["tier1_night-watch-reviewer"]["deferred_count"], 1)
        self.assertEqual(result.reviewed_files, ["legacy.py"])
        self.assertEqual([f["id"] for f in result.findings], ["V1-1"])
        self.assertEqual(result.deferred_findings, ["V1-1"])

    def test_v1_model_preflight_still_applies(self):
        # Boundary pin: the MODEL preflight is NOT panel-gated — it enforces
        # the per-leaf .local/config/agent-model/<leaf> convention that
        # predates the bounded-B slice, so a v1 roster still refuses
        # dispatch when its (custom-named) active leaf has no model file.
        cfg = CascadeConfig.from_dict(self._v1_config())
        sim = _TrackingSimulator()
        sim[self._CUSTOM_LEAF] = _leaf_result(self._CUSTOM_LEAF)
        with tempfile.TemporaryDirectory() as raw:
            with self.assertRaisesRegex(ModelPreflightError, self._CUSTOM_LEAF):
                run_cascade(cfg, sim, repo_root=Path(raw))  # no models seeded
        self.assertFalse(
            sim.accessed, "preflight refusal must fire BEFORE any leaf is consulted"
        )


class FiveSeatAttributionTest(unittest.TestCase):
    """4+1: a five-seat active roster executes five attributable leaves with
    distinct result keys (tier1_commit-reviewer-a .. tier1_commit-reviewer-e)
    and no collisions. All five seats are ACTIVE here, so the mechanical
    model preflight requires all five model files seeded (the fixtures seed
    their own — self-contained)."""

    def _five_seat_cfg(self) -> CascadeConfig:
        # Operator-style 4+1: all five registered seats active, a keeps the
        # specialist role, e joins as a generalist (graceful default entry).
        return CascadeConfig.from_dict(_shaped_config(
            leaves=_ALL_LEAVES,
            leaf_roles={"commit-reviewer-a": {"role": "r2_contract_data", "lens": "contract_data"}},
        ))

    def _run_five_seat(self):
        cfg = self._five_seat_cfg()
        warnings = validate_roster(cfg)
        self.assertEqual(warnings, [])
        simulator = {leaf: _leaf_result(leaf) for leaf in _ALL_LEAVES}
        with tempfile.TemporaryDirectory() as raw:
            root = _seed_models(Path(raw), _ALL_LEAVES)
            return run_cascade(cfg, simulator, repo_root=root)

    def test_five_leaves_keyed_without_collision(self):
        result = self._run_five_seat()
        self.assertEqual(
            set(result.leaf_results.keys()),
            {_key(leaf) for leaf in _ALL_LEAVES},
        )
        self.assertEqual(len(result.leaf_results), 5)

    def test_keys_carry_the_full_leaf_id(self):
        # Full-ID attribution: every key is the tier prefix plus the leaf's
        # FULL agent id — never a last-segment letter (the old
        # split("-")[-1] form would collide same-suffix seats).
        result = self._run_five_seat()
        for key in result.leaf_results:
            self.assertRegex(key, r"^tier1_commit-reviewer-[a-e]$")
        # No key is derivable from a sibling by suffix: each names one seat.
        self.assertEqual(len(set(result.leaf_results)), len(_ALL_LEAVES))


class ModelPreflightTest(unittest.TestCase):
    """Runtime dispatch preflight: an ACTIVE leaf without a usable model file
    hard-refuses BEFORE any leaf is invoked. Inactive (disabled-tier) seats
    are not preflighted. (The run_cascade-level wiring of the same refusal
    is covered separately in CascadePreflightWiringTest.)"""

    def _write_config(self, tmpdir: Path) -> Path:
        path = tmpdir / "review-tiers.json"
        path.write_text(json.dumps(_shaped_config(
            leaves=["commit-reviewer-a", "commit-reviewer-b"],
            leaf_roles={"commit-reviewer-a": {"role": "r2_contract_data", "lens": "contract_data"}},
            disabled_leaves=["commit-reviewer-e"],
        )))
        return path

    def test_missing_model_file_refuses(self):
        with tempfile.TemporaryDirectory() as raw:
            tmpdir = Path(raw)
            cfg = CascadeConfig.from_file(self._write_config(tmpdir))
            _seed_models(tmpdir, ["commit-reviewer-a"])  # b missing
            with self.assertRaisesRegex(ModelPreflightError, "commit-reviewer-b"):
                preflight_models(cfg, repo_root=tmpdir)

    def test_zero_byte_model_file_refuses(self):
        with tempfile.TemporaryDirectory() as raw:
            tmpdir = Path(raw)
            cfg = CascadeConfig.from_file(self._write_config(tmpdir))
            _seed_models(tmpdir, ["commit-reviewer-a", "commit-reviewer-b"], empty=["commit-reviewer-b"])
            with self.assertRaisesRegex(ModelPreflightError, "zero bytes"):
                preflight_models(cfg, repo_root=tmpdir)

    def test_complete_roster_passes(self):
        with tempfile.TemporaryDirectory() as raw:
            tmpdir = Path(raw)
            cfg = CascadeConfig.from_file(self._write_config(tmpdir))
            _seed_models(tmpdir, ["commit-reviewer-a", "commit-reviewer-b"])
            self.assertIsNone(preflight_models(cfg, repo_root=tmpdir))

    def test_inactive_seat_not_preflighted(self):
        # commit-reviewer-e sits in the DISABLED premium tier with no model
        # file — that must NOT refuse dispatch (registered != active).
        with tempfile.TemporaryDirectory() as raw:
            tmpdir = Path(raw)
            cfg = CascadeConfig.from_file(self._write_config(tmpdir))
            _seed_models(tmpdir, ["commit-reviewer-a", "commit-reviewer-b"])
            # note: no model file for commit-reviewer-e
            self.assertIsNone(preflight_models(cfg, repo_root=tmpdir))


class CascadePreflightWiringTest(unittest.TestCase):
    """C-F4 wiring: run_cascade ITSELF enforces the model preflight
    mechanically on its dispatch path — the hard refusal does not depend on
    orchestrator prompt conformance. Any ACTIVE leaf with a missing or
    zero-byte model file refuses BEFORE any simulated leaf is consulted;
    inactive (disabled-tier) seats stay exempt."""

    def _cfg(self) -> CascadeConfig:
        return CascadeConfig.from_dict(_shaped_config(
            leaves=["commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-c", "commit-reviewer-d"],
            leaf_roles={"commit-reviewer-a": {"role": "r2_contract_data", "lens": "contract_data"}},
            disabled_leaves=["commit-reviewer-e"],
        ))

    def _simulator(self) -> _TrackingSimulator:
        sim = _TrackingSimulator()
        for leaf in _EXPECTED_FREE_LEAVES:
            sim[leaf] = _leaf_result(leaf)
        return sim

    def test_missing_model_file_refuses_before_any_leaf(self):
        with tempfile.TemporaryDirectory() as raw:
            root = _seed_models(Path(raw), _EXPECTED_FREE_LEAVES[:3])  # d missing
            sim = self._simulator()
            with self.assertRaisesRegex(ModelPreflightError, "commit-reviewer-d"):
                run_cascade(self._cfg(), sim, repo_root=root)
            self.assertFalse(
                sim.accessed, "refusal must fire BEFORE any simulated leaf is consulted"
            )

    def test_zero_byte_model_file_refuses_before_any_leaf(self):
        with tempfile.TemporaryDirectory() as raw:
            root = _seed_models(Path(raw), _EXPECTED_FREE_LEAVES, empty=["commit-reviewer-d"])
            sim = self._simulator()
            with self.assertRaisesRegex(ModelPreflightError, "zero bytes"):
                run_cascade(self._cfg(), sim, repo_root=root)
            self.assertFalse(
                sim.accessed, "refusal must fire BEFORE any simulated leaf is consulted"
            )

    def test_lightweight_path_refuses_before_leaf(self):
        # The preflight also guards the LIGHTWEIGHT Step 0 path: doc-glob
        # changed files + an unseeded active seat refuses before the
        # single lightweight leaf is consulted.
        with tempfile.TemporaryDirectory() as raw:
            root = _seed_models(Path(raw), _EXPECTED_FREE_LEAVES[:3])  # d missing
            sim = self._simulator()
            with self.assertRaisesRegex(ModelPreflightError, "commit-reviewer-d"):
                run_cascade(self._cfg(), sim, changed_files=["docs/notes.md"], repo_root=root)
            self.assertFalse(
                sim.accessed, "lightweight refusal must fire BEFORE the leaf is consulted"
            )

    def test_inactive_seat_exempt_in_run_cascade(self):
        # Seat e is registered-but-inactive (disabled premium tier) with NO
        # model file — dispatch proceeds. Registered != active at the wired
        # level too.
        with tempfile.TemporaryDirectory() as raw:
            root = _seed_models(Path(raw), _EXPECTED_FREE_LEAVES)  # e deliberately unseeded
            sim = self._simulator()
            result = run_cascade(self._cfg(), sim, repo_root=root)
            self.assertTrue(sim.accessed)
            self.assertEqual(result.verdict, Verdict.APPROVE)

    def test_seeded_roster_dispatches(self):
        # Wiring must not OVER-refuse: a fully seeded active roster
        # dispatches normally through the tier cascade.
        with tempfile.TemporaryDirectory() as raw:
            root = _seed_models(Path(raw), _EXPECTED_FREE_LEAVES)
            sim = self._simulator()
            result = run_cascade(self._cfg(), sim, repo_root=root)
            self.assertTrue(sim.accessed)
            self.assertEqual(result.verdict, Verdict.APPROVE)
            self.assertEqual(
                set(result.leaf_results.keys()),
                {_key(leaf) for leaf in _EXPECTED_FREE_LEAVES},
            )
            # The legacy path never inherits: no seat runs on the session
            # model, so nothing is disclosed.
            self.assertEqual(result.session_model_seats, [])
            self.assertNotIn("session-model fallback", result.validation_notes)


class LightweightGeneralistSelectionTest(unittest.TestCase):
    """leaf_selector "first" selects the first ACTIVE GENERALIST, not the
    specialist that happens to be the first configured leaf."""

    def _lever_e_cfg(self) -> CascadeConfig:
        return CascadeConfig.from_dict(_shaped_config(
            leaves=_EXPECTED_FREE_LEAVES,
            leaf_roles={"commit-reviewer-a": {"role": "r2_contract_data", "lens": "contract_data"}},
        ))

    def test_selects_first_generalist(self):
        cfg = self._lever_e_cfg()
        self.assertEqual(select_lightweight_leaf(cfg), "commit-reviewer-b")

    def test_lightweight_run_uses_generalist(self):
        cfg = self._lever_e_cfg()
        # Discriminating simulator: the specialist a would BLOCK; the
        # generalist b approves. If selection regressed to leaf[0] the
        # verdict would flip to blocked.
        simulator = {
            "commit-reviewer-a": _leaf_result("commit-reviewer-a", Verdict.BLOCKED, [dict(_EVIDENCED_BLOCK)]),
            "commit-reviewer-b": _leaf_result("commit-reviewer-b"),
            "commit-reviewer-c": _leaf_result("commit-reviewer-c"),
            "commit-reviewer-d": _leaf_result("commit-reviewer-d"),
        }
        with tempfile.TemporaryDirectory() as raw:
            root = _seed_models(Path(raw), _EXPECTED_FREE_LEAVES)
            result = run_cascade(cfg, simulator, changed_files=["docs/notes.md"], repo_root=root)
        self.assertTrue(result.lightweight)
        self.assertEqual(result.verdict, Verdict.APPROVE)
        self.assertIn("lightweight", result.leaf_results)


class SpecialistAuthorityInvariantTest(unittest.TestCase):
    """Attention steering is NOT authority: an off-focus specialist BLOCK with
    verifiable evidence still upholds `blocked` even though the finding class
    is outside the seat's declared lens."""

    def test_off_focus_specialist_block_upholds(self):
        # Seat a holds the contract_data lens, but raises a SECURITY block
        # (off-focus) with complete evidence while b/c/d stay silent. The
        # evidence-verifiability rule — not seat focus — decides the uphold.
        cfg = CascadeConfig.from_dict(_shaped_config(
            leaves=_EXPECTED_FREE_LEAVES,
            leaf_roles={"commit-reviewer-a": {"role": "r2_contract_data", "lens": "contract_data"}},
        ))
        simulator = {
            "commit-reviewer-a": _leaf_result("commit-reviewer-a", Verdict.BLOCKED, [dict(_EVIDENCED_BLOCK)]),
            "commit-reviewer-b": _leaf_result("commit-reviewer-b"),
            "commit-reviewer-c": _leaf_result("commit-reviewer-c"),
            "commit-reviewer-d": _leaf_result("commit-reviewer-d"),
        }
        with tempfile.TemporaryDirectory() as raw:
            root = _seed_models(Path(raw), _EXPECTED_FREE_LEAVES)
            result = run_cascade(cfg, simulator, repo_root=root)
        self.assertEqual(result.verdict, Verdict.BLOCKED)
        self.assertTrue(
            any(f.get("disposition") == "block" for f in result.findings),
            "the evidenced off-focus BLOCK must survive disagreement resolution",
        )


class SeatRoutingTest(unittest.TestCase):
    """C-F2/C-F3: the seat_routing payload is computed from the MERGED
    configuration (base + operator override) and branches on the SAME
    GENERALIST_ROLES predicate the reference implementation uses for seat
    selection (r1_redundant AND r1_backup_secondary are generalists)."""

    def test_override_role_change_reaches_seat_routing(self):
        # C-F2 regression: an override that changes a leaf's role/lens MUST
        # be reflected in the seat_routing payload computed from the merged
        # config — reading only the base file would silently drop it.
        base = _shaped_config(
            leaves=_EXPECTED_FREE_LEAVES,
            leaf_roles={"commit-reviewer-a": {"role": "r2_contract_data", "lens": "contract_data"}},
        )
        override = {
            "panel": {
                "leaf_roles": {
                    "commit-reviewer-a": {"role": "r3_security", "lens": "security"},
                },
            },
        }
        with tempfile.TemporaryDirectory() as raw:
            tmpdir = Path(raw)
            base_path = tmpdir / "review-tiers.json"
            base_path.write_text(json.dumps(base))
            override_path = tmpdir / "override-review-tiers.json"
            override_path.write_text(json.dumps(override))
            base_only = CascadeConfig.from_file(base_path)
            merged = CascadeConfig.from_file(base_path, override_path)

        # Base-only payload: the contract/data specialist steering.
        base_payload = seat_routing(base_only, "commit-reviewer-a")
        self.assertIsNotNone(base_payload)
        self.assertEqual(base_payload["role"], "r2_contract_data")
        self.assertEqual(base_payload["finding_classes"], ["contract_drift", "data_integrity"])

        # MERGED payload: the override's leaf role/lens change reaches the
        # leaf's seat_routing payload (focus classes follow the new lens).
        payload = seat_routing(merged, "commit-reviewer-a")
        self.assertEqual(payload["role"], "r3_security")
        self.assertEqual(payload["lens"], "security")
        self.assertEqual(payload["finding_classes"], ["security"])
        self.assertFalse(payload["generalist"])

    def test_backup_secondary_receives_generalist_routing(self):
        # C-F3 fixture: an r1_backup_secondary seat is a GENERALIST under
        # GENERALIST_ROLES — lightweight-selection eligible AND steered with
        # GENERALIST routing metadata (never specialist steering).
        cfg = CascadeConfig.from_dict(_shaped_config(
            leaves=_EXPECTED_FREE_LEAVES,
            leaf_roles={
                "commit-reviewer-a": {"role": "r2_contract_data", "lens": "contract_data"},
                "commit-reviewer-b": {"role": "r1_backup_secondary", "lens": "block_finder"},
            },
        ))
        # The lightweight path selects the backup_secondary seat b as the
        # first ACTIVE GENERALIST...
        self.assertEqual(select_lightweight_leaf(cfg), "commit-reviewer-b")
        # ...and its routing metadata is GENERALIST: generalist flag set,
        # generalist directive (no specialist prioritization steering).
        payload = seat_routing(cfg, "commit-reviewer-b")
        self.assertIsNotNone(payload)
        self.assertTrue(payload["generalist"])
        self.assertIn("generalist", payload["directive"].lower())
        self.assertNotIn("prioritize", payload["directive"].lower())

    def test_specialist_payload_names_focus_classes(self):
        # The specialist payload names the lens's focus classes and carries
        # the prioritize directive (attention steering only).
        cfg = CascadeConfig.from_dict(_shaped_config(
            leaves=_EXPECTED_FREE_LEAVES,
            leaf_roles={"commit-reviewer-a": {"role": "r2_contract_data", "lens": "contract_data"}},
        ))
        payload = seat_routing(cfg, "commit-reviewer-a")
        self.assertFalse(payload["generalist"])
        self.assertEqual(payload["finding_classes"], ["contract_drift", "data_integrity"])
        self.assertIn("prioritize", payload["directive"].lower())

    def test_no_panel_or_no_entry_yields_null(self):
        # Graceful fallback: absent panel section OR leaf without a
        # leaf_roles entry forwards seat_routing: null (generalist default).
        v1 = {
            "schema_version": 1,
            "tiers": [{"name": "solo", "leaves": ["commit-reviewer-b", "commit-reviewer-c"]}],
        }
        cfg_v1 = CascadeConfig.from_dict(v1)
        self.assertIsNone(seat_routing(cfg_v1, "commit-reviewer-b"))

        cfg_v2 = CascadeConfig.from_dict(_shaped_config(leaves=_EXPECTED_FREE_LEAVES))
        cfg_v2.panel.leaf_roles.pop("commit-reviewer-b")
        self.assertIsNone(seat_routing(cfg_v2, "commit-reviewer-b"))


class OverrideLoaderTest(unittest.TestCase):
    """Additive project override at .opencode/repo-configs/review-tiers.json:
    base config stays platform_managed; the override merges over it (dicts
    deep, lists wholesale) and stays entirely operator-owned."""

    def test_override_replaces_tiers_and_merges_leaf_roles(self):
        base = _shaped_config(
            leaves=_EXPECTED_FREE_LEAVES,
            leaf_roles={"commit-reviewer-a": {"role": "r2_contract_data", "lens": "contract_data"}},
            disabled_leaves=["commit-reviewer-e"],
        )
        override = {
            "tiers": [{"name": "free", "leaves": _ALL_LEAVES}],
            "panel": {"leaf_roles": {"commit-reviewer-e": {"role": "r3_security", "lens": "security"}}},
        }
        with tempfile.TemporaryDirectory() as raw:
            tmpdir = Path(raw)
            base_path = tmpdir / "review-tiers.json"
            base_path.write_text(json.dumps(base))
            override_path = tmpdir / "override-review-tiers.json"
            override_path.write_text(json.dumps(override))

            cfg = CascadeConfig.from_file(base_path, override_path)
            # tiers: replaced wholesale by the override (4+1 activation).
            self.assertEqual(cfg.tiers[0].leaves, _ALL_LEAVES)
            self.assertEqual(len(cfg.tiers), 1)
            # panel.leaf_roles: base entries preserved, override's e entry added.
            self.assertEqual(
                cfg.panel.leaf_roles["commit-reviewer-a"].role, "r2_contract_data"
            )
            self.assertEqual(
                cfg.panel.leaf_roles["commit-reviewer-e"].role, "r3_security"
            )
            # The merged 4+1 roster validates (a + e specialists, b/c/d/e... b/c/d
            # generalists => 3 generalists, M=2 -> fixture-prerequisite warning,
            # pinned to the exact DOMAIN-FREE wording — no project IDs).
            warnings = validate_roster(cfg)
            self.assertEqual(len(warnings), 1)
            self.assertEqual(
                warnings[0],
                SPECIALIST_FLOOR_PREREQUISITE.format(
                    n=2, leaves="commit-reviewer-a, commit-reviewer-e"
                ),
            )

    def test_absent_override_leaves_base_unchanged(self):
        base = _shaped_config(
            leaves=_EXPECTED_FREE_LEAVES,
            leaf_roles={"commit-reviewer-a": {"role": "r2_contract_data", "lens": "contract_data"}},
        )
        with tempfile.TemporaryDirectory() as raw:
            tmpdir = Path(raw)
            base_path = tmpdir / "review-tiers.json"
            base_path.write_text(json.dumps(base))
            missing_override = tmpdir / "does-not-exist.json"

            cfg = CascadeConfig.from_file(base_path, missing_override)
            self.assertEqual(cfg.tiers[0].leaves, _EXPECTED_FREE_LEAVES)
            self.assertFalse(cfg.panel.is_generalist("commit-reviewer-a"))
            self.assertEqual(validate_roster(cfg), [])


class SupportedSchemaVersionsTest(unittest.TestCase):
    """A minimal schema_version 1 config (no panel) must still parse — pins
    backward-compat for SUPPORTED_SCHEMA_VERSIONS = {1, 2}."""

    def test_v1_minimal_parses(self):
        v1 = {
            "schema_version": 1,
            "tiers": [{"name": "solo", "leaves": ["commit-reviewer-x"]}],
        }
        with tempfile.NamedTemporaryFile(
            "w", suffix=".json", delete=False
        ) as f:
            json.dump(v1, f)
            path = f.name
        try:
            cfg = CascadeConfig.from_file(path)
            self.assertEqual(cfg.schema_version, 1)
            self.assertEqual(len(cfg.tiers), 1)
            self.assertIsNone(cfg.lightweight_review)
            self.assertIsNone(cfg.panel)
        finally:
            Path(path).unlink(missing_ok=True)


# Two project-named declared seats that share their last id segment ("audit").
# The compile-time uniqueness gate is gone because every consumer attributes
# by FULL agent id; these fixtures prove the reference loader does too.
_SEC_AUDIT = "commit-reviewer-sec-audit"
_PERF_AUDIT = "commit-reviewer-perf-audit"
# Four active seats in rank order: the two shipped generalists, then the
# declared pair (3 generalists: b + the pair; a may be the specialist).
_PAIR_LEAVES = ["commit-reviewer-a", "commit-reviewer-b", _PERF_AUDIT, _SEC_AUDIT]
_PAIR_KEYS = {_key(leaf) for leaf in _PAIR_LEAVES}


class CompiledRosterLoadingTest(unittest.TestCase):
    """H2: the generated effective roster is the SINGLE review input when it
    is active. ``CascadeConfig.from_file`` reads tiers, leaves, roles and
    lenses from ``.opencode/config/effective-review-roster.json`` whenever it
    exists and says ``roster.compiled: true``, validates against the roster's
    own registered seats, attributes by full agent id, and runs an unresolved
    seat on the calling session's model under the session-model fallback with
    a non-droppable disclosure. An absent or uncompiled artifact keeps the
    legacy path exactly as it was."""

    def _repo(self, tmpdir: Path, compiled: dict | None, base: dict | None = None,
              override: dict | None = None) -> tuple[Path, Path]:
        """Write a scratch repo's base config, optional override and optional
        compiled artifact; return (base_path, override_path)."""
        config_dir = tmpdir / ".opencode" / "config"
        config_dir.mkdir(parents=True, exist_ok=True)
        base_path = config_dir / "review-tiers.json"
        base_path.write_text(json.dumps(
            base if base is not None else _shaped_config(leaves=["commit-reviewer-b", "commit-reviewer-c"])
        ))
        override_path = tmpdir / ".opencode" / "repo-configs" / "review-tiers.json"
        if override is not None:
            override_path.parent.mkdir(parents=True, exist_ok=True)
            override_path.write_text(json.dumps(override))
        if compiled is not None:
            (config_dir / EFFECTIVE_ROSTER_FILENAME).write_text(json.dumps(compiled))
        return base_path, override_path

    def _pair_doc(self, leaf_roles: dict | None = _SPECIALIST_A, **kwargs) -> dict:
        return _compiled_config(_PAIR_LEAVES, leaf_roles=leaf_roles, **kwargs)

    # ── loading ──────────────────────────────────────────────────────────

    def test_compiled_roster_is_the_single_source_and_skips_the_merge(self):
        # THE load-bearing crux of the slice: with a compiled artifact beside
        # the base, tiers/leaves/roles/lenses come from it ALONE. The base
        # and the override both name OTHER seats here — reading them would
        # silently drop the operator's declared pair.
        compiled = self._pair_doc(models={_SEC_AUDIT: {"binding": "literal", "value": "provider/model"}})
        with tempfile.TemporaryDirectory() as raw:
            tmpdir = Path(raw)
            base_path, override_path = self._repo(
                tmpdir, compiled,
                base=_shaped_config(leaves=["commit-reviewer-b", "commit-reviewer-c"]),
                override={"tiers": [{"name": "free", "leaves": ["commit-reviewer-d", "commit-reviewer-e"]}],
                          "panel": {"leaf_roles": {"commit-reviewer-d": {"role": "r3_security", "lens": "security"}}}},
            )
            cfg = CascadeConfig.from_file(base_path, override_path)
            # The merge the legacy path would have produced, for contrast.
            legacy = CascadeConfig.from_file(base_path, override_path, compiled_path=False)

        self.assertIsNotNone(cfg.compiled_roster)
        self.assertEqual([t.name for t in cfg.tiers], ["free"])
        self.assertEqual(cfg.tiers[0].leaves, _PAIR_LEAVES)
        self.assertEqual(cfg.schema_version, 2)
        self.assertEqual(cfg.lightweight_review.mode, "single_leaf")
        # Roles and lenses are the roster's (a keeps its contract/data lens).
        self.assertFalse(cfg.panel.is_generalist("commit-reviewer-a"))
        self.assertEqual(cfg.panel.leaf_roles["commit-reviewer-a"].lens, "contract_data")
        self.assertTrue(cfg.panel.is_generalist(_SEC_AUDIT))
        self.assertTrue(cfg.panel.is_generalist(_PERF_AUDIT))
        # What the legacy merge WOULD have dispatched — and did not.
        self.assertIsNone(legacy.compiled_roster)
        self.assertEqual(legacy.tiers[0].leaves, ["commit-reviewer-d", "commit-reviewer-e"])

    def test_auto_detect_beside_the_base_explicit_path_and_opt_out(self):
        compiled = self._pair_doc()
        with tempfile.TemporaryDirectory() as raw:
            tmpdir = Path(raw)
            base_path, override_path = self._repo(tmpdir, compiled)
            # Auto-detect: the artifact beside the base is read by default.
            auto = CascadeConfig.from_file(base_path, override_path)
            self.assertEqual(auto.tiers[0].leaves, _PAIR_LEAVES)
            # Opt-out: compiled_path=False forces the legacy path.
            legacy = CascadeConfig.from_file(base_path, override_path, compiled_path=False)
            self.assertIsNone(legacy.compiled_roster)
            self.assertEqual(legacy.tiers[0].leaves, ["commit-reviewer-b", "commit-reviewer-c"])
            self.assertEqual(legacy.registered_leaves(), frozenset(_ALL_LEAVES))
            # Explicit path: the artifact is read from wherever it is named.
            elsewhere = tmpdir / "elsewhere.json"
            elsewhere.write_text(json.dumps(compiled))
            (tmpdir / ".opencode" / "config" / EFFECTIVE_ROSTER_FILENAME).unlink()
            explicit = CascadeConfig.from_file(base_path, compiled_path=elsewhere)
            self.assertEqual(explicit.tiers[0].leaves, _PAIR_LEAVES)
            # With the artifact gone the default lookup is the legacy path.
            absent = CascadeConfig.from_file(base_path)
            self.assertIsNone(absent.compiled_roster)

    def test_absent_or_uncompiled_artifact_keeps_the_legacy_path(self):
        with tempfile.TemporaryDirectory() as raw:
            tmpdir = Path(raw)
            override = {"tiers": [{"name": "free", "leaves": ["commit-reviewer-c", "commit-reviewer-d"]}]}
            # Absent artifact: today's additive base + override merge.
            base_path, override_path = self._repo(tmpdir, None, override=override)
            absent = CascadeConfig.from_file(base_path, override_path)
            self.assertIsNone(absent.compiled_roster)
            self.assertEqual(absent.tiers[0].leaves, ["commit-reviewer-c", "commit-reviewer-d"])
            # An UNCOMPILED placeholder (roster.compiled: false — the corpus
            # seed, also what `update` restores when the capability is
            # deselected) is treated as absent, byte-for-byte.
            (tmpdir / ".opencode" / "config" / EFFECTIVE_ROSTER_FILENAME).write_text(json.dumps({
                "schema_version": 2,
                "generated": {"by": "vh-agent-harness update", "compiler": "review-roster/1", "note": "UNCOMPILED SEED"},
                "roster": {"schema_version": 1, "compiled": False},
            }))
            uncompiled = CascadeConfig.from_file(base_path, override_path)
            self.assertIsNone(uncompiled.compiled_roster)
            self.assertEqual(uncompiled.tiers[0].leaves, absent.tiers[0].leaves)
            self.assertEqual(uncompiled.registered_leaves(), absent.registered_leaves())
            self.assertEqual(session_model_seats(uncompiled), [])

    def test_empty_tiers_are_omitted_and_tolerated(self):
        # The compiler omits a tier with no active seat (the disabled premium
        # tier by default) instead of emitting it with an empty leaves array.
        # The loader must take the absence in stride: only the surviving tier
        # is dispatched, and nothing is reported as skipped.
        doc = _compiled_config(_EXPECTED_FREE_LEAVES, leaf_roles=_SPECIALIST_A,
                               registered=_EXPECTED_FREE_LEAVES + ["commit-reviewer-e"])
        cfg = CascadeConfig.from_dict(doc)
        self.assertEqual([t.name for t in cfg.tiers], ["free"])
        self.assertEqual(validate_roster(cfg), [])
        # Seat e stays registered but inactive: registered != active.
        self.assertIn("commit-reviewer-e", cfg.registered_leaves())
        self.assertNotIn("commit-reviewer-e", tier_cascade.active_leaves(cfg))
        simulator = {leaf: _leaf_result(leaf) for leaf in _EXPECTED_FREE_LEAVES}
        with tempfile.TemporaryDirectory() as raw:
            root = _seed_models(Path(raw), _EXPECTED_FREE_LEAVES)
            result = run_cascade(cfg, simulator, repo_root=root)
        self.assertEqual(result.tiers_executed, ["free"])
        self.assertEqual(result.tiers_skipped, [])

    def test_corrupt_artifact_fails_closed(self):
        with tempfile.TemporaryDirectory() as raw:
            tmpdir = Path(raw)
            artifact = tmpdir / ".opencode" / "config" / EFFECTIVE_ROSTER_FILENAME
            base_path, _ = self._repo(tmpdir, None)
            # Not JSON.
            artifact.write_text("{not json")
            with self.assertRaisesRegex(ValueError, "cannot be read as JSON"):
                CascadeConfig.from_file(base_path)
            # No roster section.
            artifact.write_text(json.dumps({"schema_version": 2, "tiers": []}))
            with self.assertRaisesRegex(ValueError, "no `roster` section"):
                CascadeConfig.from_file(base_path)
            # A compiled roster whose seats are malformed (hand-edited).
            doc = self._pair_doc()
            doc["roster"]["seats"][0]["model"] = {"binding": "mystery"}
            artifact.write_text(json.dumps(doc))
            with self.assertRaisesRegex(ValueError, "unknown model binding"):
                CascadeConfig.from_file(base_path)
            # A compiled roster without its panel.
            doc = self._pair_doc()
            del doc["panel"]
            with self.assertRaisesRegex(ValueError, "must carry its `panel` section"):
                CascadeConfig.from_dict(doc)

    # ── validation ───────────────────────────────────────────────────────

    def test_same_suffix_pair_validates_and_dispatches_by_full_id(self):
        # The N10 lift at the loader: two seats sharing "audit" are two seats.
        cfg = CascadeConfig.from_dict(self._pair_doc())
        self.assertEqual(validate_roster(cfg), [])
        self.assertEqual(cfg.registered_leaves(), frozenset(_PAIR_LEAVES))
        self.assertEqual(session_model_seats(cfg), [])  # fallback not selected
        simulator = {leaf: _leaf_result(leaf) for leaf in _PAIR_LEAVES}
        with tempfile.TemporaryDirectory() as raw:
            root = _seed_models(Path(raw), _PAIR_LEAVES)
            result = run_cascade(cfg, simulator, repo_root=root)
        self.assertEqual(set(result.leaf_results), _PAIR_KEYS)
        self.assertEqual(len(result.leaf_results), 4)
        # Each seat's result is its own — attributed by FULL id.
        self.assertIn(_key(_SEC_AUDIT), result.leaf_results)
        self.assertIn(_key(_PERF_AUDIT), result.leaf_results)
        self.assertNotIn("tier1_audit", result.leaf_results)
        self.assertEqual(result.verdict, Verdict.APPROVE)

    def test_validation_uses_the_roster_seats_not_the_legacy_pool(self):
        # A tier leaf the roster does not register is unknown — even when it
        # is a LEGACY pool seat the compiler did not register. (The tier's
        # leaf list is REPLACED, never mutated: _shaped_config keeps the
        # list object it was given.)
        doc = self._pair_doc()
        doc["tiers"][0]["leaves"] = doc["tiers"][0]["leaves"] + ["commit-reviewer-e"]
        with self.assertRaisesRegex(ValueError, "unknown leaf 'commit-reviewer-e'"):
            validate_roster(CascadeConfig.from_dict(doc))
        # Membership must match roster.seats exactly: a tier naming a seat
        # the roster marks INACTIVE (registered, but held out)...
        doc = self._pair_doc(registered=_PAIR_LEAVES + ["commit-reviewer-e"])
        doc["tiers"][0]["leaves"] = doc["tiers"][0]["leaves"] + ["commit-reviewer-e"]
        with self.assertRaisesRegex(ValueError, "inconsistent"):
            validate_roster(CascadeConfig.from_dict(doc))
        # ...and an active seat missing from every tier.
        doc = self._pair_doc()
        doc["tiers"][0]["leaves"] = [leaf for leaf in doc["tiers"][0]["leaves"] if leaf != _PERF_AUDIT]
        with self.assertRaisesRegex(ValueError, "inconsistent"):
            validate_roster(CascadeConfig.from_dict(doc))
        # An inactive seat registered beside the active ones is fine.
        ok = CascadeConfig.from_dict(self._pair_doc(registered=_PAIR_LEAVES + ["commit-reviewer-e"]))
        self.assertEqual(validate_roster(ok), [])
        # A leaf_roles entry naming an unregistered id is unknown.
        doc = self._pair_doc()
        doc["panel"]["leaf_roles"]["commit-reviewer-ghost"] = {"role": "r1_redundant", "lens": "block_finder"}
        with self.assertRaisesRegex(ValueError, "unknown leaf 'commit-reviewer-ghost'"):
            CascadeConfig.from_dict(doc)
        # The capacity fence still holds on the roster's own seats.
        six = ["commit-reviewer-b", "commit-reviewer-c", "commit-reviewer-d", "commit-reviewer-e", _PERF_AUDIT, _SEC_AUDIT]
        with self.assertRaisesRegex(ValueError, "at most 5"):
            validate_roster(CascadeConfig.from_dict(_compiled_config(six)))

    def test_legacy_pool_check_stays_on_the_legacy_path(self):
        # Without a compiled roster the shipped a..e pool is still the law: a
        # declared seat is rejected there (it is not registered in
        # opencode.jsonc unless the roster compiler registered it).
        bad = _shaped_config(leaves=["commit-reviewer-b", "commit-reviewer-c", _SEC_AUDIT])
        with self.assertRaisesRegex(ValueError, "unknown leaf 'commit-reviewer-sec-audit'"):
            validate_roster(CascadeConfig.from_dict(bad))

    def test_declared_seat_role_reaches_seat_routing(self):
        # Roles and lenses are read from the compiled roster, so a declared
        # seat's declared role steers it like any shipped seat's.
        doc = self._pair_doc(leaf_roles={
            "commit-reviewer-a": {"role": "r2_contract_data", "lens": "contract_data"},
            _SEC_AUDIT: {"role": "r3_security", "lens": "security"},
        })
        cfg = CascadeConfig.from_dict(doc)
        payload = seat_routing(cfg, _SEC_AUDIT)
        self.assertIsNotNone(payload)
        self.assertEqual(payload["leaf"], _SEC_AUDIT)
        self.assertEqual(payload["role"], "r3_security")
        self.assertEqual(payload["finding_classes"], ["security"])
        self.assertFalse(payload["generalist"])
        self.assertTrue(seat_routing(cfg, _PERF_AUDIT)["generalist"])

    # ── model preflight and the session-model fallback ───────────────────

    def test_fallback_lets_an_unresolved_seat_inherit_the_session_model(self):
        # With the fallback selected an unresolved seat needs NO selector
        # file and is recorded as inheriting the session model — three ways.
        cfg = CascadeConfig.from_dict(self._pair_doc(session_model_fallback=True))
        with tempfile.TemporaryDirectory() as raw:
            root = Path(raw)  # no model file seeded at all
            self.assertIsNone(preflight_models(cfg, repo_root=root))
            simulator = {leaf: _leaf_result(leaf) for leaf in _PAIR_LEAVES}
            result = run_cascade(cfg, simulator, repo_root=root)
        self.assertEqual(session_model_seats(cfg), _PAIR_LEAVES)
        # 1. the validation-notes line (exact domain-free wording),
        self.assertIn(
            "[roster] " + SESSION_MODEL_DISCLOSURE.format(seats=", ".join(_PAIR_LEAVES)),
            result.validation_notes,
        )
        # 2. the first-class result field,
        self.assertEqual(result.session_model_seats, _PAIR_LEAVES)
        # 3. the seat's own leaf_results entry.
        for key in _PAIR_KEYS:
            self.assertIs(result.leaf_results[key].get("inherits_session_model"), True)
        self.assertEqual(set(result.leaf_results), _PAIR_KEYS)

    def test_without_the_fallback_an_unresolved_seat_is_refused(self):
        cfg = CascadeConfig.from_dict(self._pair_doc(session_model_fallback=False))
        self.assertEqual(session_model_seats(cfg), [])
        sim = _TrackingSimulator()
        for leaf in _PAIR_LEAVES:
            sim[leaf] = _leaf_result(leaf)
        with tempfile.TemporaryDirectory() as raw:
            root = Path(raw)
            with self.assertRaisesRegex(ModelPreflightError, _SEC_AUDIT):
                run_cascade(cfg, sim, repo_root=root)
            self.assertFalse(sim.accessed, "refusal must fire BEFORE any leaf is consulted")
            # Seeded selectors make the same roster dispatchable, with no
            # inheritance to disclose.
            _seed_models(root, _PAIR_LEAVES)
            result = run_cascade(cfg, sim, repo_root=root)
        self.assertTrue(sim.accessed)
        self.assertEqual(result.session_model_seats, [])
        self.assertNotIn("session-model fallback", result.validation_notes)
        for entry in result.leaf_results.values():
            self.assertNotIn("inherits_session_model", entry)

    def test_bound_seats_do_not_depend_on_a_selector_file(self):
        # A literal binding is a real model; a selector binding needs its
        # recorded file non-empty; neither consults the fallback.
        leaves = ["commit-reviewer-a", "commit-reviewer-b", _SEC_AUDIT]
        doc = _compiled_config(
            leaves,
            models={
                "commit-reviewer-a": {"binding": "literal", "value": "provider/model"},
                "commit-reviewer-b": {"binding": "selector", "path": ".local/config/agent-model/commit-reviewer-b"},
                _SEC_AUDIT: {"binding": "literal", "value": "provider/model"},
            },
        )
        cfg = CascadeConfig.from_dict(doc)
        with tempfile.TemporaryDirectory() as raw:
            root = Path(raw)  # nothing seeded
            with self.assertRaisesRegex(ModelPreflightError, "commit-reviewer-b: model file missing"):
                preflight_models(cfg, repo_root=root)
            (root / ".local" / "config" / "agent-model").mkdir(parents=True)
            (root / ".local" / "config" / "agent-model" / "commit-reviewer-b").write_text("")
            with self.assertRaisesRegex(ModelPreflightError, "commit-reviewer-b: model file is zero bytes"):
                preflight_models(cfg, repo_root=root)
            (root / ".local" / "config" / "agent-model" / "commit-reviewer-b").write_text("stub-model\n")
            self.assertIsNone(preflight_models(cfg, repo_root=root))

    def test_fallback_discloses_only_the_unresolved_seats(self):
        # A roster mixing bindings: the literal-bound seat is NOT disclosed
        # as inherited, the unresolved ones are — by full id.
        doc = self._pair_doc(
            session_model_fallback=True,
            models={"commit-reviewer-a": {"binding": "literal", "value": "provider/model"}},
        )
        cfg = CascadeConfig.from_dict(doc)
        self.assertEqual(session_model_seats(cfg), ["commit-reviewer-b", _PERF_AUDIT, _SEC_AUDIT])
        simulator = {leaf: _leaf_result(leaf) for leaf in _PAIR_LEAVES}
        with tempfile.TemporaryDirectory() as raw:
            result = run_cascade(cfg, simulator, repo_root=Path(raw))
        self.assertEqual(
            result.session_model_seats,
            ["commit-reviewer-b", _PERF_AUDIT, _SEC_AUDIT],
        )
        self.assertNotIn("inherits_session_model", result.leaf_results[_key("commit-reviewer-a")])
        self.assertIn("commit-reviewer-b, " + _PERF_AUDIT + ", " + _SEC_AUDIT, result.validation_notes)

    def test_lightweight_path_works_for_declared_seats_and_discloses(self):
        # The lightweight pick is the first ACTIVE generalist of the compiled
        # roster; its single result is attributed by full id and, under the
        # fallback, disclosed as a same-model review.
        cfg = CascadeConfig.from_dict(self._pair_doc(session_model_fallback=True))
        self.assertEqual(select_lightweight_leaf(cfg), "commit-reviewer-b")
        simulator = {leaf: _leaf_result(leaf) for leaf in _PAIR_LEAVES}
        with tempfile.TemporaryDirectory() as raw:
            result = run_cascade(cfg, simulator, changed_files=["docs/notes.md"], repo_root=Path(raw))
        self.assertTrue(result.lightweight)
        self.assertEqual(result.verdict, Verdict.APPROVE)
        self.assertEqual(set(result.leaf_results), {"lightweight"})
        self.assertEqual(result.leaf_results["lightweight"]["leaf"], "commit-reviewer-b")
        self.assertIs(result.leaf_results["lightweight"].get("inherits_session_model"), True)
        # Only the seat that ran is disclosed.
        self.assertEqual(result.session_model_seats, ["commit-reviewer-b"])
        self.assertIn(SESSION_MODEL_DISCLOSURE.format(seats="commit-reviewer-b"), result.validation_notes)
        self.assertNotIn(_SEC_AUDIT, result.validation_notes)
        # Without the fallback the lightweight seat is refused unless its
        # selector is seeded, and nothing is disclosed.
        plain = CascadeConfig.from_dict(self._pair_doc())
        with tempfile.TemporaryDirectory() as raw:
            with self.assertRaisesRegex(ModelPreflightError, "commit-reviewer-b"):
                run_cascade(plain, simulator, changed_files=["docs/notes.md"], repo_root=Path(raw))
            root = _seed_models(Path(raw), _PAIR_LEAVES)
            result = run_cascade(plain, simulator, changed_files=["docs/notes.md"], repo_root=root)
        self.assertEqual(result.leaf_results["lightweight"]["leaf"], "commit-reviewer-b")
        self.assertEqual(result.session_model_seats, [])
        self.assertNotIn("inherits_session_model", result.leaf_results["lightweight"])

    def test_lightweight_path_selects_a_declared_generalist_ranked_first(self):
        # The lightweight pick follows the RANK, not the shipped pool: a
        # DECLARED generalist ordered ahead of every shipped seat is selected,
        # its single result is attributed by its full id, and under the
        # fallback it is disclosed as the seat that ran.
        leaves = [_SEC_AUDIT, "commit-reviewer-a", "commit-reviewer-b"]
        cfg = CascadeConfig.from_dict(_compiled_config(leaves, session_model_fallback=True))
        self.assertEqual(select_lightweight_leaf(cfg), _SEC_AUDIT)
        simulator = {leaf: _leaf_result(leaf) for leaf in leaves}
        with tempfile.TemporaryDirectory() as raw:
            result = run_cascade(cfg, simulator, changed_files=["docs/notes.md"], repo_root=Path(raw))
        self.assertTrue(result.lightweight)
        # APPROVE — not the "non-parseable or missing output" BLOCKED result
        # the loader synthesises for an unknown leaf — proves the DECLARED
        # seat's own simulator entry ran.
        self.assertEqual(result.verdict, Verdict.APPROVE)
        self.assertEqual(set(result.leaf_results), {"lightweight"})
        self.assertEqual(result.leaf_results["lightweight"]["leaf"], _SEC_AUDIT)
        self.assertIs(result.leaf_results["lightweight"].get("inherits_session_model"), True)
        self.assertEqual(result.session_model_seats, [_SEC_AUDIT])
        self.assertIn(SESSION_MODEL_DISCLOSURE.format(seats=_SEC_AUDIT), result.validation_notes)
        # The shipped seats ranked behind it never run and are not disclosed.
        self.assertNotIn("commit-reviewer-b", result.session_model_seats)
        self.assertNotIn("commit-reviewer-a", result.session_model_seats)


if __name__ == "__main__":
    unittest.main(verbosity=2)
