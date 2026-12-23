---
id: 3
group: "ci-workflow"
dependencies: [2]
status: "completed"
created: 2026-12-21
skills:
  - github-actions
  - technical-writing
complexity_score: 5
---
# Add the sticky PR comment job and its templates

## Objective
Add a **comment** job to `.github/workflows/pr-binaries.yml` that keeps exactly one bot comment per same-repo PR up to date. On success it shows a download table and per-platform install steps. On build failure it states that the newest commit has no binaries. Write the comment text as reviewable Markdown templates in the repository.

## Skills Required
GitHub Actions (job conditions, least-privilege permissions, `gh api`) and user-facing technical writing to `docs/contributing/writing-guide.md`.

## Acceptance Criteria
- [ ] Two templates exist: `.github/pr-binaries/comment-success.md` and `.github/pr-binaries/comment-failure.md`. Each begins with the marker line `<!-- sandbar-pr-binaries -->`.
- [ ] The success template contains: the version (`pr-<N>-<sha>`), the head commit (short SHA linked to the commit), the build time (UTC) and a link to the run; a table with one row per platform (OS, architecture, who it's for, download link); how to choose a build (Apple menu → About This Mac; `uname -m` → `arm64`/`aarch64` vs `x86_64`); macOS steps, including clearing the Gatekeeper quarantine attribute; Linux steps; and cautions about the Lima prerequisite, shared state with an installed sandbar, the published base image not including base-role changes, unsigned CI builds, a GitHub login being needed to download, and 14-day expiry.
- [ ] The failure template names the commit and links the failed run. It says there are no binaries for that commit, and contains no download links.
- [ ] The comment job: `needs: build`; condition `always()`, a same-repo PR event, and `needs.build.result` being `success` or `failure` (skips on `cancelled`/`skipped`); `permissions: pull-requests: write` plus `contents: read`; runs on `ubuntu-26.04`.
- [ ] The job checks out only the templates from the **base** commit (`github.event.pull_request.base.sha`, sparse checkout of `.github/pr-binaries`, `persist-credentials: false`). It never checks out or runs PR code.
- [ ] It skips the update when the PR's current head SHA (`gh pr view` / `gh api .../pulls/N` `head.sha`) differs from `needs.build.outputs.head_sha`.
- [ ] It finds an existing comment whose body starts with the marker **and** whose author is `github-actions[bot]`, PATCHes it if found, and creates one otherwise. It never creates a second comment.
- [ ] The rendered body contains only values from build outputs and the run context (numbers, SHAs, URLs, timestamps). It never contains the PR title, branch name or other author-controlled text.
- [ ] `actionlint .github/workflows/pr-binaries.yml` reports no findings.
- [ ] A local dry-run renders both templates with sample values, and the output (saved to the scratchpad) has every placeholder replaced.

Use your internal Todo tool to track these and keep on track.

## Technical Requirements
- Build outputs from task 2: `version`, `head_sha`, `built_at`, `url_darwin_arm64`, `url_darwin_amd64`, `url_linux_amd64`, `url_linux_arm64`.
- Rendering: substitute `{{PLACEHOLDER}}` tokens with a short `python3 -I` script reading values from environment variables (sed is fragile with URLs). Keep it inline in the workflow or in `.github/pr-binaries/render.py`; prefer whichever is shorter and clearer.
- Comments API: `GET /repos/{owner}/{repo}/issues/{n}/comments` (use `--paginate`), `PATCH /repos/{owner}/{repo}/issues/comments/{id}`, `POST /repos/{owner}/{repo}/issues/{n}/comments`, all with `GH_TOKEN: ${{ github.token }}` and `GH_REPO`.

## Input Dependencies
Task 2: the `build` job and its outputs in `.github/workflows/pr-binaries.yml`.

## Output Artifacts
- The `comment` job in `.github/workflows/pr-binaries.yml`.
- `.github/pr-binaries/comment-success.md`, `.github/pr-binaries/comment-failure.md` (and `render.py` if used).

## Implementation Notes
<details>

**No unit tests.** The logic is a few lines of CI glue verified by actionlint, a local render dry-run, and a real PR run in the orchestrator's self-validation. Test philosophy: write a few tests, mostly integration. Don't test third-party or framework behaviour or static configuration.

**Read first:** `docs/contributing/writing-guide.md` (all of it). The templates are user-facing prose and must follow its voice and word list. Note that end users, not only developers, read this comment.

**Placeholders** (suggested): `{{VERSION}}`, `{{SHA}}`, `{{SHORT_SHA}}`, `{{COMMIT_URL}}`, `{{RUN_URL}}`, `{{BUILT_AT}}`, `{{URL_DARWIN_ARM64}}`, `{{URL_DARWIN_AMD64}}`, `{{URL_LINUX_AMD64}}`, `{{URL_LINUX_ARM64}}`. Commit URL: `${{ github.server_url }}/${{ github.repository }}/commit/<sha>`. Run URL: `${{ github.server_url }}/${{ github.repository }}/actions/runs/${{ github.run_id }}`. The renderer should fail (exit non-zero) if any `{{…}}` token remains after substitution.

**Who each build is for:**
- darwin / arm64: Mac with Apple silicon (M1 or later)
- darwin / amd64: Mac with an Intel processor
- linux / amd64: Linux on x86-64 (Intel or AMD)
- linux / arm64: Linux on ARM64

**macOS steps** (adjust wording to the writing guide). Download the archive from the table; the browser saves `sandbar_<version>_darwin_<arch>.tar.gz`. Then in Terminal:

```
mkdir sandbar-{{VERSION}}
tar -xzf ~/Downloads/sandbar_{{VERSION}}_darwin_arm64.tar.gz -C sandbar-{{VERSION}}
xattr -dr com.apple.quarantine sandbar-{{VERSION}}
./sandbar-{{VERSION}}/sandbar version
```

Explain in one sentence why: the build is unsigned, and macOS blocks unsigned programs downloaded from a browser until the quarantine flag is removed. Show the arm64 file name and tell Intel users to use the amd64 one, or give both lines. `xattr -dr` may print "No such xattr" for files without the flag; say that this is harmless.

**Linux steps:** the same, minus `xattr`. `tar` keeps the executable bit, so no `chmod` is needed. Say "if `./sandbar` reports permission denied, run `chmod +x`" in case a tool stripped it.

**Cautions** (short bullets):
- Run it from that folder as `./sandbar…`; don't replace your installed sandbar.
- It uses the same profiles, VM records, secrets and Lima VMs as an installed sandbar, so its actions affect your real VMs.
- Running VMs on this machine needs Lima (`brew install lima` on macOS; on Linux, Lima plus `/dev/kvm` access). Link to the docs' installation page: `https://lullabot.github.io/sandbar/latest/getting-started/installation/` (confirm this URL from `mkdocs.yml`'s `site_url`, adjusting if different).
- It uses the published base image, so changes to the base image's Ansible roles aren't included. Per-VM (finalize) changes are.
- Downloading needs a GitHub login, and the files expire 14 days after the build. Push or re-run the workflow for a fresh build.

