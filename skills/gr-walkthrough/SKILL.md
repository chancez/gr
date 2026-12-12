---
name: gr-walkthrough
description: "Write a walkthrough of your change in gr, the local git review tool: a guided tour for its reviewer of why the change was made and where to look, step by step. Use when asked to write, add, or update a walkthrough or tour of a change or branch, or to explain a change for its reviewer."
---

# gr-walkthrough: tour your change for its reviewer

A walkthrough is the story of a change, told by its author. The reviewer steps through its stops
in gr's TUI, each one shown at its lines in the real commit or diff, and comments there. The diff
already shows *what* changed; the walkthrough carries what only you know: the motivation, the
approach, the alternatives dropped, and where a mistake would hurt.

## Before any command

- **Identify yourself.** Set `GR_AUTHOR=Claude` on every command, as for `gr`. Without it gr would
  write as the human's git identity, and refuses to under an agent.
- **Commit first.** Locations are checked against the change's latest revision: the committed
  branch. Run gr from the branch, or pass `--change N`; `--base` once if gr asks for one.

## Steps

1. **Read the change as a reviewer will**: `git log --reverse <base>..` and `git show` each commit.
   Note the order a newcomer should meet the ideas in, which is rarely file order or commit order:
   usually the core data or interface first, then what uses it, then tests and plumbing.
2. **Write the JSON** to a file. `gr walkthrough schema` prints the format.
   - `title`: what the change does. `summary`: why, the approach, and what you considered and
     dropped. This is the reviewer's first screen; make it the motivation, not a file list.
   - `chapters`: two to six, each one part of the story. `stops`: one idea each, titled by the
     idea ("Revisions move with the branch"), with a `body` saying what to notice and why it is
     so.
   - `importance`: `critical` on the stops where a mistake would matter most, `context` on
     background, `normal` for the rest.
   - `locations`: the lines that show the idea, as `commit`, `path`, and `lines` "N-M". Point at
     the few lines that matter rather than a whole file. Prefer the commit that introduced the
     code; leave out `commit` to point at the change's whole diff when several commits built it.
     Lines must be in the diff, as for `gr comment`; use `"side": "old"` for removed lines.
   - Mechanical changes (renames, generated files, lockfiles) get one `context` stop or none.
   - `conclusion`: the tour's last page. What to check before approving, what you left for later
     or out of scope, and known limitations or risks. Say what a reviewer should verify, not a
     recap of the stops.
3. **Set it**: `GR_AUTHOR=Claude gr walkthrough set -F walk.json`. gr lists every bad location at
   once; fix them all and set it again. Setting again replaces the walkthrough, so update it the
   same way after new commits.
4. **Check it reads**: `gr walkthrough show`.

**Done** when the walkthrough is set, every stop's location points at lines that show its idea,
a reviewer who reads only the summary knows why the change exists, and the conclusion says what
is left to check.
