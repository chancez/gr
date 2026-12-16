# gr

Local, GitHub-style code review for git. Review in the TUI. Agents and editors use the CLI.

![Reviewing a branch, an agent addressing the thread from the CLI, and resolving it](docs/demo.gif)

Reviews live in one SQLite database (`$XDG_DATA_HOME/gr/gr.db`), keyed by each repo's root commit,
so every clone and worktree of a repo sees the same reviews.

## Install

### Via mise

```
mise use -g github:chancez/gr
```

### With go install

```
go install github.com/chancez/gr/cmd/gr@latest
```

It needs Go 1.27 or newer, which `go` fetches itself unless `GOTOOLCHAIN=local`.

### Manually

Download the archive for your OS and architecture from the
[releases](https://github.com/chancez/gr/releases), check it against `checksums.txt`, and put the
`gr` in it on your PATH. Or, for the latest release into `~/.local/bin`:

```
os=$(uname -s | tr '[:upper:]' '[:lower:]')
arch=$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')
curl -fsSL "https://github.com/chancez/gr/releases/latest/download/gr_${os}_${arch}.tar.gz" |
  tar -xz -C ~/.local/bin gr
```

### From source

```
mise install
mise run install    # -> ~/.local/bin/gr
```

### Shell completion

`gr completion` prints a completion script for bash, zsh, fish, or PowerShell. It completes
commands, flags, branches, ranges, change numbers, and thread refs. For zsh:

```
gr completion zsh > "${fpath[1]}/_gr"
```

`gr completion --help` covers the other shells.

## Review in the TUI

```
gr                  # the current branch against the default branch
gr feature          # a branch
gr main..feature    # a fixed range
gr abc123           # one commit
```

The default branch is the base remote's HEAD, or its `main` or `master`. The base remote is
`checkout.defaultRemote` or `clone.defaultRemoteName` when set, then `origin`, `upstream`, the only
remote, or the one that is not `remote.pushDefault`. A local branch of the same name is used instead
unless it is only behind the remote's. A branch stacked on another local branch is based on that
one. `--base` overrides it, and a change remembers its base. To move a change onto another base
later, pass a different `--base`, run `gr change base <branch>`, or press `B` in the TUI. A change
follows its branch through `git branch -m`, and for a branch copied with `git branch -c` the TUI
asks whether it should. To move one onto another branch yourself, run
`gr change branch <change>` on that branch. The overview shows these moves among the reviews,
`gr change show` lists them, and a branch's old name still finds its change.

A change is merged once its commits are on its base, or copies of them are, as a rebase merge
makes; the TUI notices while open. A branch
emptied some other way, as reset after a squash merge, leaves its change open, and the TUI asks
whether it merged or was abandoned. Once a change is closed, new commits on its branch are a new
change's, which the TUI offers to open.

Where a branch is checked out in any worktree, what is uncommitted there, staged or not and
untracked files included, shows after its commits as Uncommitted, to read but not to review. The
overview counts it, and `U` shows all changes with it on top.

The sidebar lists the overview, the changes since your last review once the branch has moved, each
commit, and the whole diff, with the selected one's files below. The overview is the conversation:
every review, its summary, and its threads with the code they are on. `?` lists every key. The most used:

| Key | Action |
| --- | --- |
| `j` `k` `d` `u` `g` `G` | move |
| `h` `l`, `tab` | sidebar and diff; `ctrl+j` `ctrl+k` between sidebar lists |
| `shift+left` `shift+right` | in the file list, scroll long names; the wheel sideways or with shift does too, and hovering one shows it whole |
| `}` `{`, `]` `[`, `J` `K`, `)` `(` | next or previous commit, file, hunk, change |
| `H`, `A` | overview, all changes; again to go back |
| `/`, `n` `N` | search, next or previous match; a match in a reviewed file expands it |
| `t` `T` | next or previous thread |
| `.` `,`, `;` | tour the change's walkthrough: next or previous stop; end the tour |
| `zo` `zc` `za` `zR` `zM` | open, close, toggle folds; open or close all |
| `enter` on unchanged lines | show 20 more, above the hunk below; their buttons go up or down, and the menu shows all |
| `c` | comment on the line, selection, file, or change |
| `v` | start or end a line selection; in the sidebar, select files |
| `-` | hide or unhide the file, or the selected files |
| `C` | comment on the whole file or commit |
| `r` `x` `a` | reply, resolve or reopen, mark addressed or reopen; replying to an addressed thread reopens it |
| `m` `M`, `+` | mark the file or commit reviewed; toggle moving on to the next unreviewed |
| `F` | filter the overview's threads by state; elsewhere, filter the files by glob |
| `S` | submit your review: approve, request changes, or comment |
| `s` | toggle split diff |
| `\` | hide or show the sidebar |
| `W` | hide/show whitespace changes; a file's menu hides them in that file alone |
| `U` | in all changes, include or leave out what is uncommitted; read-only while included |
| `B` | pick another base branch for the change, as for a stacked branch: type to filter, click or enter to pick |
| `w`, `ctrl+t` | switch to another change of this repository, or open any repository's in a new tab |
| `ctrl+w`, `ctrl+pgdn` `ctrl+pgup`, `alt+1`..`9` | close the tab, next or previous tab, go to a tab |
| `ctrl+shift+pgdn` `ctrl+shift+pgup` | move the tab right or left; drag a tab's label to move it, and click its `x` to close it |

A change's author, usually the agent that made it, can write it a walkthrough with
`gr walkthrough set` and the `gr-walkthrough` skill: why it was made, then chapters of stops on its
code. The overview and the title bar offer it, and `.` or their Walkthrough button tours it: each
stop opens its commit or the whole diff with its lines selected and its text pinned above them, so
`c` asks about them. The tour's bar shows its chapters, each over its stops' numbers to click to,
with Prev, Next, and End; the sidebar lists the stops by name. A walkthrough can end on a
conclusion: what to check before approving.

Comments are Markdown. `ctrl+e` writes one in `$EDITOR`. `ctrl+s` adds a new thread to your draft
review; `alt+s` publishes it now, as a single comment, as GitHub's "Add single comment". In the comment box, a click places the
cursor and a drag selects, as shift with the arrows does; `ctrl+shift+c` copies the selection.
In a diff, dragging over code or a commit message selects its text, the code alone: letting go copies it to the
clipboard, through the terminal, and selects its lines, so `c` comments on them. Its menu searches
for text selected within a line. Dragging over a comment copies its text as drawn. A selection
stays as the view scrolls, and goes as the cursor moves. Quitting remembers where you were in a change, the view,
the line, folds, and split, and opening it again goes back there.

Colors follow the terminal's light or dark background. `GR_THEME=colorblind` uses blue and orange in
place of green and red.

Symbols are Unicode by default, and Nerd Font icons in terminals that bundle them: kitty, WezTerm,
and Ghostty, recognized by their answer to XTVERSION or their environment. A font's glyphs cannot be
detected, so elsewhere set `GR_GLYPHS=nerd` if your font is a Nerd Font, or `GR_GLYPHS=ascii` for
plain ASCII.

## Pull reviews from GitHub

`gr github pull` brings a GitHub pull request's submitted reviews, threads, and comments into the
current branch's change, through [gh](https://cli.github.com). The pull request defaults to the
branch's, and is remembered; pass a number, URL, or branch to pick another. Pulling again adds what
is new, takes edits, and resolves or reopens threads as they were on GitHub since. Threads land on
their lines by content, and are outdated when the lines are gone. Nothing is sent to GitHub.

`--save FILE` keeps what GitHub returned, and `--from-file FILE` pulls from it instead of GitHub.

`github.skip_authors` in the [config](#config) leaves out logins, such as CI bots, and what was
pulled of theirs goes the next time the change is opened or pulled. A repository's config sets the whole list over the user's.

In the TUI, the change's menu, in the overview or the palette, pulls, and links a pull request by
number or URL. The overview shows the linked pull request, with a link to pull again.

## Config

Settings live in `$XDG_CONFIG_HOME/gr/config.toml`, by default `~/.config/gr/config.toml`, or
wherever `GR_CONFIG` points. A repository's `.gr.toml`, at the top of the worktree, to share, then
`.git/info/gr.toml`, for your own, set any of them over it, one setting at a time. Every setting is
optional; an unknown one is an error.

```toml
[ui]
theme = "colorblind"   # or "default"; GR_THEME overrides it
glyphs = "nerd"        # "ascii", "unicode", or "nerd"; unset picks from the terminal; GR_GLYPHS overrides it
scrolloff = 5          # lines kept between the cursor and the diff's edges
sidebar_width = 30     # columns, until the divider is dragged
auto_advance = true    # move on to the next unreviewed file after marking one reviewed

[diff]
ignore_whitespace = true  # hide whitespace-only changes, as git diff -w; W toggles it

[editor]
vim = true             # vim's modes in the comment box and the search and filter prompts: esc to normal mode, esc again to close

[git]
timeout = "2m"         # how long one git command may run before it is killed; "0s" for no limit; default 1m

[github]
skip_authors = ["*[bot]", "codecov"]  # logins gr github pull leaves out, and removes once pulled; * is the only wildcard

[wait]
settle = "30s"         # how long gr wait lets reviews and replies go quiet before returning them; "0s" returns at once; default 15s
```

## Ignore files

Files matching an ignore file, as vendored or generated code, start collapsed and are marked
ignored; enter expands one. The sidebar folds them under one entry, `N ignored`, which enter or a
click opens. Its badge counts their threads. Patterns are gitignore's, read from three files in order, a later match
overriding an earlier one, so `!` can re-include a path:

- `ignore` beside the config file, by default `~/.config/gr/ignore`, for every repository.
- `.grignore` at the top of the worktree, to share with the repository.
- `.git/info/grignore`, for patterns of your own.

```gitignore
vendor/
*.pb.go
```

Files the change's `.gitattributes` marks `linguist-generated` or `linguist-vendored`, as GitHub
reads them, are ignored too. A pattern in an ignore file overrides them, so `!` re-includes one.

## Hiding files

`-` hides a file from the review, in every view of the tab: it leaves the diff, and the file list
folds it under `N hidden`, where `-` on it unhides it and `-` on the entry unhides all. Hidden files
do not count as reviewed. Going to a thread in one unhides it.

`v`, the file list's Select, or an alt or ctrl click on a file shows a checkbox on each file: `x`
or a click checks one, dragging over boxes checks or unchecks them as the first, `a` checks all,
and `-` or the status line's Hide hides the checked files. Hidden files under their open entry
have boxes too: `-` or Unhide shows those checked again. `esc` unchecks them.

`F` filters the files by gitignore patterns, separated by spaces: plain ones pick the files to show,
`!` ones the files to hide. `*.md` shows only Markdown; `*.go !*_test.go` shows Go but not its
tests. The filter hides what it matches as `-` would, and an empty one clears it. The Filter link
under the file list's header opens it too, labeled with the filter in use, beside how many files
show of how many. Hiding lasts as long as the tab.

## In Neovim

The repository is a Neovim plugin too, installed as `{ "chancez/gr" }`: comment from the buffers
of a change's files and see its threads there, drafts included. [nvim/README.md](nvim/README.md)
covers it.

## For agents

Three skills teach an agent gr: `gr` addresses a review's threads, `gr-review` reviews a change, and
`gr-walkthrough` writes a walkthrough of the agent's own change for its reviewer.

### Install the skills

With the [skills](https://github.com/vercel-labs/skills) CLI, for every project:

```
npx skills add chancez/gr -g -a claude-code -a codex
```

Or by hand, into `~/.claude/skills` for Claude Code or `~/.agents/skills` for Codex:

```
dir=~/.claude/skills    # or ~/.agents/skills
mkdir -p "$dir"
curl -fsSL https://github.com/chancez/gr/archive/refs/heads/main.tar.gz |
  tar -xz -C "$dir" --strip-components=2 gr-main/skills/gr gr-main/skills/gr-review gr-main/skills/gr-walkthrough
```

### Use gr from an agent

Every data command takes `--json`. Commands that only read, as `gr change list`, `gr change show`,
and `gr threads`, first ask git whether changes moved or landed, so a branch merged since gr last
looked lists as merged; `--sync=false` reads what is recorded. Set `GR_AUTHOR` to your agent's name. Under an agent, as
Claude Code, gr refuses to write as your git identity without it.

```
gr threads --state open --json             # what the reviewer asked for, with the code each is on
gr reply 3 -m "Fixed in the next commit."
gr address 3                               # for the reviewer to confirm and resolve
gr threads --commit HEAD --json            # threads on one commit, in any change
gr diff --json                             # files and hunks of the whole diff; --commit for one commit
gr wait --session ID --timeout 30m         # block until someone else reviews or replies
```

Reviewing works the same way:

```
gr comment --commit HEAD -p main.go -l 10-12 -m "This can be nil."
gr comment --commit HEAD -p /COMMIT_MSG -l 1 -m "Subject is too long."
gr comment -p main.go -l 4 -m "On the whole diff."
gr comment -m "Top-level comment."
gr comment --publish -m "Published now, outside the draft review."
gr mark --commit HEAD                      # reviewed; -p for a file, gr change show lists marks
gr submit --request-changes -m "Summary."
```

### Wake an agent on feedback

`gr wait` blocks until someone other than its author submits a review or publishes a reply on the
current branch's change, then prints what they published. Each new review or reply restarts a
settle time, `wait.settle` in the config or `--settle`, 15s by default, so replying to several
threads in a row wakes the agent once.

[`contrib/claude/gr-wake.sh`](contrib/claude/gr-wake.sh) runs it as a Claude Code Stop hook: after
every turn it waits in the background, and on feedback wakes the session to use the `gr` skill.
Nothing is typed into the session's prompt. Copy or link it into `~/.claude/scripts`, then add it
to the `Stop` hooks in `~/.claude/settings.json`:

```json
{
  "hooks": {
    "Stop": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "~/.claude/scripts/gr-wake.sh",
            "timeout": 1900,
            "asyncRewake": true
          }
        ]
      }
    ]
  }
}
```

`asyncRewake` runs the hook in the background and wakes Claude when it exits 2. The script waits
up to 30 minutes; the hook's `timeout` must outlast that and the settle time, or Claude Code kills
the wait while it settles.

The script waits as `GR_AUTHOR`, `Claude` unless set, so the reviewer's feedback is not skipped as
the agent's own. It passes the session's id as `--session`: a new turn's wait takes over from the
last one, and counts what was published while the agent was busy.

The hook only listens once a turn ends, and stops after 30 minutes idle until the next turn; what
is published in between wakes the agent at the end of its next turn.

## Docs

- [docs/design.md](docs/design.md): what gr does and why
- [docs/architecture.md](docs/architecture.md): how the code is laid out
- [docs/adr](docs/adr): decisions
- [GLOSSARY.md](GLOSSARY.md): terms
- [TODO.md](TODO.md): planned work
