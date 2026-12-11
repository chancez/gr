# 13. Pull reviews from GitHub

Status: accepted

## Context

A change reviewed locally is often a GitHub pull request too, and the reviews people leave there
are worth having beside the local ones. Pushing reviews to GitHub is a separate question: most
local reviews, as between an agent and its user, are not meant for GitHub.

GitHub's comments sit on a pull request's diff at the commit they were made on. A force push can
make that commit unreachable, so it cannot be fetched by its sha.

## Decision

- **Pull only.** `gr github pull` reads a pull request through `gh` and brings its submitted
  reviews, threads, and comments into a change. Nothing is written to GitHub.
- **One GraphQL query, through `gh api`**, as git is run (ADR 2): no token handling, and `gh`'s
  login and hosts apply. The response is the unit: `--save` writes it and `--from-file` reads it
  back, so a pull can be replayed without GitHub. More than 100 of anything is refused rather than
  pulled in part, until paging is added.
- **Pulled objects are linked by GitHub's node ids**, in tables beside the ones they map to, with
  cascading deletes. Pulling again adds what is new and takes edits to bodies. A thread's state
  moves only when its resolution changed on GitHub since the last pull, so a state set locally
  stays until GitHub says otherwise.
- **A GitHub review is a submitted review**: approved, changes requested, and commented map to
  the verdicts, a dismissed review to comment, and the viewer's pending review is skipped. A
  comment on the pull request as a whole is a change thread in a review of its own, as a single
  comment is. Threads and comments are numbered in the order they were written.
- **Authors can be skipped**, by `github.skip_authors` login patterns in the config, with no
  default. What was pulled of a skipped author is removed, through the links, when the change is
  next opened or pulled, without reaching GitHub for the first; a pull brings back an author no
  longer skipped. A skipped author's thread goes with any replies in it.
- **Authors are GitHub accounts**: the login, with its noreply address. A pulled comment is never
  mistaken for one written locally, even by the same person.
- **Threads are placed by content**, as re-anchoring places them (ADR 5): the anchored lines and
  the context before them come from the diff hunk GitHub keeps with the first comment, not from
  git. When those lines are not in the latest revision and it is the pull request's head, GitHub's
  own mapping of the range onto the head is used. Otherwise the thread is outdated.

## Consequences

- Works with commits long gone, and needs nothing fetched but the branch.
- Lines GitHub keeps through an edit to them are kept too, but only while the change's latest
  revision is the pull request's head; on another revision, a thread whose lines changed is
  outdated where GitHub would not say so.
- A comment deleted on GitHub stays here.
- Pushing to GitHub can use the same links to know what came from there and what did not.
