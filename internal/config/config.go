// Package config reads gr's config files, TOML: the user's at $XDG_CONFIG_HOME/gr/config.toml,
// then a repository's.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// Config is the config file's settings. What the file leaves out is zero, for gr's defaults.
type Config struct {
	UI     UI     `toml:"ui"`
	Diff   Diff   `toml:"diff"`
	Editor Editor `toml:"editor"`
	Git    Git    `toml:"git"`
	GitHub GitHub `toml:"github"`
	Wait   Wait   `toml:"wait"`
}

// Wait is how gr wait waits.
type Wait struct {
	// Settle is how long gr wait lets feedback go quiet before returning it, as "15s", so a reviewer
	// replying to several threads wakes an agent once. Zero returns at once, and unset is gr's
	// default.
	Settle *Duration `toml:"settle"`
}

// GitHub is what gr github pull brings in.
type GitHub struct {
	// SkipAuthors are the logins whose reviews and comments are not pulled, and are removed when
	// the change is opened if they were. A * matches any run of characters and nothing else is
	// special, so "*[bot]" is every bot. Case does not matter, as on GitHub.
	SkipAuthors []string `toml:"skip_authors"`
}

// Git is how gr runs git.
type Git struct {
	// Timeout is how long one git command may run before it is killed, as "30s". Zero is no limit,
	// and unset is gr's default.
	Timeout *Duration `toml:"timeout"`
}

// Duration is a time.Duration written as time.ParseDuration reads it, as "1m30s".
type Duration time.Duration

func (d *Duration) UnmarshalText(text []byte) error {
	v, err := time.ParseDuration(string(text))
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

// Diff is how the TUI's diffs start out; each tab can change them for the session.
type Diff struct {
	// IgnoreWhitespace hides changes that are only whitespace, as git diff -w.
	IgnoreWhitespace bool `toml:"ignore_whitespace"`
}

// Editor is how comments are written in the TUI's comment box.
type Editor struct {
	// Vim edits with vim's modes: the box opens in insert mode, esc goes to normal mode, and esc in
	// normal mode closes the box.
	Vim bool `toml:"vim"`
}

// UI is how the TUI looks and moves.
type UI struct {
	// Theme is a built-in palette: "default" or "colorblind". GR_THEME overrides it.
	Theme string `toml:"theme"`
	// Glyphs are the symbols drawn with: "ascii", "unicode", or "nerd". Empty picks them from the
	// terminal. GR_GLYPHS overrides it.
	Glyphs string `toml:"glyphs"`
	// Scrolloff is how many lines are kept between the cursor and the pane's edges, as in vim.
	Scrolloff *int `toml:"scrolloff"`
	// SidebarWidth is the sidebar's width in columns. Zero sizes it to the terminal.
	SidebarWidth int `toml:"sidebar_width"`
	// AutoAdvance moves on to the next unreviewed file after marking one reviewed, as + toggles.
	AutoAdvance bool `toml:"auto_advance"`
}

// DefaultPath is where the config file is: GR_CONFIG, or gr/config.toml in $XDG_CONFIG_HOME, by
// default ~/.config.
func DefaultPath() (string, error) {
	if p := os.Getenv("GR_CONFIG"); p != "" {
		return p, nil
	}
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "gr", "config.toml"), nil
}

// IgnorePath is the global ignore file, ignore beside the config file, whose patterns apply to
// every repository.
func IgnorePath() (string, error) {
	path, err := DefaultPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(path), "ignore"), nil
}

// RepoFile is a repository's config file, at the top of the worktree, to share with the
// repository.
const RepoFile = ".gr.toml"

// RepoPaths are a repository's config files, in the order they apply: RepoFile at the top of the
// worktree, then info/gr.toml in the git directory, for settings of one's own.
func RepoPaths(worktree, gitCommonDir string) []string {
	return []string{filepath.Join(worktree, RepoFile), filepath.Join(gitCommonDir, "info", "gr.toml")}
}

// Load reads config files in order, a later file's settings over an earlier's. A missing file has
// no settings. A key gr does not know is an error, so a misspelled setting is not silently
// ignored.
func Load(paths ...string) (Config, error) {
	var c Config
	for _, path := range paths {
		if err := load(path, &c); err != nil {
			return Config{}, err
		}
	}
	return c, nil
}

// load reads the file at path over c.
func load(path string, c *Config) error {
	md, err := toml.DecodeFile(path, c)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("config %s: %w", path, err)
	}
	if keys := md.Undecoded(); len(keys) > 0 {
		names := make([]string, len(keys))
		for i, k := range keys {
			names[i] = k.String()
		}
		return fmt.Errorf("config %s: unknown settings %s", path, strings.Join(names, ", "))
	}
	if c.UI.Scrolloff != nil && *c.UI.Scrolloff < 0 {
		return fmt.Errorf("config %s: ui.scrolloff is %d, want 0 or more", path, *c.UI.Scrolloff)
	}
	if c.UI.SidebarWidth < 0 {
		return fmt.Errorf("config %s: ui.sidebar_width is %d, want 0 or more", path, c.UI.SidebarWidth)
	}
	if c.Git.Timeout != nil && *c.Git.Timeout < 0 {
		return fmt.Errorf("config %s: git.timeout is %s, want 0 or more", path, time.Duration(*c.Git.Timeout))
	}
	return nil
}
