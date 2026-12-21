---
id: 1
group: "build-config"
dependencies: []
status: "completed"
created: 2026-12-21
skills:
  - goreleaser
  - go-testing
complexity_score: 3
---
# Stamp PR snapshot builds with a `pr-<N>-<sha>` version

## Objective
Let a GoReleaser snapshot build take its version from the workflow, so a PR binary's `sandbar version` prints `pr-<N>-<shortsha>`. Prove that sandbar's release check never treats such a version as out of date. The tag-driven release build must not change.

## Skills Required
GoReleaser v2 configuration (snapshot version templates) and a table-driven Go test addition.

## Acceptance Criteria
- [x] `.goreleaser.yaml` gains only a `snapshot:` section. `git diff .goreleaser.yaml` shows no change to `builds`, `archives`, `release` or `brews`.
- [x] With `SANDBAR_SNAPSHOT_VERSION=pr-999-abc1234` set, a local snapshot build writes `dist/sandbar_pr-999-abc1234_linux_amd64.tar.gz` (plus the other three platforms). Its extracted `./sandbar version` prints `pr-999-abc1234`.
- [x] With the variable unset, a snapshot build still succeeds, using GoReleaser's usual `<version>-SNAPSHOT-<shortcommit>` form.
- [x] `goreleaser check` exits 0 (deprecation warnings for the existing `brews` block are expected and acceptable).
- [x] `internal/releasecheck/releasecheck_test.go`'s `TestStableVersionsAndReleaseLinks` table includes `{"pr-482-1a2b3c4", "v1.0.0", false}`. `go test ./internal/releasecheck/...` passes.
- [x] `gofmt -l .` prints nothing and `go vet ./internal/releasecheck/...` passes.

Use your internal Todo tool to track these and keep on track.

## Technical Requirements
- GoReleaser `~> v2` (the same constraint `release-please.yml` uses). The latest release at plan time was v2.20.6.
- Use the environment variable name `SANDBAR_SNAPSHOT_VERSION`. Task 2's workflow sets it.
- The existing ldflag `-X main.version={{.Version}}` already carries the snapshot version into the binary. Don't change it.

## Input Dependencies
None.

## Output Artifacts
- `.goreleaser.yaml` with a `snapshot.version_template` that reads `SANDBAR_SNAPSHOT_VERSION`.
- One added test case in `internal/releasecheck/releasecheck_test.go`.

## Implementation Notes
<details>

**Test philosophy (copy into any test work):** write a few tests, mostly integration. Test custom logic, critical paths, edge cases and integration points. Do not test third-party libraries, trivial getters/setters or static configuration. Here the only meaningful test is the release-check case, because a mis-read `pr-…` version would make the board show "Update available!" to a tester. The GoReleaser config is static configuration and gets no Go test; it is verified by building.

**1. Snapshot section.** Add after `builds`/`archives` (anywhere top-level is fine):

```yaml
# PR builds (.github/workflows/pr-binaries.yml) run GoReleaser in snapshot
# mode and pass the version to stamp, pr-<number>-<short sha>, so a tester's
# `sandbar version` names the pull request. A tag-driven release never reads
# this section.
snapshot:
  version_template: >-
    {{ if index .Env "SANDBAR_SNAPSHOT_VERSION" }}{{ .Env.SANDBAR_SNAPSHOT_VERSION }}{{ else }}{{ incpatch .Version }}-SNAPSHOT-{{ .ShortCommit }}{{ end }}
```

`index .Env "X"` returns an empty string for a missing key, whereas `.Env.X` fails the template when the variable is unset. Confirm GoReleaser accepts this. If it doesn't, use its documented `envOrDefault` template function instead, for example `{{ envOrDefault "SANDBAR_SNAPSHOT_VERSION" "" }}`. Check the default fallback by building with the variable unset. Note that the YAML `>-` folded scalar must stay on one line, or use a plain quoted string.

**2. Getting GoReleaser locally.** It is not installed in this VM. Either `go install github.com/goreleaser/goreleaser/v2@v2.20.6` (puts it in `$(go env GOPATH)/bin`) or download the release tarball from GitHub into a scratch directory. Say which one you used in your report. Then:

```
goreleaser check
SANDBAR_SNAPSHOT_VERSION=pr-999-abc1234 goreleaser release --snapshot --clean
ls dist/*.tar.gz
mkdir -p /tmp/claude-1000/s/679045962124/scratchpad/snap && tar -xzf dist/sandbar_pr-999-abc1234_linux_amd64.tar.gz -C /tmp/claude-1000/s/679045962124/scratchpad/snap
/tmp/claude-1000/s/679045962124/scratchpad/snap/sandbar version     # expect pr-999-abc1234
ls -l /tmp/claude-1000/s/679045962124/scratchpad/snap/sand          # expect a symlink to sandbar
goreleaser release --snapshot --clean   # variable unset: must still succeed
```

The snapshot build needs no `GITHUB_TOKEN`. Snapshot mode skips the release and `brews` publishers. If GoReleaser complains about a dirty tree, that is expected in snapshot mode only as a warning; snapshot skips validation.

`dist/` is not tracked; check `.gitignore` and add `dist/` there **only if** `git status` shows it as untracked after the build. Otherwise leave `.gitignore` alone. Delete `dist/` when done.

**3. Release-check test.** In `TestStableVersionsAndReleaseLinks`, add the row `{"pr-482-1a2b3c4", "v1.0.0", false},` next to the `"a1b2c3d"` row. Run `go test ./internal/releasecheck/...`. If the case fails, that is a real bug: fix `parseStable` in `internal/releasecheck/version.go` so a non-semver version is never "older". It is expected to pass already.

**Commit hygiene:** don't commit. The orchestrator commits per phase.
</details>
