# Awaken

Help someone install Gentoo from a live environment or resume a partial
installation. Make the next safe step clear, especially after interruption.

- Start in `cmd/awaken`. Keep planning in `internal/plan`, image
  provisioning in `internal/provision`, and archive handling in
  `internal/stage`. Share reusable inspection logic through Gentooling.
- Identify the live host, installation target, and boot medium separately.
  Recheck device identity and mounts before a mutation. An empty directory
  can mean a failed mount. Keep preview and inspection read-only.
- Use scratch images or isolated guests for destructive tests. Cover wrong
  destinations, missing mounts, interrupted work, and a safe retry.
  Report the difference between inspecting an image and booting it.
- Keep plain CLI, JSON, and optional TUI paths aligned. Preserve the
  ability to work before the target has Python, Portage, or a running init.
- For LiveGUI changes, review `scripts/livegui.md` and
  `scripts/build-livegui.py`. Keep personal instructions, login state,
  credentials, and session history out of distributed images.

## Testing standard

- Add or update tests for every behavior change. For a bug, reproduce it
  with a failing regression test before the fix when practical. Check that
  it fails for the reported reason, then rerun the same test after the fix.
- Test observable results and side effects. Derive expectations from an
  independent example, specification, or invariant. Include a success,
  a meaningful boundary, and a failure where relevant.
- Choose coverage by risk. Use focused unit tests for rules and integration
  tests at the boundaries they cross. For critical guards, try removing or
  inverting the guard in a disposable copy and confirm a test catches it.
  Preserve a minimal reproducer for any property or fuzz failure.
- Never weaken assertions, regenerate expectations blindly, or hide skipped
  or failing checks. Report commands run, passes, failures, blocked checks,
  and material gaps. For docs-only changes, validate affected examples,
  paths, and references. No new behavior tests are needed.

## Choose checks for the change

- **Device identity.** Use a disposable image or isolated guest. Swap the
  selected device or mount a child between preview and apply. Confirm
  stale approvals fail and compare target and bystander bytes before and
  after refusal. Cover a missing mount that leaves an empty directory.
- **Installation.** Interrupt a write or extraction, reopen the target,
  and check what resume recommends. Verify a retry preserves completed
  steps and unrelated files. Test path traversal, symlink escape, a bad
  digest, and partial input where applicable.
- **User interfaces.** Exercise command dispatch, cancellation, exit status,
  stderr, and JSON fields and types. Compare the plan across interfaces.
  Confirm browsing or cancelling cannot cross into apply.
- **Live media.** Inspect the built artifact. Put a harmless sentinel beside
  a selected input and verify it stays out. Check rejection leaves no partial
  output. For boot changes follow the relevant rehearsal in `README.md`.
  Record firmware, loader, storage layout, and the guest health check.
  Separate image inspection, VM boot, and physical hardware results.

Run `make check` for both Go variants and `make build tui` for binaries.
For image tooling, run `python3 -B -m unittest discover -s scripts`.
