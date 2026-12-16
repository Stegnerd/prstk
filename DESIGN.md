# prstk — Design

A framework for breaking one task into a **stack of GitHub PRs**, worked in parallel by AI agents in separate git worktrees, with progress and history visible to a human on a live board.

`prstk` is the Go CLI at the center of it. This document is the full spec: roles, files, rules, commands, board, and the pilot project used to test it.

---

## 1. Roles

| Role | Who | Does | Never does |
|---|---|---|---|
| **Director** | Claude Code lead session, **Opus** | Plans the split, writes PR specs, runs `prstk`, spawns workers, reviews code, posts review comments, records the reviewer's feedback, re-plans | Merges, force-pushes, writes code for PRs, edits `notes.md` or generated blocks |
| **Worker** (max 2 at once) | Claude Code teammate, **Sonnet** (Opus if the PR's spec says `model: opus`) | Implements one PR in its own worktree, writes `notes.md`, commits and pushes its own branch, resolves merge conflicts | Merges, force-pushes, edits `spec.md` / `PLAN.md` / `LOG.md`, renegotiates scope with other workers |
| **`prstk`** | Go CLI | All deterministic mechanics: worktrees, branches, PR creation, retargeting, stack nav, validation, board | Anything requiring judgment (e.g. conflict resolution) |
| **Reviewer** | Human | Reviews PRs, gives feedback to the director in chat, **merges** | — |

Agents run with **Claude Code agent teams** (`CLAUDE_CODE_EXPERIMENTAL_AGENT_TEAMS=1`): the director is the lead, workers are teammates. Messaging is used for coordination; **anything that changes the plan must land in a file.**

The director runs `prstk` directly. There is no "clerk" agent; the CLI's terse output keeps the director's context clean.

---

## 2. Non-negotiable rules

1. **Only the human reviewer merges.** Nothing in the system merges a PR.
2. **No history rewriting.** No rebases, no force-pushes, no squash. The reviewer merges with merge commits.
3. **Formal stacks.** Each PR's GitHub base is its parent's branch (or the initiative base branch if it has no parent). In an epic (see Epics), a root PR of phase N ≥ 2 has the previous phase's anchor PR as its parent.
4. **One parent per PR.** A PR that would need two parents is a planning error; the director must restructure.
5. **Fixes propagate up a stack by merging the parent into the child** (`git merge --no-ff <parent-branch>`), never rebasing.
6. **Single writer per file** (see §4).
7. **Plan state lives outside the repo** and is deleted when the initiative is done (after archiving).

---

## 3. Directory layout

```
~/.pr-plans/
  <owner>-<repo>/
    config.yaml                      # per-repo settings (optional)
    current                          # name of the active initiative (set by init/use)
    epics/                           # only when the repo has an epic (see Epics)
      <slug>/
        EPIC.md  LOG.md              # + HANDOFF.md after `prstk epic handoff --file`, + .lock
    _archive/
      epics/<slug>-2026-12-20/       # a torn-down epic
      2026-11-01-0900-older.md       # legacy single-file archive (pre-dir teardown; left as is)
      2026-11-03-1415-pokemon-api/   # whole initiative dir, moved here at teardown
        PLAN.md  LOG.md  board.html  # final; LOG ends with the teardown entry
        usage.json                   # final token usage (refreshed by teardown's last regenerate)
        prs/<id>-<slug>/spec.md, notes.md, evidence/   # evidence moves with the initiative
    2026-11-03-1415-pokemon-api/     # one initiative
      PLAN.md
      LOG.md
      board.html                     # generated static fallback
      usage.json                     # token usage snapshot, refreshed on every regenerate (§4)
      .prstk.log                     # verbose CLI output
      .lock
      prs/
        01-scaffold/
          spec.md
          notes.md
        02-db-layer/
          spec.md
          notes.md
          evidence/                  # only for a PR with audit evidence (§4)
            evidence.json            # manifest, written by prstk only
            before/  after/          # captures, stored under sanitized names
            script/                  # the capture script, for re-running it
      worktrees/
        01/                          # git worktree for PR 01
        02/
```

- Repo key is `<owner>-<repo>` from the `origin` remote URL, not the folder name.
- Initiative dir name: `YYYY-MM-DD-HHMM-<slug>` (local time), so it sorts chronologically.
- Worktrees live inside the initiative so teardown removes everything together.
- `epics/` has no PLAN.md, so it is never listed or resolved as an initiative. An epic's phases are ordinary initiative directories next to it; EPIC.md lists them.
- At teardown the initiative dir is moved (one `rename`) to `_archive/<initiative>/`, minus `worktrees/`, `.lock` and `.prstk.log`. It stays loadable as an initiative, and each PR's `evidence/` goes with it, so the board still shows the captures. Legacy `_archive/<initiative>.md` files from older versions sit alongside and are never modified.

---

## 4. Files and schemas

### Ownership

| File | Writer(s) | Readers |
|---|---|---|
| `PLAN.md` hand-written sections | Director | All |
| `PLAN.md` generated block | `prstk` | All |
| `LOG.md` | `prstk` (mechanical entries, and the director's decision entries via `prstk log` / `prstk review`) | Reviewer, director |
| `epics/<slug>/EPIC.md` frontmatter and generated block, `LOG.md`, `HANDOFF.md` | `prstk` | All |
| `epics/<slug>/EPIC.md` body | Director | All |
| `prs/*/spec.md` frontmatter | `prstk` (and director at creation via `prstk add`) | All |
| `prs/*/spec.md` body | Director (`### Round N` items inside `## Review: Director` are written by `prstk review`) | Worker, director |
| `prs/*/notes.md` | Assigned worker only | Director, downstream workers |
| `prs/*/evidence/` (`evidence.json`, `before/`, `after/`, `script/`) | `prstk` only, via `prstk evidence` (workers run the command; nobody edits the files by hand) | Board, reviewer, director |
| `usage.json` | `prstk` only (every regenerate) | Board, PR body |

No two writers share a file region. `prstk` touches frontmatter, the `evidence/` directories and marker-delimited generated blocks, and appends `### Round N` items as the last item in `## Review: Director` (via `prstk review`) and entries to the end of `LOG.md`. It never edits anything else in a spec body.

### `PLAN.md`

```markdown
---
initiative: pokemon-api
repo: your-org/sample_proj
base_branch: develop
created: 2026-11-03T14:15:00-05:00
max_workers: 2
repo_path: /Users/you/code/sample_proj
sessions: ["3ec24c9b-cbf2-4a4a-b836-ac3e5af24b2c"]   # director's Claude Code session ids (prstk writes these)
---

# Pokémon API

## Goal
## Non-goals
## Split rationale

<!-- prstk:generated:begin -->
(stack tree as Mermaid + status table — owned by prstk, never hand-edited)
<!-- prstk:generated:end -->
```

`sessions` lists the director's Claude Code session ids, for token usage. Every mutating command (`init`, `add`, `assign`, `status`, `board`…: anything that regenerates under the lock) appends `$CLAUDE_CODE_SESSION_ID` when it is set, isn't already listed, and `$CLAUDE_CODE_AGENT` isn't `prstk-worker`; PLAN.md isn't rewritten when nothing changed. In-process teammates inherit the director's environment (agent name and session id), so a worker's mutating command records nothing new. A director restarted in a new session is picked up by its first mutating command; read-only ones (`next`, `show`) don't record, so its tokens since the restart show up only after the next mutating command (they aren't lost). Old PLAN.md files without the key load fine, and the key is omitted while empty.

### `LOG.md`

Append-only. One entry per event:

```markdown
## 2026-11-03 14:22 · replan · director
Split 02 into 02a/02b. Auth turned out to be its own concern; 03 now stacks on 02b.
```

Entry types: `init`, `add`, `assign`, `open`, `review`, `feedback`, `ready`, `propagate`, `merged`, `replan`, `blocked`, `evidence`, `teardown`.
The `evidence` entries are `<id> <phase> step <n> <kind> <file> @ <short sha>` for a capture, `<id> script <name>` for a registered script, and `<id> gate skipped at <open|ready>: <reason>` for a bypassed gate.
`prstk` writes mechanical entries as one line. The director's `review`, `feedback`, and `replan` entries (with reasoning, possibly multi-line) are also written by `prstk`, through `prstk review` and `prstk log`, so the timestamp is always real and the author is `director`.

### `prs/<id>-<slug>/spec.md`

```yaml
---
id: "03"
slug: list-endpoint
title: Add list endpoint
parent: "02"               # null = stacks directly on base_branch
conflicts_with: []         # same-wave PRs touching the same files; must be symmetric
status: planned
status_since: 2026-11-03T14:22:00-05:00
blocked_reason: ""
early_start: false         # director may allow start before parent passes review
model: sonnet              # sonnet | opus
evidence: ""               # "" | screenshots | video: audit evidence required (see below)
worker: ""                 # teammate name while assigned
branch: prstk/pokemon-api/03-list-endpoint
pr_number: 0
---
```

Body sections (director-written):

- `## Goal`
- `## Scope` — `### In` / `### Out`
- `## Owns` — files and areas this PR may change; touching anything else requires asking the director
- `## Provides` — interface this PR exposes to children
- `## Consumes` — interface it relies on from its parent
- `## Definition of done` — tests pass, lint clean, notes filled, etc.
- `## Evidence` — only for a PR with an `evidence` level (`prstk add --evidence …` seeds it). Numbered steps: what to open or run, what state to reach, which steps need video, and how to start the app from the worktree. Sits between `## Definition of done` and `## Review: Director`.
- `## Review: Director` — director's review findings per round
- `## Review: <reviewer>` — the human reviewer's feedback, copied in word for word by the director **before** a fix worker is spawned. `<reviewer>` is the `reviewer` value from `config.yaml` (default `Human`). Any `## Review:` heading whose name isn't `Director` is read as this section, so older specs that say `## Review: Dalton` still work.

### `prs/<id>-<slug>/notes.md`

Worker-written. Must be good enough for a cold-start successor.

- `## Description` — becomes the PR body
- `## Worker notes` — decisions made, surprises, gotchas, anything downstream PRs should know

### Audit evidence

Optional proof that a user-visible change works: screenshots (or video) of the same steps **before** the change and **after** it, shown side by side on the board. A PR opts in with `evidence: screenshots|video` in its spec (`prstk add … --evidence`). `video` means a multi-step flow: it also needs a before and an after video. prstk records and gates; it never captures. The worker captures with Playwright (browser) or vhs (terminal), using the templates in [`docs/evidence/`](docs/evidence/README.md).

`prs/<id>-<slug>/evidence/` holds `evidence.json`, `before/`, `after/` and `script/`. `evidence.json` is written only by prstk:

```json
{
  "script": "playwright-capture.mjs",
  "items": [
    {"phase": "before", "step": 1, "file": "before-step-1-home.png", "kind": "image",
     "caption": "Home page", "commit": "<full sha>", "captured_at": "2026-11-04T21:18:00Z"}
  ]
}
```

- `items` is append-only. A before and an after with the same `step` form a pair. A later after for a step supersedes the earlier one, which the board keeps as an "earlier capture".
- `commit` is the worktree HEAD at capture time. It is how the ready gate tells a current after from a stale one.
- Accepted: `.png .jpg .jpeg .webp .gif` (image) and `.webm .mp4` (video), at most 200 MiB each; scripts `.mjs .js .ts .tape`, at most 1 MiB. Stored names are lowercased and sanitized, and made unique within the phase.

**Timing rules** (`prstk evidence add`):

- **before**: only on an `in-progress` PR whose worktree is untouched: no tracked changes and no commits beyond the branch's start point (`origin/<base>`, or the parent branch for a stacked PR). That is what makes it *before*.
- **after**: only in `director-review` once the latest director round is `approved`, with no uncommitted tracked changes, and with the worktree HEAD equal to `origin/<branch>` (the pushed code the director reviewed). Without `--step` it takes the lowest before step with no after at HEAD.

**Gates** (only when the PR has an evidence level; each takes `--skip-evidence "<reason>"`, which is logged and only does anything when the gate would have refused):

- `prstk open`: needs a before capture (a before video for `video`). A refused open changes nothing.
- `prstk ready`: before the evidence gate, `ready` always needs the latest director round to be `approved` (not `approved with nits`) and no commits on the branch beyond `origin/<branch>`; `--skip-evidence` bypasses neither. The evidence gate then needs, at the worktree HEAD, an after for every before step, **at least one after at HEAD even when the open gate was skipped**, and an after video for `video`. HEAD must also equal `origin/<branch>` (no fetch; if not, run `prstk open` and get it re-reviewed). New commits therefore make earlier afters stale, and the fix flow re-captures after the next approval.

**On GitHub** (`prstk evidence publish <id>`, run by `prstk ready`): captures are uploaded as GitHub attachments with `gh pr comment --attach` (`gh` 2.107.0 or later; `prstk doctor` checks it when a live PR has evidence), so nothing is written to a branch in the repo. Publish refuses if `gh pr comment` has no `--attach` (it never falls back to a branch). Each capture's size is checked first: images (png, jpg, jpeg, gif, webp) up to 10 MB and video (mp4, mov, webm) up to 100 MB, more than 50 files is refused, and an oversize file is named with its size, the limit and the `prstk evidence add` re-capture hint. On a free GitHub plan GitHub refuses anything over 10 MB itself and the `gh` error is surfaced. prstk writes the comment body and copies the PR's current captures (the newest before and after per step) into a temporary directory, with file names reduced to `[A-Za-z0-9._-]` and referenced by short relative paths like `./before/01-login.png`; `gh` uploads the files and rewrites those references to the asset URLs. The comment starts with `<!-- prstk:evidence -->`, then `### Audit evidence`, the level, the commit the after captures were taken at, and a `Step | Before | After` table with images embedded and each cell's caption, short sha and `(stale)` mark. Missing captures show `—`. GitHub only plays a video that is on a line of its own, so a video cell reads `▶ video below` and the video follows the table under a `#### Step N · before` or `#### Step N · after` heading. A footer says a later publish replaces the comment, then the director marker, so `prstk feedback --from-gh` skips it. A PR keeps exactly one evidence comment: the new comment is created first, and only then is every other comment starting with `<!-- prstk:evidence -->` deleted (this also removes comments published by the old branch mode). If the upload fails partway, the half-made new comment is deleted and the previous comment stays. If deleting an old comment fails it is a warning and the next publish retries it. Each publish logs `evidence publish <id> → comment #<new> (<k> files; deleted #<a>, #<b>)`. **In a public repo the captures become public**; set `evidence_publish: false` to turn publishing off (both the command and ready's step). A branch setting left in `config.yaml` by an older version is ignored, with a one-line warning on publish.

