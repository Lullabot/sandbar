---
id: 4
group: "docs"
dependencies: [2, 3]
status: "completed"
created: 2026-12-21
skills:
  - technical-writing
complexity_score: 2
---
# Document the PR binaries workflow

## Objective
Describe the new workflow for agents (AGENTS.md) and contributors (docs site), including the manual step that makes its check required.

## Skills Required
Technical writing to the project's writing guide (MkDocs Material).

## Acceptance Criteria
- [ ] AGENTS.md's "CI" section has a paragraph on `.github/workflows/pr-binaries.yml`, placed like the existing `docs.yml` paragraph. It covers: triggers `pull_request` + `merge_group` with no paths filter because it is a required check; the `build` job cross-compiles via a GoReleaser snapshot (`snapshot.version_template` reads `SANDBAR_SNAPSHOT_VERSION`, stamping `pr-<N>-<sha>`); only same-repo PRs upload artifacts (unzipped tar.gz, 14 days) and get the sticky comment; the `comment` job alone holds `pull-requests: write`, renders templates from `.github/pr-binaries/` checked out from the base commit, and never runs PR code; and the check name `PR binaries / build`.
- [ ] `docs/contributing/development.md` has a short section, "Test a pull request's build", near "CI": where the comment and artifacts are, who gets them, the version string a PR build reports, and that changes to base-image roles aren't in a PR build.
- [ ] `docs/contributing/releases.md` notes, next to its one-time prerequisites, that a maintainer marks `PR binaries / build` as required in the `main` branch protection or ruleset after it has reported on a PR and a merge-group run.
- [ ] Wording follows `docs/contributing/writing-guide.md`, and its review checklist has been applied.
- [ ] `uvx --with-requirements docs/requirements.txt mkdocs build --strict` exits 0.

Use your internal Todo tool to track these and keep on track.

## Technical Requirements
MkDocs Material site under `docs/`. No new pages, so no `nav:` or `redirect_maps` change.

## Input Dependencies
Tasks 2 and 3: the final workflow, job names, template paths and conditions. Read `.github/workflows/pr-binaries.yml` and describe what it actually does.

## Output Artifacts
Edits to `AGENTS.md`, `docs/contributing/development.md` and `docs/contributing/releases.md`.

## Implementation Notes
<details>

**No tests.** Prose only; `mkdocs build --strict` is the check.

Read `docs/contributing/writing-guide.md` in full first. Keep each addition short. AGENTS.md's style is dense, explains why, and is wrapped at about 78 columns. Match the surrounding paragraphs. In AGENTS.md, the CI section opens with "Seven jobs" for `test.yml`; that count is about `test.yml` only and must not change. Add the new paragraph after the `docs.yml` paragraph.

Don't describe things the workflow doesn't do. Check every claim against `.github/workflows/pr-binaries.yml`.

**Commit hygiene:** don't commit. The orchestrator commits per phase.
</details>
