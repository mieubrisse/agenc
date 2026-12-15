Rex Private Server Harness Implementation Plan
==============================================

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `make rex-smoke` runs the Rex smoke test against a throwaway private Rex server (issue #11).

**Architecture:** A bash runner owns the private server's lifecycle and environment; the existing smoke script runs unchanged except for sharing its stand-in `claude`.

**Tech Stack:** bash 3.2, GNU make, Rex CLI 1.0.1.

**Spec:** `docs/superpowers/specs/2026-12-15-rex-private-server-harness-design.md`

Global Constraints
------------------

- The runner never contacts the developer's own Rex server: every `rex` call it makes carries `--autostart=false` and an explicit `REX_SERVER=unix://<W>/run/server.sock`.
- Server start command and environment exactly as the spec's Design section (`env -i`, stand-in first on PATH, the which-a-claude gate).
- bash 3.2 compatible; no `grep -q` after a pipe under pipefail.
- No `rm -rf` outside the runner's own `mktemp -d` directory.
- `git commit -s`; Conventional Commits.

Review Focus
------------

- The runner killed mid-run: the private server is stopped and its directory removed.
- The private server fails to start (e.g. the socket path is too long for macOS's 104-byte limit): fail fast with the server log, never fall through to the default server.
- A caller whose `REX_SERVER` points at their live server: refused.
- A block that would run the real `claude`: the runner stops before the smoke starts.

---

### Task 1: Runner, shared stand-in, make target, docs

**Files:**
- Create: `scripts/rex-private-smoke.sh`, `scripts/testdata/rex-standin-claude`
- Modify: `scripts/rex-smoke.sh` (section 7b stand-in, header), `Makefile`, `CLAUDE.md`

- [ ] **Step 1:** Move the stand-in into `scripts/testdata/rex-standin-claude`; make section 7b copy it into its fakebin. `bash -n scripts/rex-smoke.sh` passes.
- [ ] **Step 2:** Write `scripts/rex-private-smoke.sh` per the spec.
- [ ] **Step 3:** Add `make rex-smoke`.
- [ ] **Step 4: Verify** — run `make rex-smoke` (see the dispatch brief for safety rules). Expected: every check PASS, exit 0. Then confirm the private server's PID is gone and its directory removed.
- [ ] **Step 5:** Docs, then commit `test(rex): run the Rex smoke test against a private, throwaway Rex server`.
