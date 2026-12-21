---
id: 27
summary: "Cross-compile sandbar on every PR as a required check, publish per-platform artifacts for same-repo PRs, and keep one sticky PR comment with download links and per-platform install notes"
created: 2026-12-21
---

# Plan: PR Binaries with a Sticky Download Comment

## Original Work Order

> make PRs compile binaries in CI, so features can be tested by end users more easily. There should be a pinned comment on PRs that updates with the latest compiled artifacts and lays out the differences for the different systems we target.

## Plan Clarifications

| Question | Answer |
| --- | --- |
| Does "pinned" mean one comment edited in place, or GitHub's "Pin comment" feature? | **One sticky comment, edited in place** on every push and found by a hidden marker. GitHub's pin feature is not used. |
| Which platforms should PR builds target? | **The same four as releases**: darwin/linux × amd64/arm64, matching `.goreleaser.yaml`. No Windows build. |
| Where are PR binaries hosted? | **GitHub Actions artifacts**, one per platform, linked from the comment. Testers need a GitHub login, and the artifacts expire. No tags or releases are created. This repo's immutable releases make per-PR prereleases a poor fit. |
| Do fork PRs get binaries and the comment? | **No, same-repo PRs only.** A fork PR's `pull_request` run has a read-only token, and commenting would need a separate privileged `workflow_run` job. Revised by the required-check decision below: the compile step itself still runs on forks so the check reports. |
| Which same-repo PRs get builds? | **All of them, including bot PRs** (Renovate, release-please), so a dependency bump can be tried as easily as a feature. |
| What does the comment explain? | A download table per OS/architecture; how to choose your build (Apple silicon = darwin/arm64, `uname -m`); per-OS unpack and run steps, including clearing macOS Gatekeeper quarantine for the unsigned binary and `chmod +x` on Linux; the Lima prerequisite; a caution that a PR binary shares state with an installed sandbar; and the commit SHA and build time. |
| What does `sandbar version` report for a PR build? | **`pr-<N>-<shortsha>`**, for example `pr-482-1a2b3c4`, stamped through the existing `main.version` ldflags hook. |
| Artifact retention? | **14 days.** |
| Documentation? | **AGENTS.md's CI section plus a short "test a pull request's build" section in the contributor docs.** |
| What if a build fails? | The comment is updated to say the latest commit has no binaries. It doesn't keep stale links that look current. |
| Required check? | **Yes.** The build runs on every PR, including forks, and on `merge_group`, and fails if any platform fails to build. Artifact upload and the comment happen only on same-repo PRs, and are skipped on fork PRs and merge-queue runs. Marking the check required in branch protection is a manual step for a maintainer. |
| Backwards compatibility? | **Not needed.** Nothing that exists changes. The release workflow and the release build's output stay as they are. |

## Executive Summary

Today a contributor or reviewer can try a PR's change only by checking out the branch and building it with Go. That rules out most end users, who are exactly the people a TUI change or a provisioning fix most needs feedback from. This plan makes CI cross-compile `sandbar` for every pull request, for all four platforms the project releases, and attach the binaries to the workflow run. On PRs from branches in this repository, one bot comment is kept up to date with download links for the newest commit and short, platform-specific instructions for installing and running a build.

The build reuses `.goreleaser.yaml` in snapshot mode instead of a hand-written `go build` matrix. That keeps PR archives identical in layout to release archives, including the `sand` compatibility link, the `CGO_ENABLED=0` setting the macOS keep-awake code depends on, and the stripped ldflags. It also means a PR that breaks the release build fails before it merges, not on release day. The version is stamped `pr-<N>-<shortsha>`, so a tester's `sandbar version` output, or a bug report that quotes it, names the PR and commit.

The compile is a required check. It runs on `pull_request` (forks included) and `merge_group`, as AGENTS.md requires for any required check. Only a same-repo PR run uploads artifacts and edits the comment, so fork code never runs with a write token. The comment is edited in place, not appended, and a failed build replaces stale download links with an explicit "no binaries for this commit" state.

## Context

### Current State vs Target State

