# 14. Walkthroughs written by the change's author, toured in the TUI

Status: accepted

## Context

A reviewer reading a change file by file sees what changed but not why, nor which parts matter.
codiff's walkthroughs order a diff into chapters of stops, each with prose and the hunks to read.
codiff asks an LLM to write one from the diff alone, so it cannot say what motivated the change,
and its stops point at hunks by position, so any change to the diff invalidates them.

The agent that implemented a change knows its motivation, the alternatives it dropped, and where
the risk is.

## Decision

- **The author writes it.** gr calls no LLM. An agent writes a walkthrough as JSON and hands it to
  `gr walkthrough set`; the `gr-walkthrough` skill says what to put in it. `gr walkthrough schema`
  prints the format.
- **It opens and closes.** A summary of why comes first and a conclusion last: what to check
  before approving, and what is left for later.
- **One per change.** Setting it again replaces it. It records its author and the revision it was
  written on.
- **Stops anchor like threads.** A stop's locations are captured as thread anchors are (ADR 5): a
  commit or the whole diff, a path, a side, lines, and their content. They are checked against the
  latest revision when set, and a bad one fails the whole walkthrough, listed with the others.
- **Stops move when read.** On a later revision, each location is re-anchored with the threads'
  rules each time the walkthrough is read, and not written back. A location that does not move is
  outdated. This keeps walkthroughs out of `Sync`'s write transaction, at the cost of the git work
  on each read, which a handful of stops keeps small.
- **Stored as one document.** Its chapters and stops are a JSON column on a `walkthroughs` row:
  they are only ever read and replaced whole.
- **The TUI tours it.** Each stop opens the commit or diff view its location is in, with the cursor
  on its lines and the stop's text pinned above them. So comments, reviewed marks, and folds work
  in a tour as they do anywhere, and a question about a stop is a thread on its lines.

## Consequences

- A walkthrough is as good as the agent's account of its own work, and can be wrong about it.
- A stop's prose is not re-anchored; after a rewrite it may describe code that has since changed,
  which the revision it was written on shows.
- Export, as markdown for a pull request or a recording, can be built on `gr walkthrough show --json`.