`prstk open` adds a line to a new PR's description saying it has audit evidence and pointing at the board. `prstk doctor` always prints `playwright` and `vhs` lines (with a "only needed for PRs with audit evidence" note when no live PR has evidence) and only warns when one is missing: `playwright` checks for `npx` and for the Chromium build the pinned `playwright@1.64.1` needs, and prints the install command on a miss.

### `usage.json`

Token usage for the initiative, split between the director and the workers, per PR and in total, with an estimated cost. `prstk` refreshes it after the board on every regenerate (every mutating command, `validate`, and teardown's last regenerate, so the archive keeps the final numbers). A refresh never fails the command: an error (e.g. an unreadable `usage.json`) goes to `.prstk.log` and the old file is kept. Code reads it with `usage.Load` (package `internal/usage`).

**Sources.** Claude Code's transcripts under `$CLAUDE_CONFIG_DIR` (default `~/.claude`): for each recorded session, the director's `projects/*/<session>.jsonl` and its in-process teammates' `projects/*/<session>/subagents/agent-*.jsonl`, named by the sibling `.meta.json` (or the file name `agent-a<name>-<16 hex>.jsonl`). A subagent whose name was assigned in LOG.md is a worker; any other (Explore, a setup helper…) counts as director overhead ("other agents"). Teammates run as separate processes (tmux mode) aren't found.

**Counting.** Assistant messages' `usage`, deduplicated by message id (Claude Code writes one line per content block, all repeating the usage), as input, cache write 5m / 1h (from `usage.cache_creation`; without it, all cache writes count as 5m), cache read and output. `<synthetic>` and zero-usage messages are skipped.

**Window.** The initiative ends at the director's first `prstk teardown` call at or after `created` (a call whose tool result was an error, or whose `--initiative` names another initiative, doesn't count). Each director session starts after its last teardown call before `created`, so planning before `prstk init` in the same conversation counts but a reused session's earlier initiative doesn't. Worker messages count from `created` to the end.

**Attribution.** Workers map to PRs through LOG.md `assign` entries; a name assigned more than once goes, per message, to the PR whose assign of it most recently precedes the message. Director tokens are split by a heuristic: walking the director's messages in time order, tokens pile up until a message runs a prstk command through Bash. A per-PR command (`assign check open review status ready feedback propagate merged show spawn-prompt <id>`, or `evidence <sub> <id>`, with an id of this initiative) sends them to that PR (split evenly between distinct ids); any other prstk command sends them to **overhead**; what is left at the end is overhead. Only prstk in command position counts (`prstk`, a path to `prstk`/`prstk-*`, or `$PRSTK_BIN`, after any `VAR=value`), so `gh pr diff 03` or `cat prs/03-…` don't.

**Cost.** Dollars per million tokens, matched by the longest model-id prefix, from four layers where each later one replaces or adds entries: the built-in table (the offline fallback), the fetched `~/.pr-plans/prices.json`, the hand-written `~/.pr-plans/prices.yaml`, and the repo's `config.yaml` `prices:` (see "Token prices" below). A model with no price still counts in tokens, is listed in the bucket's `unpriced`, and its cost is left out, so renderers show the cost as partial rather than guess. Costs are estimates; subscription plans aren't billed per token.

**Snapshot.** Claude Code deletes old transcripts, so the file keeps each source file's attributed contribution (`sources`: path, size, mtime, a context fingerprint, teardown calls, contributions). A refresh re-parses a source whose size, mtime or context changed, keeps the stored contribution of one that disappeared (`missing: true`), and re-derives every total. Unchanged files aren't re-read.

```json
{
  "version": 1,
  "updated_at": "2026-11-03T16:02:11-05:00",
  "total":    {"messages": 412, "tokens": {"input": 900, "cache_write_5m": 0, "cache_write_1h": 610000, "cache_read": 21700000, "output": 167000}, "by_model": {"claude-opus-5-5": {…}}, "cost_usd": 10.46},
  "director": {…}, "workers": {…}, "overhead": {…},
  "prs": {"01": {"director": {…}, "workers": {"w-01": {…}, "w-01b": {…}}, "total": {…}}},
  "warnings": ["no transcript for director session …"],
  "sources": [{"path": "…/agent-aw-01-….jsonl", "kind": "worker", "session": "…", "agent": "w-01", "size": 436000, "mtime": "…", "context": "…", "contributions": [{"pr": "01", "worker": "w-01", "usage": {…}}]}]
}
```

`total` = `director` + `workers`; `director` = `overhead` + every PR's `director`; `workers` = every PR's workers; a PR's `total` = its `director` + its workers.

### `config.yaml` (per repo, optional)

```yaml
default_base: develop
max_workers: 2
setup: "go mod download"   # run in each new worktree after creation
reviewer: Ada              # human reviewer's name, used in the "## Review: <name>" heading; default "Human"
evidence_publish: true     # false: never publish captures to GitHub (e.g. a public repo)
usage_publish: true        # false: no token-usage block in PR bodies, and remove an existing one (e.g. a public repo)
check:                     # shell commands `prstk check` runs, in order
  - go vet ./...
  - go test ./...
prices:                    # token prices for usage.json, $ per million tokens, by model-id prefix
  claude-opus-5-5: {input: 4, cache_write_5m: 5, cache_write_1h: 8, cache_read: 0.2, output: 20}
```