| Current State | Target State | Why? |
| --- | --- | --- |
| Only release tags produce downloadable binaries (GoReleaser in `release-please.yml`). | Every PR commit produces darwin/linux × amd64/arm64 archives as Actions artifacts (same-repo PRs). | End users can test a change without a Go toolchain or a checkout. |
| A broken cross-compile (for example a darwin-only file or a platform-specific dependency) is found when a release is cut. | A required check cross-compiles all four targets on every PR and merge-queue candidate. | Release-day failures become PR failures. |
| A source build reports a bare short SHA as its version. | A PR build reports `pr-<N>-<shortsha>`. | Bug reports from testers identify the PR and commit. |
| Reviewers point testers at a branch with no instructions. | One sticky comment per PR links to the latest artifacts and explains the differences between platforms. | Testers get one place to look, which always matches the newest push. |
| AGENTS.md and the contributor docs describe `test.yml`, `docs.yml`, `release-please.yml` and the base-image workflows. | They also describe the PR binaries workflow and how to test a PR build. | AGENTS.md is required to stay accurate, and contributors need to know the feature exists. |

### Background

- **Release build.** `.goreleaser.yaml` builds `./cmd/sandbar` with `CGO_ENABLED=0` for darwin/linux × amd64/arm64, stamps `-X main.version={{.Version}}`, links `sand → sandbar` in a post-build hook, and packs tar.gz archives with README, LICENSE, CHANGELOG and the link. `release-please.yml` runs it only after a release is created, against a draft release, with a Homebrew tap token. GoReleaser's snapshot mode builds and archives without publishing, so the release and `brews` publishers don't run and no tap token is needed.
- **Version string.** `internal/version.String` returns the stamped release when it is neither empty nor `dev`, and otherwise falls back to the VCS revision. `internal/releasecheck` already treats a non-semver version as never out of date (`{"dev", "v1.3.0", false}` in its tests), so a `pr-…` version won't make the board show *Update available!*. This needs checking during implementation, not assuming.
- **CI conventions (AGENTS.md).** A required check must run on `merge_group` as well as `pull_request`. Only PR runs cancel superseded runs. Actions are pinned by full commit SHA with a version comment. Runners are `ubuntu-26.04`. Workflow-level `permissions` are `contents: read`, and wider permissions are granted per job.
- **Repository.** The repository is public. The last 40 PRs all came from Lullabot-owned branches, but fork PRs are possible and must not hang on a required check.
- **Artifact format.** Actions artifacts are normally delivered as zip files, and zip extraction does not preserve the Unix executable bit. Shipping GoReleaser's tar.gz archives, which do preserve it, avoids a broken `./sandbar` for testers. Whether `actions/upload-artifact` can upload a single file without the extra zip wrapper (an `archive: false`-style input) should be checked against the pinned action version during implementation. Without it, a tester unzips and then untars, and the comment's steps must say so.
- **Unsigned macOS binaries.** A file downloaded through a browser on macOS gets the `com.apple.quarantine` attribute, and Gatekeeper refuses to run an unsigned binary that carries it. Release binaries reach users through Homebrew, which handles this. PR binaries do not, so the comment must give the `xattr` step.
- **Base image.** A PR binary embeds the PR's playbook, so finalize-phase changes are testable. It still pins the published base image from `internal/baseimage/manifest_generated.go`, so a PR that changes base-phase roles is not fully exercised by its binary. This is a limitation to state, not to solve here.

## Architectural Approach

A new workflow, `.github/workflows/pr-binaries.yml`, has two jobs. **build** compiles every target and, on same-repo PRs only, uploads one artifact per platform. **comment** runs only for same-repo PRs, after build, whatever its result, and is the only job with `pull-requests: write`. It writes the sticky comment from build's outputs.

```mermaid
flowchart TD
    A[pull_request or merge_group] --> B[build job<br/>contents: read]
    B --> C[GoReleaser snapshot<br/>darwin/linux × amd64/arm64<br/>version pr-N-sha]
    C -->|any target fails| F[check fails]
    C -->|all built| D{same-repo PR?}
    D -->|no: fork or merge_group| E[check passes<br/>no upload, no comment]
    D -->|yes| G[upload 4 artifacts<br/>14-day retention]
    G --> H[comment job<br/>pull-requests: write]
    F --> I{same-repo PR?}
    I -->|yes| H
    H --> J[find comment by hidden marker]
    J -->|exists| K[edit in place]
    J -->|missing| L[create]
```

### Workflow triggers, gating and permissions

**Objective**: A check that can be required without blocking fork PRs or the merge queue, and that never gives fork code a write token.

