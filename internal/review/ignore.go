package review

import (
	"context"
	"path/filepath"
	"slices"

	"github.com/chancez/gr/internal/ignore"
)

// IgnoreFile is the repository's ignore file, at the top of the worktree.
const IgnoreFile = ".grignore"

// ignoreAttributes are the attributes that mark a file ignored when set or true, as GitHub's
// linguist reads them.
var ignoreAttributes = []string{"linguist-generated", "linguist-vendored"}

// Ignore matches the files a review leaves collapsed. The zero Ignore matches none.
type Ignore struct {
	patterns *ignore.Matcher
	// attributed are the paths .gitattributes marks generated or vendored.
	attributed map[string]bool
}

// Match reports whether the file at path is ignored: as the ignore files' patterns say, or, where
// none matches, as .gitattributes does.
func (i Ignore) Match(path string) bool {
	if ignored, matched := i.patterns.Decide(path); matched {
		return ignored
	}
	return i.attributed[path]
}

// Ignored reads what a review leaves collapsed, of paths: the files .gitattributes at head marks
// linguist-generated or linguist-vendored, and those the ignore files match, as gitignore's syntax.
// The ignore files are the global file, then the worktree's IgnoreFile, then info/grignore in the
// git directory, for patterns of one's own. A later file's patterns override an earlier's, and
// any pattern overrides the attributes, so "!" can re-include a generated file. The ignore files
// are read as they are on disk, so an edit applies on the next read.
func (s *Service) Ignored(ctx context.Context, head string, paths []string) (Ignore, error) {
	common, err := s.git.CommonDir(ctx)
	if err != nil {
		return Ignore{}, err
	}
	files := []string{filepath.Join(s.git.Dir, IgnoreFile), filepath.Join(common, "info", "grignore")}
	if s.globalIgnore != "" {
		files = append([]string{s.globalIgnore}, files...)
	}
	patterns, err := ignore.Load(files...)
	if err != nil {
		return Ignore{}, err
	}
	// The commit message is no file for git to ask about, and never ignored.
	paths = slices.DeleteFunc(slices.Clone(paths), func(p string) bool { return p == CommitMsgPath })
	attrs, err := s.git.Attributes(ctx, head, paths, ignoreAttributes...)
	if err != nil {
		return Ignore{}, err
	}
	attributed := map[string]bool{}
	for path, values := range attrs {
		for _, v := range values {
			if v == "set" || v == "true" {
				attributed[path] = true
			}
		}
	}
	return Ignore{
		patterns:   patterns,
		attributed: attributed,
	}, nil
}