**Job sketch:**

```yaml
comment:
  needs: build
  if: >-
    always() &&
    github.event_name == 'pull_request' &&
    github.event.pull_request.head.repo.full_name == github.repository &&
    (needs.build.result == 'success' || needs.build.result == 'failure')
  runs-on: ubuntu-26.04
  permissions:
    contents: read
    pull-requests: write
  steps:
    - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
      with:
        ref: ${{ github.event.pull_request.base.sha }}
        sparse-checkout: .github/pr-binaries
        persist-credentials: false
    - name: Render and post
      env: { GH_TOKEN: ${{ github.token }}, GH_REPO: ${{ github.repository }}, PR: ..., RESULT: ${{ needs.build.result }}, ... }
      run: |
        current=$(gh api "repos/$GH_REPO/pulls/$PR" --jq .head.sha)
        [ "$current" = "$HEAD_SHA" ] || { echo "PR moved on to $current; a newer run will update the comment."; exit 0; }
        # render success or failure template to body.md
        id=$(gh api --paginate "repos/$GH_REPO/issues/$PR/comments" \
          --jq '.[] | select(.user.login == "github-actions[bot]" and (.body | startswith("<!-- sandbar-pr-binaries -->"))) | .id' | head -n1)
        if [ -n "$id" ]; then gh api -X PATCH "repos/$GH_REPO/issues/comments/$id" -F body=@body.md
        else gh api -X POST "repos/$GH_REPO/issues/$PR/comments" -F body=@body.md; fi
```

Bootstrap caveat: the job checks out templates from the **base** commit, so on the very PR that introduces this workflow the templates don't exist on `main` yet. Handle that: if the base checkout lacks the templates, fall back to checking them out from the head SHA **only when** the PR is same-repo (already guaranteed by the job condition). Add a comment explaining why. Alternatively, accept that the first PR's comment job fails and say so in the report. Prefer the fallback, which is what lets the orchestrator validate on the introducing PR.

When `needs.build.result == 'failure'`, the URL outputs are empty; use the failure template. `HEAD_SHA` must come from `needs.build.outputs.head_sha`. If the build failed before its meta step set outputs, fall back to `github.event.pull_request.head.sha`.

**Dry-run:** render both templates locally with sample env values into `/tmp/claude-1000/s/679045962124/scratchpad/` and read them back to check the Markdown table and the absence of leftover placeholders.

**Commit hygiene:** don't commit. The orchestrator commits per phase.
</details>
