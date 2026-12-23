# Releases

How `sandbar` releases are cut and published.

## The pipeline

Releases run through `.github/workflows/release-please.yml` in two chained
jobs, `release-please` then `goreleaser`:

1. **release-please** watches every push to `main` and maintains a
   standing release PR that collects the changelog from
   [Conventional Commit](https://www.conventionalcommits.org) messages.
   Its configuration (`release-please-config.json`) sets `release-type:
   go`, `bump-minor-pre-major: true`, and — the part that matters for the
   next step — `draft: true` and `force-tag-creation: true`. Merging the
   release PR creates the `vX.Y.Z` tag and a **draft** GitHub Release
   rather than a published one.
2. **GoReleaser** (`.goreleaser.yaml`) then adopts that draft
   (`use_existing_draft: true`), cross-compiles `sandbar` for
   darwin+linux × amd64+arm64 with `CGO_ENABLED=0`, uploads the archives
   into the draft, publishes it, and pushes an updated formula to the
   `lullabot/homebrew-sandbar` tap.

Both steps live in one workflow, chained with `needs`, for a specific
reason: this repository has GitHub's immutable-releases setting turned on,
which freezes a release the instant it is *published* — no further assets
can ever be attached. release-please therefore leaves its release as a
draft, and GoReleaser is the one that publishes it, only after every
archive has been uploaded. A separate tag-triggered workflow would race the
draft's creation and risk a GoReleaser run that finds no draft to adopt,
which creates and publishes a release of its own and burns that version
number permanently.

## Release CI

The full Test workflow runs on every pull request, including release-please's
release PRs, and again on each PR's merge queue candidate. The release PR tests
provide a fresh check of upstream dependencies after the feature PR has merged.
New PR commits cancel outdated test runs.

1. Feature PR checks pass, then the merge queue tests the PR on top of `main` and merges it.
2. release-please immediately creates or updates the release PR.
3. Release PR checks pass, then the merge queue tests and merges the release PR.
4. release-please creates the draft release, then GoReleaser builds and publishes it.

Main pushes do not repeat the Test workflow: the merge queue has already tested
the exact commit that lands. Keep the PR checks required on `main` and merge
changes through the merge queue. Publishing relies on those
pre-merge checks; it does not run another test suite after the release PR merges.
Maintainers can run Test manually from the Actions tab when needed; manual runs
are not cancelled by later runs.

## The Homebrew tap

GoReleaser's `brews:` publisher (not `homebrew_casks:`) pushes to
`lullabot/homebrew-sandbar`. A cask is deliberately not used: casks are
macOS-only, and `sandbar` needs to `brew install` on both macOS and Linux, so
a formula is the only cross-platform option.

## Docs releases

A release tag also triggers the docs publishing workflow, which builds and
publishes that version of this site with `mike` and moves the `latest`
alias to point at it. See the docs workflow itself for the exact trigger
and versioning behaviour.

## The one manual step

GitHub Pages must be pointed at the `gh-pages` branch once, by a repository
admin: **Settings → Pages → Build and deployment → Deploy from a branch →
`gh-pages` / `(root)`**. The docs workflow creates the `gh-pages` branch on
its first run, but the site returns a 404 until this setting is switched —
automation cannot flip it, since it requires repository admin access. This
is the one thing every future maintainer needs to know to unblock a fresh
fork or a repository transfer.

## One-time human prerequisites

Before the *first* release can run, a repository admin has to do a few
things by hand — none of this is created by CI:

1. Create the `lullabot/homebrew-sandbar` repository. It has to exist before
   GoReleaser's first `brews:` push.
2. Create a dedicated org GitHub App with `Contents: write`, installed only
   on `lullabot/homebrew-sandbar`, and set its App ID as the
   `HOMEBREW_TAP_APP_ID` repository variable and its private key as the
   `HOMEBREW_TAP_APP_PRIVATE_KEY` secret on **this** repo. GoReleaser mints a
   short-lived, tap-scoped token from that App at release time — no
   long-lived PAT sits in the repo's secrets.
3. Install the org release-please App on this repo (`contents: write`,
   `pull-requests: write`) and set its `RELEASE_PLEASE_APP_ID` variable and
   `RELEASE_PLEASE_PRIVATE_KEY` secret. release-please authenticates as this
   App — not the default `GITHUB_TOKEN` — specifically so the release PR it
   opens is able to trigger the test workflow; events authored with
   `GITHUB_TOKEN` don't trigger other workflows.

See `.github/workflows/release-please.yml` for exactly where each
credential is consumed.

One more setting doesn't block a release, but a maintainer sets it by hand: mark the `pr-binaries` check as required in the `main` branch protection or ruleset. Do it only after the check has reported on a pull request and on a merge-queue run. A required check that doesn't report on the merge queue makes the queue wait for it, and no PR can merge. See [Test a pull request's build](development.md#test-a-pull-requests-build) for what the check builds.
