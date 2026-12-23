---
id: 4
group: "documentation"
dependencies: [1]
status: "completed"
created: 2026-12-22
skills:
  - technical-writing
complexity_score: 3
---
# Document VS Code in the browser

## Objective
Update the user documentation and `AGENTS.md` for the `c` key and `sandbar code`.

## Skills Required
`technical-writing`

## Acceptance Criteria
- [x] `uvx --with-requirements docs/requirements.txt mkdocs build --strict` passes (build to a scratch directory)
- [x] Every item in the plan's Documentation section is covered

Use your internal Todo tool to track these and keep on track.

## Technical Requirements
Read `docs/contributing/writing-guide.md` first and apply its review checklist.

## Input Dependencies
Task 1's code, for exact paths and behaviour. The user-facing behaviour of tasks 2 and 3 is in the plan.

## Output Artifacts
Updated pages under `docs/` and an updated `AGENTS.md`.

## Implementation Notes
<details>
<summary>Detailed guidance</summary>

- Check facts against `internal/webeditor` rather than the plan when they differ.
- Say what is known: the token cookie clash was reproduced, and only Chromium has been tested. Do not claim Safari or Firefox support.
- `AGENTS.md`: a package entry for `webeditor`, plus the CLI/TUI parity list. Give the reason for each rule (token, `*.localhost`, process group stop, stdin EOF, install path outside the home). No plan references.
- Do not edit `CHANGELOG.md`; release-please owns it. Do not touch Go code.
</details>
