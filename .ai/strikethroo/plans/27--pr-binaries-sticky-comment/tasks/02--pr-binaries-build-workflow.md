---
id: 2
group: "ci-workflow"
dependencies: [1]
status: "completed"
created: 2026-12-21
skills:
  - github-actions
  - goreleaser
complexity_score: 5
---
# Add the PR binaries build workflow

## Objective
Create `.github/workflows/pr-binaries.yml` with a **build** job that can be a required check. It cross-compiles all four targets through a GoReleaser snapshot on every `pull_request` (forks included) and `merge_group`. On same-repo PRs only, it uploads each platform's tar.gz as its own unzipped artifact, kept for 14 days, and exposes the artifact URLs, the version, the head SHA and the build time as job outputs for the comment job (task 3).

## Skills Required
GitHub Actions (triggers, job conditions, permissions, outputs, concurrency) and GoReleaser snapshot builds.

## Acceptance Criteria
- [ ] The workflow triggers on `pull_request` and `merge_group` only, with no `paths`/`paths-ignore` filter.
- [ ] Workflow-level `permissions: contents: read`; the build job holds no write permission.
- [ ] Concurrency: `group: ${{ github.workflow }}-${{ github.ref }}`, `cancel-in-progress: ${{ github.event_name == 'pull_request' }}` (same as `test.yml`).
- [ ] The build job has a stable, explicit `name:` (use `build`), so the check shows as `PR binaries / build` when the workflow `name:` is `PR binaries`.
- [ ] The job runs GoReleaser through the same pinned `goreleaser/goreleaser-action` SHA and `version: '~> v2'` as `release-please.yml`, with `args: release --snapshot --clean`, after `actions/setup-go` with `go-version-file: go.mod`.
- [ ] `SANDBAR_SNAPSHOT_VERSION` is `pr-<number>-<7-char head sha>` on PR runs and `mq-<7-char sha>` on merge-group runs.
- [ ] Four `actions/upload-artifact` steps (pinned to `cf430e030ddbb5b0abf93d22962f4752f3646cd9 # v7.0.2`, the pin `test.yml` already uses) with `archive: false`, `retention-days: 14` and `if-no-files-found: error`, each gated on the same-repo PR condition.
- [ ] The job outputs `version`, `head_sha`, `built_at` (UTC, ISO 8601) and one artifact URL per platform (`url_darwin_arm64`, `url_darwin_amd64`, `url_linux_amd64`, `url_linux_arm64`).
- [ ] Every action is pinned by full commit SHA with a version comment, and every runner is `ubuntu-26.04`.
- [ ] `actionlint .github/workflows/pr-binaries.yml` reports no findings.
- [ ] A header comment explains the workflow in the style of `release-please.yml`/`test.yml`: why it is a required check (and therefore triggers on `merge_group` with no paths filter), why only same-repo PRs upload, and why the build job never holds a write token.

Use your internal Todo tool to track these and keep on track.

## Technical Requirements
- Same-repo condition: `github.event_name == 'pull_request' && github.event.pull_request.head.repo.full_name == github.repository`.
- Checkout: on PRs, check out `github.event.pull_request.head.sha`, so the binary's version label and VCS info match the commit shown on the PR page. On merge groups, use the default ref. Use `fetch-depth: 0` (GoReleaser reads git tags and history) and `persist-credentials: false`.
- The archive name comes from GoReleaser's default template: `sandbar_<version>_<os>_<arch>.tar.gz`. With `archive: false`, the artifact name is the file name.

## Input Dependencies
Task 1: the `snapshot.version_template` in `.goreleaser.yaml` that reads `SANDBAR_SNAPSHOT_VERSION`.

## Output Artifacts
`.github/workflows/pr-binaries.yml` with a `build` job whose outputs task 3's comment job consumes. Output names exactly as listed in the acceptance criteria.

## Implementation Notes
<details>

**No tests.** This is CI configuration; it is verified by `actionlint` and later by a real PR run (the orchestrator's self-validation), not by unit tests.

**Read first:** `.github/workflows/release-please.yml` (GoReleaser step and pins), `.github/workflows/test.yml` (top-of-file comments, concurrency, `merge_group` notes, upload-artifact pin at around line 114), and AGENTS.md's CI section.

**Version and labels step** (before GoReleaser), for example `id: meta`:

```bash
if [ "$EVENT" = pull_request ]; then
  sha="$PR_HEAD_SHA"; version="pr-${PR_NUMBER}-${sha:0:7}"
else
  sha="$GITHUB_SHA"; version="mq-${sha:0:7}"
fi
{
  echo "version=$version"
  echo "head_sha=$sha"
  echo "built_at=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
} >> "$GITHUB_OUTPUT"
```

Pass `github.event_name`, `github.event.pull_request.head.sha` and `github.event.pull_request.number` in through `env:`, never by `${{ }}` interpolation inside `run:` (script-injection hygiene, and actionlint flags it).

**GoReleaser step:**

```yaml
- uses: goreleaser/goreleaser-action@a4f02ab5355a589de60d917a659ce617ed19b3de # v7.3.0
  with:
    version: '~> v2'
    args: release --snapshot --clean
  env:
    SANDBAR_SNAPSHOT_VERSION: ${{ steps.meta.outputs.version }}
```

No `GITHUB_TOKEN` and no tap token: snapshot mode publishes nothing. If GoReleaser in snapshot mode still demands a token, pass `GITHUB_TOKEN: ${{ github.token }}` (read-only here) and say so in a comment.

**Uploads**, one step per platform, for example:

```yaml
- name: Upload darwin/arm64
  id: up_darwin_arm64
  if: env.SAME_REPO_PR == 'true'
  uses: actions/upload-artifact@cf430e030ddbb5b0abf93d22962f4752f3646cd9 # v7.0.2
  with:
    path: dist/sandbar_${{ steps.meta.outputs.version }}_darwin_arm64.tar.gz
    archive: false
    retention-days: 14
    if-no-files-found: error
```

Set `SAME_REPO_PR` once as a job-level `env:` from the condition expression, or repeat the expression in each `if:`. Either is fine; pick the clearer one. `archive: false` uploads the single file unzipped, so the tar.gz keeps the executable bit and testers don't get a zip-in-zip. The upload action's `artifact-url` output feeds the job outputs:

```yaml
outputs:
  version: ${{ steps.meta.outputs.version }}
  head_sha: ${{ steps.meta.outputs.head_sha }}
  built_at: ${{ steps.meta.outputs.built_at }}
  url_darwin_arm64: ${{ steps.up_darwin_arm64.outputs.artifact-url }}
  ...
```

Confirm the amd64 archive name has no `v1` suffix (GoReleaser's default template omits the `Amd64` suffix when it is `v1`) by checking a local snapshot's `dist/`. If it differs, match the paths to what GoReleaser actually writes.

**The job must fail if any target fails.** GoReleaser exits non-zero if any build fails, so no extra step is needed.

**actionlint:** not installed. Run `go run github.com/rhysd/actionlint/cmd/actionlint@latest .github/workflows/pr-binaries.yml` (a new tool fetch: mention it in your report), and also lint `test.yml` to see the baseline noise.

**Do not** add the comment job; task 3 does that. Leave a clear spot for it.

**Commit hygiene:** don't commit. The orchestrator commits per phase.
</details>