- Triggers: `pull_request` and `merge_group`. No `paths` filter, because a required check must report on every PR. `workflow_dispatch` is optional and is not needed for this feature.
- Workflow-level `permissions: contents: read`. The comment job alone adds `pull-requests: write`. The build job never holds a write token.
- "Same-repo PR" means `github.event_name == 'pull_request'` and the PR's head repository is `github.repository`. Upload steps and the comment job are gated on that one condition, so fork PRs and merge-group runs compile and report but publish nothing.
- Concurrency follows `test.yml`: group by workflow and ref, and cancel in-progress runs only for `pull_request`. Cancelling a superseded PR run stops an older commit's comment update from overwriting a newer one's.
- The check's job name must be stable, because branch protection matches it by name. Make it explicit and descriptive, for example `PR binaries / build`, and record it in the docs and in the maintainer step.

### Snapshot build with a PR version stamp

**Objective**: Build exactly what a release would build, labelled so a tester's binary names its PR and commit.

- Run GoReleaser through the same pinned `goreleaser/goreleaser-action` and `~> v2` version constraint as `release-please.yml`, in snapshot mode with `--clean`, after a `setup-go` using `go-version-file: go.mod`. Snapshot mode must not invoke the release or `brews` publishers.
- Stamp the version with GoReleaser's snapshot version template, fed from the workflow (PR number and short head SHA). Change `.goreleaser.yaml` only by adding a `snapshot` section. The tag-driven release path must keep `{{.Version}}` from the tag, unchanged. For a merge-group run, which has no PR number, a SHA-based fallback is acceptable, since those artifacts are never published.
- Use the head commit's SHA for the stamp and the comment, not the synthetic merge commit `pull_request` checks out by default. Testers and reviewers think in terms of the branch's commits. Decide during implementation whether to check out the head SHA or keep the merge ref and only label with the head SHA. Building the merge ref tests what would merge, while the label must match what the PR page shows.
- The run fails if any of the four targets fails to compile or archive. This failure is what makes the check worth requiring.

### Artifact publication

**Objective**: One downloadable item per platform, with working executable permissions, kept for 14 days.

- Upload each platform's GoReleaser tar.gz as its own artifact, named so it is obvious from the Actions UI alone (OS, architecture, PR number, short SHA), with `retention-days: 14`.
- Avoid a zip-in-zip download if the pinned upload action supports single-file, unarchived uploads (see Background). Either way, the executable bit must survive to the tester's disk.
- Capture each artifact's URL from the upload action's outputs and expose them as job outputs for the comment job, so the comment links straight to each artifact rather than to the run page.

### Sticky PR comment

**Objective**: One comment per PR that always describes the newest commit's build.