`prices` is the top price layer, for this repo only. Each entry replaces the whole entry for that key in the layers below; a model matches the longest key that prefixes its id.

### Token prices (global, in the plans root)

So that a new model gets a price without a prstk release, prices come in layers, lowest first:

1. **Built-in table** (`internal/usage/price.go`): the offline fallback.
2. **`~/.pr-plans/prices.json`**: the Anthropic API's `claude-…` prices from LiteLLM's model price map (`$PRSTK_PRICES_URL` overrides the URL, and `off` turns fetching off). Bedrock, Vertex and Azure entries are skipped. An entry missing cache prices gets the usual multipliers of its input price (1.25× for a 5-minute write, 2× for a 1-hour write, 0.1× for a read). `prstk init` refreshes it on every call, with a 10-second timeout. A failed fetch, or a list with no usable Claude price, keeps the old file and prints one warning line to stderr, and init never fails because of it. `prstk prices --refresh` fetches on demand and does fail on an error. The file is prstk's: never edit it, and deleting it is always safe.
3. **`~/.pr-plans/prices.yaml`**: hand-written overrides for every repo, in the same shape as `config.yaml` (`prices:` → model → the five prices). Use it when the fetched list is wrong or late.
4. **The repo's `config.yaml` `prices:`**.

A file that can't be read or parsed is skipped, with a warning in `.prstk.log` (and in `prstk prices`); the remaining layers still apply. `prstk prices [--json]` prints the effective table with each entry's source (`built-in`, `fetched`, `prices.yaml` or `config.yaml`) and when the list was last fetched. It works from any repo, so it's where the director looks a price up. The board's scans of the plans root skip these files, because they only read directories.

`usage_publish: false` keeps token counts and estimated cost out of PR bodies (see "Usage block" under §8): no block is added, and the next body update removes one that is already there. `usage.json` and the board are unaffected.

`check` is the list of shell commands (run with `sh -c` in the throwaway worktree) that `prstk check` runs. When it's empty and the checked tree has a `go.mod`, the defaults are `go vet ./...`, a `gofmt -l .` check that fails if it prints anything, and `go test ./...`; with no `check:` and no `go.mod`, `prstk check` errors unless `--cmd` is given.

`reviewer` names the human reviewer. It becomes the heading `## Review: <reviewer>` that `prstk feedback` writes, and the name used in the fix-worker spawn prompt. When unset it is `Human`; specs that already have a `## Review: <other name>` section keep working.

---

## 5. Statuses

| Status | Set by | Meaning | Holds a worker slot? |
|---|---|---|---|
| `planned` | director (`add`) | Exists, not started | no |
| *ready* | **derived, never stored** | `planned` and parent has passed director review (or no parent, or `early_start` with parent ≥ `in-progress`). For a root PR of an epic phase N ≥ 2, the anchor PR in phase N-1 is its parent; with no anchor it is never ready | — |
| `in-progress` | `prstk assign` | Worker building | yes |
| `blocked` | worker (`prstk status`) | Requires `blocked_reason` | yes |
| `director-review` | `prstk open` | Draft PR open, director reviewing | yes |
| `changes-requested` | director (`prstk status`) | Back to the worker | yes |
| `awaiting-you` | `prstk ready` | PR marked ready for review; worker released | no |
| `fix-pending` | director / `prstk propagate` | Needs a fresh worker (reviewer feedback or merge conflict) | no |
| `fixing` | `prstk assign` (from `fix-pending`) | Fix worker active | yes |
| `merged` | `prstk merged` | Verified merged via `gh` | no |
| `abandoned` | director (`prstk status`) | Dropped/replaced during re-plan | no |

"Passed director review" = parent status in `{awaiting-you, fix-pending, fixing, merged}`.

Workers stay alive until **director review completes** (`prstk ready`). After that, any further change is done by a fresh worker using `spec.md` + `notes.md` as the handoff.

---

## 6. Lifecycle