- Identify the comment by a hidden HTML marker in its body. Find it among the PR's comments, edit it if found, and create it otherwise. Use the runner's preinstalled `gh` (`gh api`) or a pinned first-party action. Don't add a third-party sticky-comment action: the logic is a few lines, and each new third-party action is another supply-chain dependency to review.
- **Success content:** the head short SHA with a link to the commit, the build time (UTC), the workflow run link, and the version string the binaries report. Then:
  - a download table with one row per platform: OS, architecture, who it's for (for example "Mac with Apple silicon (M1 or later)", "Intel Mac", "Linux x86-64", "Linux ARM64"), and the artifact link;
  - how to choose: Apple menu → About This Mac, or `uname -m` (`arm64`/`aarch64` vs `x86_64`);
  - macOS steps: download (GitHub login required), unpack, clear quarantine with `xattr -d com.apple.quarantine`, run `./sandbar version` to confirm the `pr-…` version;
  - Linux steps: download, unpack, check the executable bit, run `./sandbar version`;
  - prerequisites and cautions: Lima must be installed separately to run local VMs (Homebrew installs it with the released formula; the PR binary doesn't); the PR binary reads and writes the same profiles, VM records, secrets and Lima home as an installed sandbar, so it acts on real VMs; it pins the published base image, so base-image role changes aren't included; and artifacts expire after 14 days.
- **Failure content:** replace the table with a clear statement that the newest commit (SHA) has no binaries, link to the failed run, and drop the earlier links, since they belong to an older commit and would look current.
- Run the comment job with an "always, but only for same-repo PRs" condition, so a failed build still updates it. Write the body from a template file in the repository, so its wording can be reviewed as prose. Follow `docs/contributing/writing-guide.md`, since the comment is text users read.

### Branch protection (manual)

**Objective**: Make the build a required check once it has reported on at least one PR.

Adding the check to the `main` ruleset or branch protection is a repository-settings change a maintainer makes by hand. The plan records the exact check name and the order: merge the workflow first, confirm it reports on a PR and on a merge-group run, then mark it required. No automation changes repository settings.

## Risk Considerations and Mitigation Strategies

<details>
<summary>Technical Risks</summary>

- **Snapshot config changes the release build**: Adding a `snapshot` section to `.goreleaser.yaml` might alter tag-driven releases.
    - **Mitigation**: Touch only the `snapshot` section, run `goreleaser check`, and confirm a snapshot build with no PR inputs behaves sensibly. The release path doesn't read `snapshot`, but verify by checking that the release job's `ldflags`, `archives` and `brews` are unchanged in the diff.
- **Lost executable bit or double archiving**: Zip-wrapped artifacts can strip modes or confuse testers.
    - **Mitigation**: Ship GoReleaser's tar.gz, prefer unarchived single-file upload if supported, and have the comment's steps match the actual download format, checked by downloading an artifact during validation.
- **Fork PRs or merge queue blocked**: A required check that skips itself without reporting blocks merges.
    - **Mitigation**: The build job always runs and reports. Only upload and comment steps are conditional. Validate on a merge-group run before marking the check required.
- **Out-of-order comment updates**: An older run finishing after a newer one could overwrite the comment with stale links.
    - **Mitigation**: PR runs cancel superseded runs. The comment job also compares the run's head SHA with the PR's current head and skips the edit when they differ.
- **Release-check misreads `pr-…` versions**: The header might show *Update available!* for a PR build.
    - **Mitigation**: Confirm `internal/releasecheck` treats `pr-482-1a2b3c4` as non-semver, and add a test case if it isn't already covered.
</details>

<details>
<summary>Security Risks</summary>

- **Write token exposed to PR code**: Granting `pull-requests: write` to a job that runs PR code would let a malicious branch post or edit comments.
    - **Mitigation**: The build job is `contents: read`. The comment job runs only for same-repo PRs, checks out nothing from the PR (or only the trusted template from the base branch), and consumes only the build job's outputs. Don't use `pull_request_target`.
- **Untrusted text in the comment**: PR titles or branch names in the comment body could inject markup.
    - **Mitigation**: The comment uses only the PR number, SHAs, run URLs, artifact URLs and timestamps, never the PR title, branch name or author text.
- **Unsigned binaries normalised**: Telling testers to clear quarantine teaches a habit.
    - **Mitigation**: The comment says the binaries are unsigned CI builds of this PR, and links to the run, so testers can see where they came from.
</details>

<details>
<summary>Implementation Risks</summary>

- **Writing quality of the comment**: The comment is user-facing prose, and the project has a writing guide.
    - **Mitigation**: Write the template after reading `docs/contributing/writing-guide.md`, and review it with that guide's checklist.
- **CI minutes**: Every push runs four cross-compiles.
    - **Mitigation**: Cross-compiling pure Go with CGO disabled on one runner takes a few minutes. Cache Go modules through `setup-go`. The repository is public, so standard runners cost nothing.
</details>

## Success Criteria

### Primary Success Criteria

1. Every same-repo PR push produces four downloadable artifacts (darwin/amd64, darwin/arm64, linux/amd64, linux/arm64), each a working `sandbar` whose `sandbar version` prints `pr-<N>-<shortsha>` for that push's head commit, kept for 14 days.
2. Each same-repo PR has exactly one bot comment from this workflow. It is created on the first build and edited, not duplicated, on later pushes. It always reflects the newest commit, and after a failed build it states that the newest commit has no binaries.
3. The comment includes the per-platform download table, the choose-your-build guidance, macOS and Linux steps (including quarantine removal), the Lima prerequisite, and the shared-state and base-image cautions.
4. The build check reports on fork PRs and `merge_group` runs without uploading or commenting, and fails when any target fails to build.
5. The tag-driven release build (`release-please.yml` + `.goreleaser.yaml`) produces the same archives, version stamping and Homebrew formula as before.
6. AGENTS.md's CI section and the contributor docs describe the workflow, its gating, the required-check name and the manual branch-protection step, and `mkdocs build --strict` passes.

## Self Validation

Pushing a branch, opening a PR and changing repository settings are outward-facing actions. Confirm each with the user before doing it.

1. Run `actionlint` on `.github/workflows/pr-binaries.yml` (for example `go run github.com/rhysd/actionlint/cmd/actionlint@latest`; call out the tool before using it) and fix every finding.
2. Run `goreleaser check`, then a local snapshot build with the same version inputs CI passes (for example PR number `999` and the current short SHA). Confirm `dist/` holds four tar.gz archives. Extract the linux/amd64 one and run `./sandbar version`, expecting `pr-999-<sha>`. Run `file` on the other three binaries to confirm their OS and architecture. Confirm each archive contains `sand` as a symlink to `sandbar`.
3. Run `git diff .goreleaser.yaml` and confirm only a `snapshot` section was added.
4. Run `go test ./internal/releasecheck/...` and confirm a `pr-…` version is covered as "not newer".
5. With approval, push a branch and open a draft PR. With `gh run watch`, wait for the build. Then use `gh api repos/{owner}/{repo}/issues/{n}/comments` to confirm exactly one comment carries the hidden marker and lists four artifact links for the head SHA.
6. Download one artifact with `gh run download` into a fresh scratch directory and confirm the archive extracts to an executable `sandbar` that reports the expected version.
7. Push a second commit and confirm, with the same `gh api` query, that the comment count is still one and the SHA and links changed. Push a commit that breaks compilation for one platform only (for example a darwin-only build-tagged file with a syntax error), confirm the check fails and the comment shows the failure state with no links, then revert it.
8. Dispatch or observe a `merge_group` run (or inspect the job conditions if the queue can't be used safely) and confirm the build job runs while upload and comment steps are skipped.
9. Run `uvx --with-requirements docs/requirements.txt mkdocs build --strict`.

## Documentation

This plan updates documentation (the POST_PLAN check: yes, both the docs and AGENTS.md):

- **AGENTS.md**, CI section: a paragraph on `.github/workflows/pr-binaries.yml`, like the one for `docs.yml`. It covers the triggers (`pull_request` and `merge_group`, no paths filter, because it's a required check); that only same-repo PRs upload artifacts and get the comment; that the comment job alone holds `pull-requests: write` and never runs PR code; the `snapshot` section in `.goreleaser.yaml` and the `pr-<N>-<sha>` version; and 14-day retention.
- **Contributor docs**: a short section, "Test a pull request's build", in `docs/contributing/development.md` (under or beside "CI"). It explains where the comment and artifacts are, who gets them (same-repo PRs), and the required-check name. `docs/contributing/releases.md` gets a short note on the manual branch-protection step, next to its existing one-time prerequisites. Read `docs/contributing/writing-guide.md` first.
- The PR comment template itself is user-facing prose under the same writing guide.

## Resource Requirements

### Development Skills

GitHub Actions (job conditions, permissions, outputs, concurrency, `merge_group`), GoReleaser v2 configuration (snapshot mode and version templates), `gh api` for issue comments, and technical writing to the project's writing guide.

### Technical Infrastructure

- Existing pinned actions: `actions/checkout`, `actions/setup-go`, `goreleaser/goreleaser-action`. Add `actions/upload-artifact` at the pin `test.yml` already uses (`cf430e0…` # v7.0.2); v7 supports `archive: false` for single-file, unzipped uploads.
- The runner's preinstalled `gh` CLI for the comment.
- Locally, for validation: GoReleaser (snapshot builds), `actionlint`, `uv`/`uvx` for the docs build.

### Manual Steps

A maintainer adds the build job's check to the `main` branch protection or ruleset as a required check, after it has reported on a PR and a merge-group run.

## Notes

- Out of scope: code signing or notarization, Windows builds, public no-login download links (including third-party mirrors of Actions artifacts), fork-PR artifacts or comments, GitHub's pin feature, and cleaning up comments when a PR closes.
- No Go code changes are expected, other than possibly a `releasecheck` test case. If that test shows a `pr-…` version is misread as newer or older, fixing the comparison is in scope, because otherwise the board would mislead testers.

## Execution Blueprint

**Validation Gates:**
- Reference: `/config/hooks/POST_PHASE.md`

### Dependency Diagram

```mermaid
graph TD
    001[Task 001: Snapshot version stamp] --> 002[Task 002: PR binaries build workflow]
    002 --> 003[Task 003: Sticky PR comment]
    002 --> 004[Task 004: Document PR binaries]
    003 --> 004
```

### ✅ Phase 1: Build configuration
**Parallel Tasks:**
- ✔️ Task 001: Stamp PR snapshot builds with a `pr-<N>-<sha>` version

### ✅ Phase 2: Build workflow
**Parallel Tasks:**
- ✔️ Task 002: Add the PR binaries build workflow (depends on: 001)

### ✅ Phase 3: Sticky comment
**Parallel Tasks:**
- ✔️ Task 003: Add the sticky PR comment job and its templates (depends on: 002)

### ✅ Phase 4: Documentation
**Parallel Tasks:**
- ✔️ Task 004: Document the PR binaries workflow (depends on: 002, 003)

### Post-phase Actions

### Execution Summary
- Total Phases: 4
- Total Tasks: 4