1. Director: `prstk init`, writes PLAN.md sections, `prstk add` for each PR, writes spec bodies, `prstk validate`.
2. Director: `prstk next` → `prstk assign <id> --worker <name>` → spawns teammate pointed at the worktree and spec.
3. Worker: implements in its worktree, commits, pushes its own branch, fills `notes.md`, messages director "done". For a PR with audit evidence, the worker's first step, before any code change, is to capture and record the **before** evidence (`prstk evidence script` / `prstk evidence add --phase before`).
4. Director: `prstk open <id>` → draft PR created. For an evidence PR the **open gate** needs the before capture.
5. Director reviews (`gh pr diff`), posts findings as **comment reviews** on GitHub (approve/request-changes aren't possible on your own PRs) and in `## Review: Director`. If changes needed: `prstk status <id> changes-requested`, messages worker, loop. If only small fixes are needed: `prstk review … --verdict approved-with-nits` (status stays `director-review`, worker stays assigned), message the worker the nits; when it reports done, `prstk open <id>` (pushes), check only the nit commits, then `prstk review … --verdict approved --summary "nits fixed"`.
6. Director satisfied: `prstk review … --verdict approved`. For an evidence PR the worker now re-runs the same capture script on the approved HEAD and records the **after** evidence with the same step numbers (`prstk evidence add --phase after`); the director checks `prstk evidence ls`. Then `prstk ready <id>` (it refuses unless the latest round is a plain `approved` and nothing is unpushed; for an evidence PR the **ready gate** also needs an after at HEAD, at least one even if the open gate was skipped, and HEAD equal to `origin/<branch>`) → draft flipped to ready for review, worker released, slot freed.
7. The reviewer reviews. Feedback goes to the director in chat. Director copies it into `## Review: <reviewer>`, runs `prstk status <id> fix-pending`, then assigns a fresh worker when `next` says so. After fixes, director re-reviews and runs `prstk ready` again (for an evidence PR, the afters are re-captured at the new HEAD first).
8. If a PR with children receives new commits: `prstk propagate <id>`.
9. The reviewer merges and tells the director "merged #N". Director runs `prstk merged <id>`.
10. When everything is `merged` or `abandoned`: `prstk teardown`.

---

## Epics

An **epic** is work too big to plan as one stack. It is split into **phases**, each a normal initiative (its own PLAN.md, PRs, worktrees, board), planned together up front and built in order. Phase N does not wait for phase N-1 to merge: its root PRs stack on one **anchor** PR in phase N-1, so phase N starts as soon as the anchor has passed director review. Everything an initiative does (statuses, review, propagate, merged, teardown) still works inside a phase; the epic layer adds the links between phases.

An initiative that isn't part of an epic behaves exactly as described in the rest of this document. Every epic rule below applies only to a phase.

### Files

```
~/.pr-plans/<owner>-<repo>/
  epics/
    <slug>/                          # one epic; has no PLAN.md, so it is never mistaken for an initiative
      EPIC.md                        # frontmatter (prstk) + body (director) + generated phase table
      LOG.md                         # epic-level log, same format as an initiative's
      HANDOFF.md                     # only after `prstk epic handoff --file`
      .lock
    2026-12-16-0909-<phase-1-slug>/  # phases are ordinary initiative dirs next to epics/
    2026-12-16-0911-<phase-2-slug>/
  _archive/
    epics/<slug>-<YYYY-MM-DD>/       # a torn-down epic (`prstk epic teardown`)
```

**`EPIC.md`**

```markdown
---
epic: checkout-rewrite
repo: your-org/shop
base_branch: develop
created: 2026-12-16T09:09:00-05:00
max_workers: 2                       # epic-wide worker cap
phases:
  - phase: 1
    initiative: 2026-12-16-0909-cart-model   # dir name under ~/.pr-plans/<repo>/
    title: "Cart model"
    stale: false
    stale_since: 0001-01-01T00:00:00Z
    stale_reason: ""
  - phase: 2
    initiative: 2026-12-16-0911-payment-flow
    title: "Payment flow"
    stale: false
    stale_since: 0001-01-01T00:00:00Z
    stale_reason: ""
---

# Checkout Rewrite

## Goal
## Non-goals
## Phase split
## Cross-phase decisions

<!-- prstk:epic:begin -->
(phase table: phase, initiative, title, anchor, PRs open/merged/total, stale; owned by prstk)
<!-- prstk:epic:end -->
```

| File | Writer(s) | Readers |
|---|---|---|
| `EPIC.md` frontmatter | `prstk` (`epic init`, `epic phase`, `epic replan`, `epic reviewed`) | All |
| `EPIC.md` body (`## Goal`, `## Non-goals`, `## Phase split`, `## Cross-phase decisions`) | Director | All |
| `EPIC.md` generated block | `prstk` (regenerated on every epic mutation and by `epic validate`) | All |
| `epics/<slug>/LOG.md` | `prstk` (mechanical entries, and the director's `replan`, `feedback` and `note` entries via `prstk epic log` / `epic replan`) | Reviewer, director |
| `epics/<slug>/HANDOFF.md` | `prstk epic handoff --file` | Resumed director session |

The same single-writer rule applies as everywhere else: the director never types into frontmatter, the generated block or either LOG.md.

A phase's PLAN.md frontmatter gains three keys, written only when the initiative is in an epic (a PLAN.md outside an epic is byte-identical to what it was before epics existed):

```yaml
epic: checkout-rewrite
phase: 2
anchor: "02"        # a PR id in phase 1; empty for phase 1, or until set
```

`LOG.md` of the epic uses the entry types `epic-init`, `phase`, `anchor`, `replan`, `feedback`, `note`, `reviewed`, `handoff` and `teardown`. A phase's own LOG.md also records `epic` (when the phase joined), `anchor`, `replan`, `reviewed` and, for cross-phase work, `propagate` and `retarget`.

### Anchors

Phase 1 stacks on the epic base like any initiative. For phase N ≥ 2, the **anchor** is one PR in phase N-1, set with `--anchor <id>` on `epic phase` or later with `epic anchor`. Every **root** PR of phase N (a PR with no `parent`) behaves as a child of the anchor, so the usual parent rules apply with the anchor as the parent:

- **Ready.** A phase-N root is *ready* when the anchor has passed director review (§5), or, with `early_start`, once the anchor has started. A root whose anchor is unset or abandoned is never ready.
- **Branch.** `assign` creates the root's branch from the anchor's branch (fetching it if needed) while the anchor is unmerged, and from the epic base after that. It refuses with `not ready: anchor <phase n-1>/<id> is <status>`, or `not ready: phase <n> has no anchor; prstk epic anchor <epic> <n> <id>`, or `not ready: anchor <phase n-1>/<id> is abandoned; re-anchor phase <n> …`.
- **PR base.** The root's GitHub PR targets the anchor's branch while the anchor is unmerged, else the epic base (`check` and `evidence` use the same base).
- **Stack nav and board.** The nav line reads `⏳ merge after #N (phase n-1)` (or `<n-1>/<id>` while the anchor has no PR). The board's awaiting-you cards show the same text.
- **Propagate.** `propagate <id>` in phase N-1, after its own descendants, also merges the anchor's branch into every started root of phase N when the anchor is `<id>` or one of its descendants that the propagate reached, and on down their subtrees, with the same dirty/conflict handling as within a stack (a conflict sets `fix-pending` with `merge conflict with <phase n-1>/<anchor>: <files>`). It chains on into phase N+1 when phase N's propagation reaches phase N's own anchor. Nothing crosses if the anchor's own subtree was skipped (dirty or conflicted) or if `<id>` isn't the anchor or one of its ancestors. Output for a later phase gets a `phase <n>:` line, and each phase's LOG gets a `propagate` entry.
- **Merged.** `merged <id>` in phase N-1, when `<id>` is phase N's anchor, retargets each open phase-N root PR to the epic base (`gh pr edit --base`), refreshes their stack nav, and prints `retargeted phase <n>: #a, #b → <base>`. If a retarget fails, the anchor is still recorded merged, the output lists the PRs it couldn't retarget (`⚠ couldn't retarget phase <n>: …`) and the command exits 1; re-running `merged <anchor>` retries. `merged <id>` for a phase-N root whose anchor isn't recorded merged is refused (`anchor <phase n-1>/<id> isn't merged yet (<status>); merge bottom-up`); a root merged on GitHub into the anchor's branch is reported with the same wording as a child merged into its parent's branch.
- **Teardown guard.** `teardown` of phase N-1 refuses while an open phase-N root still has the anchor's branch as its GitHub base (checked with `gh pr view`), naming the PRs. This catches a failed retarget.
- **Torn-down phase.** Once phase N-1 is archived its anchor counts as merged: roots are ready, branch from and target the epic base, and nothing crosses phases any more.
- **Workers.** `spawn-prompt` gives a phase-N root the anchor's notes.md as its "parent notes", labelled as the previous phase's anchor. `show` prints `anchor <phase n-1>/<id> (<status>)`.

`epic anchor <n> <id>` refuses an id that isn't a PR of phase n-1, an abandoned PR, phase 1, and any phase whose root PRs have started (changing the anchor under a started phase would strand its branches). The anchor is a single PR: one parent per PR (§2) applies. If phase N needs the code of two PRs of phase N-1, re-cut phase N-1 so that one PR is built on top of the other and make the later one the anchor.

### Worker cap

The cap is **epic-wide**. For a phase in an epic, "free slots" is `Epic.max_workers` (from EPIC.md, which `epic init` seeds from the repo config, default 2) minus the slot-holding PRs (§5) across **every active phase**; a phase's own `max_workers` isn't used. Torn-down phases count 0. `prstk next`, `assign` and `validate` all use it, and their messages read `(n/m used across epic <slug>)`. `--ignore-conflicts` doesn't bypass it. If the epic or one of its phases can't be loaded, the cap fails closed: `next` offers nothing and `assign` refuses. `assign` in a phase takes the epic lock first, so two phases can't both take the last slot.

`prstk epic next [<epic>]` lists candidates from every active phase, in phase order and then each phase's usual order (§7), prefixed `phase <n> · <initiative> ·`, up to the epic's free slots. Stale phases are skipped with a one-line note. `prstk next` inside a phase still lists only that phase.

### Re-planning and the stale gate

A phase's specs are written before its predecessors finish, so later phases can go stale when an earlier one changes shape. `prstk epic replan --phases 4,5 <message…>` records why and **marks those phases stale**: it appends a `replan` entry to the epic LOG and to each listed phase's own LOG, and sets `stale`, `stale_since` and `stale_reason` (the first line of the message, up to 120 characters) on the phases in EPIC.md. It prints, per phase, the PRs that currently hold a worker slot, with their workers, and the other open PRs. Those workers keep running: the gate blocks new work, it doesn't stop work in flight, so the director messages them. It refuses (and changes nothing) for an empty or invalid `--phases`, an unknown phase, an archived phase, or a phase whose PRs are all merged. Marking an already-stale phase again updates the reason and keeps the original `stale_since`. A phase added after a replan is not stale.

While a phase is stale:

- `prstk next` returns nothing and prints `phase <n> is stale since <time>: <reason>; revise it, then prstk epic reviewed <n>`.
- `prstk assign` refuses with the same message, for new work and for fix work. Re-running `assign` for a PR already assigned to the same worker stays idempotent.
- `prstk status` is no way round it: moving a `planned` or `fix-pending` PR to `in-progress` or `fixing` by hand is refused (only `assign` makes those transitions).
- `prstk validate` in the phase, and `prstk epic validate`, warn `phase <n> is stale since … (<reason>); revise its specs, then prstk epic reviewed <n>`.
- The gate sits in the plan layer, so `--initiative`, running from inside the phase directory, or a missing EPIC.md all hit it (a missing or unreadable EPIC.md for a phase whose PLAN.md names an epic fails closed with `epic <slug> not found`). A torn-down phase is never gated.

`prstk epic reviewed [<epic>] <n> --note "…"` clears the flag after the director has revised the phase's specs. It needs `--note` (what changed), refuses unless the phase is stale, and refuses while the phase's validation has errors. It logs a `reviewed` entry to the epic and phase LOGs. prstk can't tell whether the specs were really revised; the note and the clean validation are the check.

### Epic handoff point

A third handoff point (§8, `prstk handoff`), for epics only: after the epic plan and **every** phase's specs are written, and before anything is assigned. `prstk epic handoff --file <notes>` writes `epics/<slug>/HANDOFF.md` and a `handoff` entry in the epic LOG, then sets `<repo>/current` to phase 1's initiative. It is allowed only when:

1. every phase's initiative is active (not torn down) and validates with no errors (including the epic's own rules);
2. every phase has at least one PR, and every phase n ≥ 2 has an anchor;
3. no PR in any phase has started (status past `planned`, merged included) or has a worker recorded; the `worker` field is checked as well as the status;
4. EPIC.md `## Goal` and `## Phase split` have text.

There is no override. Every refusal names the failing phases as `phase <n> (<initiative>): …` and ends with one sentence saying when an epic handoff is allowed. Warnings don't refuse; they are listed under `## Warnings` in HANDOFF.md.

HANDOFF.md holds the epic header (slug, repo, base, max workers), the EPIC.md Goal, Non-goals and Cross-phase decisions verbatim, a phase table, the epic LOG since the previous epic handoff, and the director's notes. `prstk epic handoff --print` shows the live state and the saved notes; it takes no lock, writes nothing and has no gate.

The SessionStart hook (`prstk handoff --hook`) chooses what to load. When the current initiative is in an epic and the epic's HANDOFF.md exists and is **newer** than the initiative's own HANDOFF.md (or the initiative has none), it emits the epic handoff after `prstk: resuming epic <slug> (phase <n> current) from the epic handoff`. Otherwise it emits the phase handoff as before, ending with a short `## Epic: <slug>` summary (Goal, Cross-phase decisions, phase table), so a fresh session working in phase 3 still sees the cross-phase decisions. The phase-level handoff gate is unchanged.

### Epic validation

`prstk epic validate [<epic>]` checks the epic, runs each phase's normal validation (output prefixed `phase <n>: `), regenerates the EPIC.md phase table, and exits 1 on any error. The rules are listed in §9.

### Teardown

`prstk epic teardown [<epic>]` refuses while any active phase has a PR that isn't `merged` or `abandoned`, listing them per phase. Otherwise it tears down each still-active phase in phase order with the normal `teardown` (§8), logs `teardown` to the epic LOG, writes the final phase table, and moves `epics/<slug>/` to `_archive/epics/<slug>-<YYYY-MM-DD>/`. It refuses if that path exists. Every step can be re-run: phases already archived are skipped.

### Locking

Lock order is always the epic lock (`epics/<slug>/.lock`) first, then phase locks in ascending phase order, each held while the next is taken. Never take a lower phase's lock while holding a higher one. `assign`, `propagate` and `merged` take the epic lock, then their own phase; `propagate` and `merged` take later phases' locks only when they cross into them. Commands that edit EPIC.md take the epic lock, then a phase's lock for that phase's LOG.

### Board

`prstk board --serve` adds an epic page and groups phases on the index (§10). `GET /e/<repo>/<slug>/` shows the epic's title and base, the epic-wide slots used and max, the `## Goal` paragraph, and one row per phase in order: title, link to the phase board (or an `archived` badge linking to its archive page), the anchor (`stacks on phase n-1 / <id>`, linked to that PR's page, with `#N` once opened), a progress bar of PR counts (merged, awaiting you, director review, in progress, planned) with `merged x/y`, and a **stale** badge with the since-time and reason. `GET /api/e/<repo>/<slug>` is its JSON, and `GET /api/epics` lists the repo's epics for the index (`/api/initiatives` keeps its shape and gains `epic` and `phase` on entries in an epic). The index shows each epic once, with its active phases nested under it. A phase board's header reads `epic <slug> · phase n of m` (linked to the epic page) and `stacks on phase n-1 / <id>` when an anchor is set. The epic page reloads on the existing `/events` stream when EPIC.md, the epic LOG or any of its phases change.

---

## 7. Scheduling (`prstk next`)

Free slots = `max_workers` − count of PRs in slot-holding statuses. In an epic phase the count runs across every active phase of the epic and the cap is the epic's `max_workers` (see Epics); `prstk epic next` lists candidates across phases.

Candidate order:
1. `fix-pending` PRs (they unblock the reviewer's merges)
2. *ready* PRs, by **critical path**: number of non-merged, non-abandoned descendants, descending
3. Tiebreak by id ascending

Output: one line per assignable PR, up to free slots. `--json` available.

---

## 8. CLI: `prstk`

### Global behavior

- **Initiative resolution**, in order:
  1. `--initiative <dir-name>` flag
  2. cwd is inside `~/.pr-plans/<repo>/<initiative>/` (e.g. a worktree)
  3. `~/.pr-plans/<repo>/current`
  4. exactly one active initiative for the repo
  5. otherwise error listing candidates
- **Locking:** every mutating command takes an exclusive `flock` on `<initiative>/.lock`.
- **Atomic writes:** write temp file in same dir, then rename.
- **Output:** one line on stdout on success; clear error on stderr with non-zero exit on failure; details appended to `.prstk.log`. `--json` on read commands.
- **Idempotency:** every command must be safe to re-run after a partial failure. It inspects actual state (branch exists? pushed? PR exists?) and continues from where it stopped.
- **Validation after mutation:** every mutating command runs validation and regenerates the PLAN.md generated block and `board.html`. If validation fails, the command reports it (the mutation stays; the director fixes the plan).
- **PR bodies:** `prstk` only edits content between `<!-- prstk:stack:begin -->` and `<!-- prstk:stack:end -->`; anything else in a PR body is left alone.

### Dev binary (`PRSTK_BIN`)

To dogfood a dev build of prstk for one initiative, the human builds it once (`go build -o ~/.pr-plans/<repo>/bin/prstk-dev ./cmd/prstk`) and starts the director with `PRSTK_BIN=<abs path to that binary>`. `PRSTK_BIN` is then the one override that the director and every worker use in place of `prstk`; it is never rebuilt or replaced mid-initiative, and it must be an absolute path. prstk itself never shells out to `prstk`, so nothing re-execs through it: the variable only steers which binary the agents and the human invoke.

- `prstk doctor` prints a `prstk` line: the path found on PATH when `PRSTK_BIN` is unset, else `PRSTK_BIN=<path>`. It fails (red) when `PRSTK_BIN` is set but relative, missing, or not an executable file.
- `prstk spawn-prompt` adds a line telling the worker to run `<path>` (`PRSTK_BIN`) for every prstk command. Without `PRSTK_BIN`, its output is unchanged.
- A prstk PR captures its own evidence from a binary built from its worktree (before: untouched worktree; after: approved HEAD), not from `PRSTK_BIN`.
- Run the board with the same binary while dogfooding (`$PRSTK_BIN board --serve`).

### Permissions (enforced by agent instructions, not by the CLI)

- Workers may run: `prstk status <own-id> blocked --reason …`, `prstk status <own-id> in-progress` (unblock), `prstk validate`, `prstk show <id>`, and for a PR with audit evidence `prstk evidence script|add|ls <own-id>`.
- Everything else is director-only.

### Commands

| Command | Behavior |
|---|---|
| `prstk init <slug> [--base <branch>]` | Creates initiative dir, PLAN.md skeleton, LOG.md; sets `current`. Base defaults to `config.default_base`, then `develop`. Fails if base branch doesn't exist on the remote. Refreshes `~/.pr-plans/prices.json` (best effort: a failure warns and keeps the old file; see "Token prices"). |
| `prstk prices [--refresh] [--json]` | The effective token price table, $ per million tokens, with each entry's source (`built-in`, `fetched`, `prices.yaml`, `config.yaml`) and when the list was fetched. `--refresh` fetches first and fails on an error (the old file is kept). Read-only otherwise; works outside an initiative. |
| `prstk use <initiative>` | Sets `current`. |
| `prstk epic init <slug> [--base <branch>]` | Creates `epics/<slug>/` with EPIC.md (empty sections, `max_workers` from the repo config, default 2) and LOG.md. Base defaults like `prstk init`. Idempotent on the slug. Doesn't change `current`. |
| `prstk epic phase [<epic>] <n> <slug> --title "…" [--anchor <id>]` | Creates phase n's initiative exactly as `prstk init` would (same base as the epic), writes `epic`, `phase` and `anchor` into its PLAN.md and adds it to EPIC.md. Phases are numbered 1..N with no gaps or duplicates (re-running the same number and slug is a no-op; an existing plain initiative with that slug and base is adopted). Changes `current` only when none was set. |
| `prstk epic anchor [<epic>] <n> <id>` | Sets phase n's anchor (n ≥ 2). Refuses an id that isn't a PR of phase n-1, an abandoned PR, and a phase whose root PRs have started. |
| `prstk epic show [<epic>] [--json]`, `prstk epic ls [--json]` | The epic's frontmatter and, per phase, initiative, anchor, PR counts by status and stale flag and reason; and the repo's epics, one line each. |
| `prstk epic validate [<epic>] [--json]` | Epic rules (§9) plus each phase's own validation, issues prefixed `phase <n>: `. Regenerates the EPIC.md phase table. Exits 1 on any error. |
| `prstk epic next [<epic>] [--json]` | Candidates from every active phase (phase order, then §7's order), up to the epic's free slots, each line prefixed `phase <n> · <initiative> ·`; stale phases are skipped with a note. |
| `prstk epic replan --phases <n,…> <message…> [--file <path>] [--epic <slug>]` | Logs a `replan` entry to the epic LOG and each listed phase's LOG, marks those phases stale and prints the PRs in them that hold a worker slot or are open. See Epics. |
| `prstk epic reviewed [<epic>] <n> --note "…"` | Clears phase n's stale flag after its specs were revised; logs `reviewed` to the epic and phase LOGs. Refuses without `--note`, unless the phase is stale, and while the phase's validation has errors. |
| `prstk epic log <replan\|feedback\|note> <message…> [--file <path>] [--epic <slug>]` | Appends a timestamped `director` entry to the epic LOG.md. |
| `prstk epic handoff [<epic>] [--file <notes>] [--print]` | The epic handoff point (see Epics): writes `epics/<slug>/HANDOFF.md` and an epic `handoff` LOG entry, then sets `current` to phase 1's initiative. `--print` is read-only. |
| `prstk epic teardown [<epic>]` | Refuses while any active phase has a PR that isn't merged or abandoned; otherwise tears down each phase in order and archives the epic to `_archive/epics/<slug>-<date>/`. |

Where `<epic>` is optional it is resolved from: the argument, a cwd inside `epics/<slug>/`, the current initiative's epic, then the repo's only epic. `epic replan` and `epic log` take the epic as `--epic <slug>` instead, because their message is free text.
| `prstk add <id> <slug> --title "…" [--parent <id>] [--model opus] [--conflicts-with <id,…>] [--early-start] [--evidence screenshots\|video]` | Creates `prs/<id>-<slug>/spec.md` (frontmatter + empty body sections) and empty `notes.md`. Sets `branch`. Adds symmetric `conflicts_with`. `--early-start` sets `early_start`, allowing the PR to be scheduled before its parent passes director review. `--evidence` sets the spec's `evidence` level and seeds an `## Evidence` section (a placeholder, so `validate` warns until it's filled in); on an existing PR it only sets the level. |
| `prstk validate` | Runs §9 checks, regenerates PLAN.md block + `board.html`. |
| `prstk next` | §7. |
| `prstk show <id>` | Prints frontmatter + paths (spec, notes, worktree). For an evidence PR also `evidence  <level> (<n> before / <m> after)` and `evidence_dir`. `--json` always carries `evidence` and `evidence_dir`. |
| `prstk assign <id> --worker <name> [--ignore-conflicts]` | Requires PR to be *ready* or `fix-pending` and a free slot. If no worktree: creates branch from parent branch (or base) and `git worktree add worktrees/<id>`, runs `config.setup`. Sets the branch's upstream to `origin/<branch>` (config only, so a worker's plain `git push` works before the remote branch exists). Sets status `in-progress` (or `fixing` from `fix-pending`), sets `worker`. Refuses while a `conflicts_with` PR is active unless `--ignore-conflicts`. In an epic phase it also refuses while the phase is stale, branches a phase-N root from its anchor's branch, and counts slots across the epic (see Epics). |
| `prstk spawn-prompt <id> [--worker <name>]` | Prints (read-only, changes no state) the prompt for spawning the PR's worker: teammate name (`--worker`, default the assigned `worker`; errors if neither), agent type `prstk-worker`, model, and the absolute paths of the worktree, spec, notes and the parent's notes, plus branch, PR base and PR number. Adds a paragraph for a fix worker: a merge-conflict fix (`fixing`/`fix-pending` with a `merge conflict` reason), a fix for the reviewer's feedback, or addressing the newest director round (`changes-requested`); and the audit-evidence instructions for an evidence PR. When `PRSTK_BIN` is set in the caller's environment, adds a line telling the worker to run that binary for every prstk command. |
| `prstk check <id> [--cmd "…"]…` | Verifies a PR the way the director would, changing no plan state and pushing nothing. Needs the branch to exist locally. In a **throwaway** detached worktree (never the worker's own, removed afterwards) it merges the PR's latest base (`origin/<base>` after a fetch, or the parent's branch) with `--no-ff`; a conflict aborts the merge, lists the files and fails. It then runs `config.setup` and each check command (`--cmd`, repeatable, replaces `config.yaml` `check:`; see §4 for the Go defaults), printing `✓`/`✗` with timing and the last 40 lines of a failing command. Warns when the worker's worktree has uncommitted changes (only committed work is checked). Exits 1 if the merge, setup, or any check fails. |
| `prstk feedback <id> (--from-gh [--author <login>] \| --file <path>)` | Records the human reviewer's feedback **verbatim** under `## Review: <reviewer>` in the spec (§4 `reviewer`) and appends a `feedback` LOG entry. Exactly one of `--from-gh` or `--file` (`--author` only with `--from-gh`). `--file` records chat feedback, stamped `· chat`; an empty file is refused. `--from-gh` needs `pr_number > 0` and imports the PR's reviews, comments and inline comments (with `file:line`) as block quotes with markers, so re-running imports only what is new; it skips prstk's own director reviews, empty comment-only review containers, and, with `--author`, other authors. Prints `no new feedback` when nothing is new. Does not change status; it hints `prstk status <id> fix-pending`. |
| `prstk open <id> [--skip-evidence "<reason>"]` | Evidence gate first (see Audit evidence). Pushes branch, creates **draft** PR (`gh pr create --draft --base <parent-branch or base> --body …`) using `notes.md` Description + stack nav block + usage block. Records `pr_number`. Updates stack nav in all open PRs of the initiative. Sets `director-review`. A new PR's description gains a line noting its audit evidence. |
| `prstk status <id> <status> [--reason "…"]` | Generic transition for statuses without a dedicated command. Validates transition legality. `blocked` requires `--reason`. |
| `prstk ready <id> [--skip-evidence "<reason>"] [--no-publish]` | Needs `director-review`. Checks, in order: the latest `### Round` under `## Review: Director` is `approved` (refuses on `approved with nits`, `changes requested`, no rounds, or unrecognized text; no bypass); the branch has no commits beyond `origin/<branch>` (else run `prstk open` and re-review); the evidence gate (see Audit evidence; `--skip-evidence` bypasses only this). Then, for a PR with an evidence level and at least one capture, publishes the evidence (`prstk evidence publish`) unless `evidence_publish: false`, adding ` · evidence published (comment <new>)` to its output; a failed publish fails `ready` (re-run it), and `--no-publish` skips it with an `evidence` LOG line. Then `gh pr ready`, sets `awaiting-you`, clears `worker`, and refreshes the nav and usage blocks in the open PRs' bodies (best effort: a failure is a warning). |
| `prstk evidence add <id> --phase before\|after --file <path> [--step N] [--caption "…"]` | Copies a capture (image or video) into the PR's `evidence/<phase>/`, records it in `evidence.json` with the worktree HEAD, and logs it. Enforces the before/after timing rules. Prints `<id> <phase> step <n>: <file> (<kind>) @ <short sha>`. |
| `prstk evidence script <id> --file <path>` | Stores the capture script (`.mjs`, `.js`, `.ts`, `.tape`) in `evidence/script/` and sets it in the manifest, so the after run (and a fix worker) can repeat it. |
| `prstk evidence publish <id>` | Director only. Needs `pr_number > 0`, an evidence level, at least one capture and `evidence_publish` not false. Uploads the current captures with `gh pr comment --attach` into a new `<!-- prstk:evidence -->` comment, then deletes the PR's older evidence comments (see Audit evidence); needs `gh` 2.107.0 or later. On failure the previous comment stays. Prints `<id> evidence published · comment <new> on #<n> (<k> files[, replaced <m> old])`. |
| `prstk evidence ls <id> [--json]` | Prints `evidence: <level>`, `script: <name>`, then per step `before: <file> after: <file> [@sha, current\|stale]`. `--json` prints the level plus the manifest. |
| `prstk review <id> --file <path> --verdict approved\|approved-with-nits\|changes-requested [--summary "…"] [--no-post]` | If the PR is open (`pr_number > 0`) and not `--no-post`, posts the file as a comment review (`gh pr review --comment -R <repo>`, falling back to `gh pr comment`). Then appends `### Round N (date): <verdict>` (`approved`, `approved with nits` or `changes requested`) to `## Review: Director` (suffixed ` (before PR opened)` when there's no PR) and a `review` LOG entry. Takes the lock for the writes; if both gh paths fail, writes nothing and exits 1. Does not change status. |
| `prstk log <review\|feedback\|replan> [message…] [--file <path>]` | Appends a timestamped `director` entry to LOG.md. The message is the args or a (multi-line) file, not both. |
| `prstk propagate <id>` | For each descendant in parent-first order: requires clean worktree, runs `git merge --no-ff <parent-branch>` in the child's worktree. Clean merge → push. Conflict → `git merge --abort`, set child `fix-pending` with reason listing conflicted files, skip that child's subtree, continue with others. Prints summary. If it reaches the anchor of the next phase of an epic, it continues into that phase's roots (see Epics). |
| `prstk merged <id>` | Verifies via `gh pr view --json state,mergedAt`. Sets `merged`. For each child: `gh pr edit <child> --base <base_branch>`. Updates stack nav. Removes the merged PR's worktree (refuses if dirty). For an epic's anchor it also retargets the next phase's roots (see Epics); a root of phase N ≥ 2 can't be recorded merged before its anchor. |
| `prstk board [--serve] [--port 7777]` | Without `--serve`: writes `board.html`. With `--serve`: live board (§10). |
| `prstk setup [--link <checkout>] [--force] [--agents-dir <dir>]` | Works from any directory; needs no initiative. **Agents:** writes `prstk-director.md` and `prstk-worker.md` (embedded in the binary, §11) into `--agents-dir` (default `~/.claude/agents`, created, 0644), with one marker comment (`<!-- installed by prstk setup: … -->`) right after the frontmatter. Missing → `wrote`; a regular file carrying the marker → overwritten (`up to date` if identical, else `updated`); an unmarked regular file or a symlink → refused, naming the file and why, unless `--force`. `--link <checkout>` creates absolute symlinks to `<checkout>/agents/prstk-*.md` instead (they must exist; a link to the same target is `up to date`; anything else needs `--force`). **Config:** inside a git repo with an `origin`, creates `~/.pr-plans/<repo-key>/config.yaml` if missing (`default_base` from `refs/remotes/origin/HEAD`, else `main` with a note; `max_workers: 2`; `reviewer` from `git config user.name`'s first word; `setup`, `check`, `evidence_publish` commented out). An existing `config.yaml` is never touched, even with `--force`; outside a repo the step is skipped (not an error). **Clear hook:** inside a git repo, merges a `SessionStart` hook (matcher `clear`, command `"${PRSTK_BIN:-prstk}" handoff --hook`) into the main checkout's `.claude/settings.json`, creating `.claude/` and the file if missing. Every other key and hook is preserved (existing keys are re-sorted alphabetically, so the first setup can produce a noisy diff in a committed file); it writes atomically with 2-space indent and a trailing newline. If any `SessionStart` hook command in that file already contains `handoff --hook` the file is left alone (`✓ clear hook  already in <path>`), so re-running never duplicates it; otherwise `✓ clear hook  added to <path> (commit it so it's reviewable)`. A hook already in the user's settings doesn't stop the project one being added. A `settings.json` that isn't valid JSON (or has `hooks`/`SessionStart` of the wrong type) is never overwritten: setup prints `✗ clear hook  <path> is not valid JSON; fix it or add the hook by hand` with the snippet and counts it as a problem (exit 1). Outside a repo the step is skipped. `${PRSTK_BIN:-prstk}` is expanded by the shell when the hook fires, so a dev binary runs when `PRSTK_BIN` is set. **Warnings only:** agent teams not enabled (never edits `settings.json`), an active initiative whose running agents keep their loaded definitions. Ends with the reminder to run `claude --add-dir ~/.pr-plans` in a fresh session. Exit 1 only if an agent file was refused or a write failed. |
| `prstk doctor` | Checks `git`, `gh` installed; `gh auth status`; base branch exists on remote; agent-teams flag set in env or `~/.claude/settings.json`. One `agents` line per installed definition in `~/.claude/agents`: missing fails (`run prstk setup`); a marked copy equal to the embedded one passes; a differing marked copy, or an unmarked regular file, only warns; a symlink passes as `linked to <target>` plus a warning if the target's content differs from the embedded copy. Always prints `playwright` (`npx` on PATH, and the pinned Chromium revision in Playwright's browser cache, with the install command if absent) and `vhs` lines; a missing capture tool warns and never fails doctor. A `gh attach` line checks that `gh pr comment` has `--attach`: `✓ gh attach      pr comment --attach available`; when it doesn't, it fails (`gh has no --attach; upgrade to gh 2.107.0 or later to publish evidence`) if a live PR of the current initiative has an evidence level and `evidence_publish` isn't false, and otherwise only warns. `prstk`: the binary on PATH, or `PRSTK_BIN=<path>` (fails if `PRSTK_BIN` is set but relative, missing or not executable). Last line: `clear hook` (warning only, never fails doctor): `✓ clear hook  <path>` when the project's `.claude/settings.json` or `.claude/settings.local.json`, or `~/.claude/settings.json`, has a `SessionStart` hook whose command contains `handoff --hook`, else `⚠ clear hook  not installed; run prstk setup`. |
| `prstk handoff [--file <path>] \| --print \| --hook` | The handoff to a fresh director session, so a long planning conversation isn't re-read on every later call. **Write** (default): applies the gate and writes `<initiative>/HANDOFF.md` atomically (a state summary: PRs with status, worker and verdict; what waits on the human; what `next` lists; the `## Director notes` copied verbatim from `--file`; the files to read first) and appends a `handoff` LOG entry. The gate refuses while any open PR has a worker recorded or a slot-holding status, when every PR is merged or abandoned, or at any time other than the two allowed points (an epic has a third, `prstk epic handoff`; see Epics): **planning** (no PR started, validation clean) and **waiting** (every open PR is `awaiting-you`, `prstk next` lists nothing, and a `ready` LOG entry follows the latest `handoff` entry, i.e. right before the human's merges). There is deliberately no flag, environment variable or config key to bypass the gate: a bypass would let the director hand off mid-wave and lose live workers' context; the only way to a handoff is to reach a point. **`--print`:** read-only (no lock, no write, no LOG entry, no gate): the live state, the saved director notes and a staleness line. **`--hook`:** the `SessionStart` hook entry point (installed by `prstk setup`, matcher `clear`): reads the hook JSON on stdin, records `session_id` in PLAN.md `sessions`, and prints `prstk: resuming initiative <name> from a handoff` plus the `--print` view, which Claude Code adds to the new session's context. It always exits 0 and prints nothing outside an initiative or in a worker session. The human types `/clear` (the director can't); see the director definition's `## Handing off`. In an epic phase, `--hook` may load the epic handoff instead, and the phase view ends with an epic summary (see Epics). |
| `prstk teardown` | Refuses unless every PR is `merged` or `abandoned` and every worktree is clean. Also refuses if `_archive/<initiative>` already exists (dir or file). Appends the teardown LOG entry, regenerates PLAN.md and board.html, removes the worktrees, deletes `.lock`, `.prstk.log` and the empty `worktrees/`, then moves the initiative dir to `_archive/<initiative>/` with a single rename and clears `current`. If any step fails the initiative stays where it was, and re-running teardown completes it. For a phase whose anchor has a next phase, it also refuses while an open root PR of that phase still has the anchor's branch as its GitHub base. |

### Stack nav block (in every PR body)

```markdown
<!-- prstk:stack:begin -->
**Stack** (pokemon-api)
- #101 01 scaffold ✅ merged
- #102 02 db layer
  - **#103 03 read endpoints ← this PR**
    - #105 05 write endpoints
  - #104 04 types endpoints
- #106 06 middleware
<!-- prstk:stack:end -->
```

### Usage block (in every PR body)

```markdown
<!-- prstk:usage:begin -->
<details><summary>Token usage (est.): 3.19M tokens (3.10M cached) · $5.20</summary>

| | Input | Cache write | Cache read | Output | Est. cost |
|---|---|---|---|---|---|
| Director | 40 | 15.0k | 2.00M | 4.0k | $1.50 |
| Worker w-03 | 60 | 50.0k | 1.00M | 20.0k | $3.60 |
| **Total** | **110** | **66.0k** | **3.10M** | **24.5k** | **$5.20** |

As of 2026-11-19 16:02. Estimated from Claude Code transcripts; director tokens are attributed by the prstk commands that named this PR.
</details>
<!-- prstk:usage:end -->
```

The block shows one PR's numbers from `usage.json`: the director's rows, one row per worker (fix workers included), and the total. It sits after the stack-nav block, collapsed in a `<details>`. The summary's token total keeps cache reads and states them inline (`3.19M tokens (3.10M cached)`; omitted when there are none), matching the board strip. A total with an unpriced model reads `≥ $X (partial)`.

- **When it is written.** Wherever prstk writes or edits a PR body: `open` (creating the PR, and the edit of all open PRs), `ready` (best effort, so the reviewer sees the worker's final numbers), and `merged` (the other open PRs). All go through one path that replaces the nav and usage blocks together in a single `gh pr edit --body`, and make no call when the body is unchanged. Only the text between the markers is replaced; a body without the markers gets the block appended at the end.
- **Fresh numbers.** `regenerate` refreshes `usage.json` after a command's work, but bodies are built during it. So the body path refreshes `usage.json` itself right before building (the same refresh `regenerate` does, at most once per command) and reads the result. If `usage.json` is unreadable, the previous block is left alone.
- **Frozen between edits.** prstk makes no extra GitHub calls to refresh it; between body edits the block shows its "As of" time. A merged PR's body is not edited again, so its block keeps the numbers from its last update.
- **No usage yet.** A PR with no usage gets no block; an existing block is left in place.
- **`usage_publish: false`.** No block is added, and the next body update of each PR removes an existing one. Turn it off in a public repo. A failed edit is reported like a failed nav edit: `open` and `merged` exit non-zero with the state change already saved, `ready` appends a warning.

---

## 9. Validation rules

Errors:
- Duplicate ids; id doesn't match directory prefix
- `parent` references a missing PR
- Cycle in parent chain
- `conflicts_with` references a missing PR, or isn't symmetric
- Unknown status
- `blocked` without `blocked_reason`
- PR past `planned` while not *ready* at time of start (child ahead of parent per §5 rules)
- PR `merged` while its parent isn't `merged`
- Non-abandoned PR whose parent is `abandoned` (needs re-plan)
- Slot-holding PR count > `max_workers`
- Status ≥ `director-review` with `pr_number` unset
- Missing `spec.md` or `notes.md`
- In an epic phase, the slot cap is the epic's, counted across its active phases

Epic rules (`prstk epic validate`; the anchor rules also run inside a phase's `prstk validate`). Errors:
- Phases not contiguous from 1
- A phase's initiative exists neither as an active initiative nor under `_archive/`
- A phase's PLAN.md `epic` or `phase` doesn't match EPIC.md
- A phase n ≥ 2 has an anchor that isn't a PR of phase n-1, or is abandoned
- A phase n ≥ 2 has no anchor but one of its PRs has started
- A phase's PLAN.md names an epic whose EPIC.md is missing or doesn't list it (scheduling and `assign` also fail closed)

Epic warnings: a phase n ≥ 2 with no anchor yet (nothing started); a phase that is stale (`phase <n> is stale since … (<reason>); revise its specs, then prstk epic reviewed <n>`).

Warnings:
- Status unchanged for > 2h in a slot-holding status
- `notes.md` Description empty at `director-review`
- `evidence` is set but the spec has no non-empty `## Evidence` section (an HTML comment alone counts as empty)

(`evidence` other than empty, `screenshots` or `video` is an error.)

---

## 10. Live board

`prstk board --serve` — the reviewer runs this in a terminal tab. The director does not start it.

- Go `net/http`, HTML/JS/CSS via `embed`. No external Go deps beyond YAML parsing.
- **Change detection:** poll mtimes of all plan files once per second (not fsnotify — no recursive watch, editors save via rename).
- **Push:** Server-Sent Events; client re-fetches JSON and re-renders in place (no full reload, keeps scroll).
- **Index page:** every active initiative under `~/.pr-plans/` (skip `_archive`).
- Port defaults to 7777; if taken, fail with a clear message.
- Static `board.html` (meta refresh 10s) is still written on every validate as a fallback.

### Layout

- **Slot bar:** `Slot 1: worker-1 → 03 (in-progress, 40m)` · `Slot 2: idle`
- **Columns:** Planned · Ready · In Progress · Director Review · Awaiting You · Merged
  - `changes-requested` and `fixing` show in In Progress with a tag; `fix-pending` shows in Ready with a tag
- **Swimlanes:** one per root-to-leaf path; a PR appears in the first lane that contains it. Lanes after the first are labeled by where they branch ("off 02").
- **Card:** id, title, PR link, parent id, Opus badge (only if opus), blocked badge (reason on hover), time in current status. A PR with audit evidence also shows a badge, `📷 <steps with an after>/<steps>` (`🎬` when any capture is video), or `📷 needs before` when the level is set and nothing was captured before. Under the subtitle, a small before→after strip of step 1 (images only; the static `board.html` shows only the badge).
- **Usage strip** (first thing under the header, when `usage.json` is usable): `22.5M tokens (21.7M cache reads) · $38.10 est. — director 11.4M (11.1M cached, $29.70) · workers 11.1M (10.6M cached, $8.40) · overhead 1.2M (1.0M cached)`, then "updated <relative time> ago" on the right. It wraps on narrow screens. The numbers come from `usage.json` and are as old as the last prstk command, so the strip shows when it was refreshed and never calls itself live. Every token total keeps cache reads and states them inline, so a big number explains itself (the cache-read part is omitted when there are none). Overhead (director usage no PR claimed) is already inside the director figure; it is shown only when non-empty. A count of collector warnings shows when there are any. A cost that leaves out an unpriced model reads `≥ $X` (the total adds "(partial)"), with a tooltip naming the models. A bucket with nothing counted shows `—`, not zeros.
- **Usage badge** (card): `1.37M (1.28M cached) · $0.65`, quieter than the evidence badge and the status tag (outlined, muted). The tooltip has the director and worker split, each with its cache reads. A PR with no usage yet has no badge.
- **Stack tree:** Mermaid diagram (from CDN), nodes colored by status.
- Clicking a card (or a PR id in the slot bar) opens that PR's detail page; the header links to the initiative log.

### Detail and log views

Read-only, live-updating over the same SSE stream (a page re-fetches when an event names its initiative or `*`).

| Route | Serves |
|---|---|
| `GET /i/{repo}/{name}/pr/{id}/` | PR detail page (`/pr/{id}` redirects here) |
| `GET /i/{repo}/{name}/log/` | initiative log page (`/log` redirects here) |
| `GET /api/i/{repo}/{name}/pr/{id}` | `render.PRDetail` JSON |
| `GET /api/i/{repo}/{name}/log` | `[]render.LogEntry` JSON, file order (oldest first) |
| `GET /i/{repo}/{name}/pr/{id}/evidence/{phase}/{file}` | one evidence capture (`phase` is `before` or `after`) |
| `GET /i/{repo}/{name}/pr/{id}/evidence/script` | the registered capture script, as `text/plain` |

- **PR page:** frontmatter facts (status, reason, parent, branch, worker, model, GitHub link), then collapsible sections: Spec (body up to `## Review: Director`), Director review (one block per `###` round), the reviewer's feedback, **Evidence** (when the PR has any, above the worker notes), Worker notes (`notes.md`), and the log entries that mention the PR.
- **Usage section** (after Evidence, before Worker notes; only when the PR has usage): a table with rows **Director**, one per worker (sorted by name, fix workers such as `w-03b` included) and **Total**, and columns input, cache write (5m + 1h), cache read, output, total, est. cost. A row with nothing counted (a PR with only worker tokens has no director row data, and the reverse) shows dashes. Under it, a per-model breakdown of the total (models without a price are marked), a line naming any unpriced model, and the note "Estimated from Claude Code transcripts; director tokens are attributed to a PR by the prstk commands that named it."
- **Usage data:** `render.Board.Usage` (`*BoardUsage`: total, director, workers, overhead, `updated_at`, warnings), `render.Card.Usage` (`*CardUsage`: total plus the director/worker split) and `render.PRDetail.Usage` (`*DetailUsage`: rows, models, unpriced), each `omitempty`. Every figure (`UsageFigure`) carries its text already formatted with `usage.FormatTokens` and `usage.FormatUSD`, including `cache_read_text` for the cache-read part of its total, so the page has one number format. They are built from one `usage.Load` of the initiative's `usage.json` per board or detail build; the page never reads transcripts. A missing, malformed or future-version file (or one with nothing counted) leaves `usage` out everywhere, with no empty boxes and no error on the page. The static `board.html` and archived initiatives (which keep their `usage.json`) show the same strip, badges and sections; an archive without a `usage.json`, and legacy single-file archives, show nothing.
- **Evidence section:** one row per step: a caption, then the before and after side by side (stacked on narrow screens). Images open full size in a new tab, videos play inline with controls. Each shows its short commit and capture time. Superseded after captures sit in a collapsed "earlier after captures" block, and there is a "View capture script" link. `render.PRDetail` carries it as `evidence` (level, script, and per-step before/after/earlier), `render.Card` as a count summary plus the step 1 thumbnails; URLs are relative to the page base so the same JSON works live and archived.
- **Evidence files:** served only from the loaded manifest. `{phase}` must be `before` or `after`, and `{file}` must equal a manifest item's stored file name in that phase. The URL value is a lookup key and is never joined into a path; the served path is always built from the loaded PR, must be a regular file (no symlinks) inside the PR's `evidence/`, and gets a Content-Type from an extension allowlist. Responses set `X-Content-Type-Options: nosniff`, a restrictive `Content-Security-Policy`, and `Cache-Control: no-cache`, and support range requests so videos can seek. Anything else is a 404 with no filesystem detail.
- **Live refresh:** a change to a PR's `evidence.json`, or to the initiative's `usage.json`, triggers the same SSE event as any plan file, so cards, the usage strip and detail pages update as captures arrive and usage refreshes.
- **Log page:** every LOG.md entry, filterable by type and PR (`?type=review&pr=03`, plus `order=newest`). An entry starts at a `## <yyyy-mm-dd hh:mm> · <type> · <by>` line. It mentions a PR when the PR's id appears as a whole token (`03` matches in "on 03." but not in `103`, `2026-11-03`, `v-03` or `03-slug`).
- **Path parameters:** `{repo}` and `{name}` must be safe directory names and load as an initiative; `{id}` must equal the id of one of its loaded PRs. Anything else is a 404. Files are read only through paths of the loaded initiative.
- **Untrusted markdown:** specs, notes and log entries are rendered in the browser only through `DOMPurify.sanitize(marked.parse(...))` (pinned versions from cdn.jsdelivr.net, with SRI). Every other field is inserted as text, never as HTML.

### Epics

The index lists each epic once, with its phase count, merged/total and epic-wide slots, and nests its active phases under it. `GET /e/<repo>/<slug>/` is the epic page, with JSON at `/api/e/<repo>/<slug>` and the epic list at `/api/epics`. A phase board's header links back to its epic page. Details are under Epics.

### Archived initiatives

Teardown (§8) moves a finished initiative to `<repo>/_archive/<dir>/`. The board browses these read-only, with no SSE and no write routes. Older teardowns left a single `_archive/<dir>.md` (PLAN plus LOG), and those open too.

- **Index:** below the active list, an "Archived" section lists every `_archive/<dir>/` that has a loadable `PLAN.md` and every legacy `_archive/*.md`, across all repos, newest first by the date prefix of the directory name. `GET /api/archives` returns `[{key, initiative, repo, dir, prs, legacy}]`. It is a sibling of `/api/initiatives`, which keeps its array shape. Teardown removes the initiative from the active list in the same step, so the existing `*` event refreshes the index.

| Route | Serves |
|---|---|
| `GET /a/{repo}/{name}/` | archived board (`/a/{repo}/{name}` redirects here) |
| `GET /a/{repo}/{name}/pr/{id}/` | archived PR detail |
| `GET /a/{repo}/{name}/pr/{id}/evidence/{phase}/{file}`, `.../evidence/script` | archived evidence captures and script, same checks as live |
| `GET /a/{repo}/{name}/log/` | archived log |
| `GET /a/{repo}/legacy/{file}` | legacy `.md` archive, rendered as sanitized markdown |
| `GET /api/a/{repo}/{name}`, `.../pr/{id}`, `.../log` | the same JSON as `/api/i/...` |
| `GET /api/legacy/{repo}/{file}` | `{key, initiative, repo, dir, file, body}`; frontmatter stripped |

- **Read-only pages:** `PageOpts.ReadOnly` hides the live indicator and opens no `EventSource`. The slot bar and "next" list are not shown. Links stay under `/a/{repo}/{name}/`.
- **Validation:** same rules as the active routes, rooted at `_archive`. `{repo}` and `{name}` must be safe directory names, and the archive must be a real directory (not a symlink) that loads as an initiative; `{id}` must equal a loaded PR's id. `{file}` must equal the name of a regular `*.md` file found by listing `_archive`. Anything else is a 404. Active initiatives are not served under `/a/`, nor archived ones under `/i/`.
- **Untrusted content:** archived markdown goes through the same `DOMPurify.sanitize(marked.parse(...))` path as live content, and Mermaid runs with `securityLevel: "strict"`.

---

## 11. Agent definitions (written after the CLI)

Embedded in the `prstk` binary (root package `prstk`, `embed.go`; the repo's `agents/*.md` stay the single source) and installed into `~/.claude/agents/` by `prstk setup` (§8), so `go install …@latest && prstk setup` upgrades them with the CLI. Installed copies carry a marker line after the frontmatter; `prstk doctor` warns when one is out of date with the binary. Developers can `prstk setup --link <clone>` to symlink the repo's files instead.

- `prstk-director.md` — model: opus. Planning heuristics (schema/migrations first; interfaces before implementations; short chains; no two-parent PRs; flag risky PRs `model: opus`), full lifecycle (§6), review standards, the rule that plan changes go into files, never merges/force-pushes. Asks the human for the base branch at init.
- `prstk-worker.md` — model: sonnet. Work only in assigned worktree; read `spec.md` first; stay inside `## Owns`; message the director (not other workers) for scope/interface changes; commit and push own branch, never force; fill `notes.md` for a cold-start successor; report "done" only when Definition of done is met.

---

## 12. Pilot: `sample_proj`

Gin + SQLite Pokémon API. SQLite driver: **`modernc.org/sqlite`** (pure Go, no cgo — every fresh worktree builds without a C toolchain).

Prereq: `sample_proj` is a GitHub repo with an initial commit on `develop`, and `develop` is the default branch.

```
develop
└─ 01 scaffold
   ├─ 02 db layer        (model: opus)
   │  ├─ 03 read endpoints
   │  │  └─ 05 write endpoints
   │  └─ 04 types endpoints
   └─ 06 middleware      (conflicts_with: 02)
```

| PR | Scope | Parent |
|---|---|---|
| 01 scaffold | `go mod`, Gin server, `/health`, config, Makefile | develop |
| 02 db layer | SQLite connection, migrations, schema (`pokemon`, `types`, `pokemon_types`), seed ~20 Pokémon, repository interface | 01 |
| 03 read endpoints | `GET /pokemon` (pagination, `?type=` filter), `GET /pokemon/:id` | 02 |
| 04 types endpoints | `GET /types`, `GET /types/:name/pokemon` | 02 |
| 05 write endpoints | `POST` / `PUT` / `DELETE /pokemon` with validation | 03 |
| 06 middleware | Request logging, panic recovery, request IDs | 01 |

Exercises: a 4-deep chain, two sets of parallel siblings, `conflicts_with`, the `model` field, propagation through multiple descendants, and merge-time retargeting.

---

## 13. Build order

Each step testable before the next. Tests use temp git repos; `gh` behind an interface so it can be faked.

1. Plan model: load/parse PLAN.md, spec frontmatter, notes; write frontmatter atomically; locking
2. `init`, `use`, `add`, `validate`, `next`, `show`, `status`
3. Git/gh commands: `assign`, `open`, `ready`, `propagate`, `merged`
4. Generated blocks: PLAN.md block, stack nav, `board.html`
5. `board --serve`
6. `doctor`, `teardown`
7. Agent definitions (§11)
8. Run the pilot

---

## 14. Open items to verify before/while building

- **Agent teams specifics:** how a teammate's model is set, and how its working directory is set (third-party writeups disagree on whether teams use worktrees; `prstk` creates them regardless, but the worker must start in its worktree). Check the current Claude Code docs.
- **`gh` comment reviews on your own PR:** confirm `gh pr review --comment` works on PRs authored by the same account.
- **YAML library:** pick one that round-trips frontmatter without reordering fields (e.g. `gopkg.in/yaml.v3` with `yaml.Node`).
