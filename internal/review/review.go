// Package review is gr's domain logic: changes, revisions, reviews, threads, and re-anchoring. The
// CLI and TUI both go through it.
package review

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/chancez/gr/internal/config"
	"github.com/chancez/gr/internal/git"
	"github.com/chancez/gr/internal/store"
)

// CommitMsgPath is the virtual file a commit message is presented as.
const CommitMsgPath = "/COMMIT_MSG"

// Service operates on one repository as one author.
type Service struct {
	store  *store.Store
	git    *git.Repo
	repo   store.Repo
	author store.Author
	// diffs reads diffs and file lists, through a cache.
	diffs Diffs
	// beforeReanchorWrite, if set, runs between re-anchoring's git work and its write transaction.
	beforeReanchorWrite func()
	// beforeThreadWrite, if set, runs between placing a new thread and its write transaction.
	beforeThreadWrite func()
	// stale is set to read changes as recorded, without asking git whether they moved or landed.
	stale bool
	// globalIgnore is the user's ignore file, read before the repository's.
	globalIgnore string
	// globalConfig is the user's config file, read before the repository's.
	globalConfig string
	// trees is the worktrees as last listed, with the stamp of the files they were listed from.
	trees struct {
		sync.Mutex
		files []string
		stamp string
		list  []git.Worktree
	}
}

// SetGlobalIgnore sets the user's ignore file, whose patterns apply to every repository.
func (s *Service) SetGlobalIgnore(path string) { s.globalIgnore = path }

// SetGlobalConfig sets the user's config file, read before the repository's by Config.
func (s *Service) SetGlobalConfig(path string) { s.globalConfig = path }

// Config reads the settings of the user's config file and the repository's, as they are on disk,
// so an edit applies on the next read.
func (s *Service) Config(ctx context.Context) (config.Config, error) {
	common, err := s.git.CommonDir(ctx)
	if err != nil {
		return config.Config{}, err
	}
	paths := config.RepoPaths(s.git.Dir, common)
	if s.globalConfig != "" {
		paths = append([]string{s.globalConfig}, paths...)
	}
	return config.Load(paths...)
}

// ReadRecorded makes the service read changes as the database has them: Sync and MarkLanded look
// at nothing in git, and record nothing. It is for commands that only read, where git's word is not
// wanted or not worth waiting for.
func (s *Service) ReadRecorded() { s.stale = true }

// Open identifies the repository and records where it was last seen.
func Open(ctx context.Context, st *store.Store, g *git.Repo, author store.Author) (*Service, error) {
	if author.Name == "" {
		return nil, errors.New("no author: set git config user.name, GR_AUTHOR, or --author")
	}
	root, err := g.RootCommit(ctx)
	if err != nil {
		return nil, err
	}
	repo, err := st.UpsertRepo(ctx, root, g.Dir)
	if err != nil {
		return nil, err
	}
	return &Service{store: st, git: g, repo: repo, author: author, diffs: NewCachedDiffs(firstLineDiffs{g}, DefaultCacheLines)}, nil
}

// Author is who the service acts as.
func (s *Service) Author() store.Author { return s.author }

// Repo is the repository the service operates on.
func (s *Service) Repo() store.Repo { return s.repo }

// Git is the repository's git handle.
func (s *Service) Git() *git.Repo { return s.git }

// Store is the underlying store.
func (s *Service) Store() *store.Store { return s.store }

// ParseAuthor parses "Name <email>" or a bare name.
func ParseAuthor(s string) store.Author {
	s = strings.TrimSpace(s)
	if name, rest, ok := strings.Cut(s, "<"); ok {
		if email, ok := strings.CutSuffix(strings.TrimSpace(rest), ">"); ok {
			return store.Author{Name: strings.TrimSpace(name), Email: strings.TrimSpace(email)}
		}
	}
	return store.Author{Name: s}
}

// Target is what a change reviews.
type Target struct {
	Kind store.ChangeKind
	// Branch and BaseBranch are set for branch targets.
	Branch     string
	BaseBranch string
	// Stacked is set when BaseBranch was chosen as the branch Branch is stacked on, rather than
	// given or the default branch.
	Stacked bool
	// Base and Head are set for range and commit targets. Base is empty for a root commit.
	Base string
	Head string
}

// ParseTarget interprets a target spec:
//
//   - "" is the current branch
//   - "A..B" is a commit range
//   - a local branch name is that branch
//   - anything else that resolves to a commit is that single commit
//
// base is the base branch for branch targets, defaulting to the open change's base, then the
// repository's default branch.
func (s *Service) ParseTarget(ctx context.Context, spec, base string) (Target, error) {
	if strings.Contains(spec, "...") {
		return Target{}, fmt.Errorf("%q: symmetric ranges are not supported, use A..B", spec)
	}
	if from, to, ok := strings.Cut(spec, ".."); ok {
		baseSHA, err := s.git.ResolveCommit(ctx, from)
		if err != nil {
			return Target{}, err
		}
		headSHA, err := s.git.ResolveCommit(ctx, cmp.Or(to, "HEAD"))
		if err != nil {
			return Target{}, err
		}
		return Target{Kind: store.KindRange, Base: baseSHA, Head: headSHA}, nil
	}
	branch := spec
	if branch == "" {
		var err error
		if branch, err = s.git.CurrentBranch(ctx); err != nil {
			return Target{}, fmt.Errorf("HEAD is not on a branch; name a branch, range, or commit: %w", err)
		}
	}
	isBranch, err := s.git.BranchExists(ctx, branch)
	if err != nil {
		return Target{}, err
	}
	if isBranch {
		if base == "" {
			// An open change already knows its base.
			change, err := s.store.OpenBranchChange(ctx, s.repo.ID, branch)
			switch {
			case err == nil:
				base = change.BaseBranch
			case !errors.Is(err, store.ErrNotFound):
				return Target{}, err
			}
		}
		stacked := false
		if base == "" {
			if base, err = s.git.DefaultBranch(ctx); err != nil {
				return Target{}, err
			}
			// A branch stacked on another, as a pull request on another's branch, is reviewed
			// against its parent, so only its own commits show.
			if base != branch {
				parents, err := s.git.StackParents(ctx, branch, base)
				if err != nil {
					return Target{}, err
				}
				if len(parents) > 0 {
					base, stacked = parents[0], true
				}
			}
		}
		if base == branch {
			return Target{}, fmt.Errorf("branch %s is its own base; pass a different base branch", branch)
		}
		return Target{Kind: store.KindBranch, Branch: branch, BaseBranch: base, Stacked: stacked}, nil
	}
	sha, err := s.git.ResolveCommit(ctx, spec)
	if err != nil {
		return Target{}, fmt.Errorf("%q is not a branch, range, or commit", spec)
	}
	c, err := s.git.ReadCommit(ctx, sha)
	if err != nil {
		return Target{}, err
	}
	parent := ""
	if len(c.Parents) > 0 {
		parent = c.Parents[0]
	}
	return Target{Kind: store.KindCommit, Base: parent, Head: sha}, nil
}

// branchRevision resolves a branch change's current base and head. A branch rebased onto its
// base's upstream, ahead of the local base until pulled, is cut where it was rebased onto. So is
// one stacked on a parent that landed, rebased onto the default branch past the stale parent.
func (s *Service) branchRevision(ctx context.Context, branch, baseBranch string) (base, head string, err error) {
	base, head, _, err = s.cut(ctx, branch, baseBranch)
	return base, head, err
}

// cut is branchRevision, with the branch the base was found on: baseBranch, or the default branch
// when it is nearer.
func (s *Service) cut(ctx context.Context, branch, baseBranch string) (base, head, onto string, err error) {
	if head, err = s.git.ResolveCommit(ctx, "refs/heads/"+branch); err != nil {
		return "", "", "", err
	}
	refs := s.cutRefs(ctx, baseBranch)
	// A base branch deleted, as once it lands, leaves the default branch to cut at.
	if _, err := s.git.ResolveCommit(ctx, refs[0].ref); err != nil {
		if rest := slices.DeleteFunc(slices.Clone(refs), func(r cutRef) bool { return r.branch == baseBranch }); len(rest) > 0 {
			refs = rest
		}
	}
	if base, err = s.git.MergeBase(ctx, refs[0].ref, head); err != nil {
		return "", "", "", fmt.Errorf("find merge base of %s and %s: %w", refs[0].branch, branch, err)
	}
	onto = refs[0].branch
	for _, r := range refs[1:] {
		mb, err := s.git.MergeBase(ctx, r.ref, head)
		if err != nil || mb == base {
			continue
		}
		if nearer, err := s.git.IsAncestor(ctx, base, mb); err == nil && nearer {
			base, onto = mb, r.branch
		}
	}
	return base, head, onto, nil
}

// baseRefs are what a change's base branch stands for: the branch, then the one it tracks.
func (s *Service) baseRefs(ctx context.Context, baseBranch string) []string {
	refs := []string{baseBranch}
	if upstream := s.git.Upstream(ctx, baseBranch); upstream != "" {
		refs = append(refs, upstream)
	}
	return refs
}

// cutRef is a ref a change may be cut at, and the base branch it stands for.
type cutRef struct {
	ref    string
	branch string
}

// cutRefs are where a change on baseBranch may be cut: its base refs, then the default branch's
// when baseBranch is another.
func (s *Service) cutRefs(ctx context.Context, baseBranch string) []cutRef {
	var refs []cutRef
	for _, ref := range s.baseRefs(ctx, baseBranch) {
		refs = append(refs, cutRef{
			ref:    ref,
			branch: baseBranch,
		})
	}
	if def, err := s.git.DefaultBranch(ctx); err == nil && def != baseBranch {
		for _, ref := range s.baseRefs(ctx, def) {
			refs = append(refs, cutRef{
				ref:    ref,
				branch: def,
			})
		}
	}
	return refs
}

// Tips are where a branch change's branch, and the refs an open one can be cut at, point, to tell
// when any moves: the branch with new work, the base as the branch is merged into it.
type Tips struct {
	Head string
	Base string
	// files are where git keeps the refs read, and stamp is theirs from before they were read.
	files []string
	stamp string
}

// Same reports whether t and o point at the same commits.
func (t Tips) Same(o Tips) bool { return t.Head == o.Head && t.Base == o.Base }

// Unchanged reports whether no ref read for t can have moved since, by stat alone.
func (t Tips) Unchanged() bool { return t.stamp != "" && git.Stamp(t.files) == t.stamp }

// Tips reads change's tips, resolving them all in one process.
func (s *Service) Tips(ctx context.Context, change store.Change) Tips {
	revs := []string{"refs/heads/" + change.Branch}
	if change.State == store.ChangeOpen {
		for _, r := range s.cutRefs(ctx, change.BaseBranch) {
			revs = append(revs, r.ref)
		}
	}
	var t Tips
	if files, err := s.git.RefFiles(ctx, revs); err == nil {
		t.files, t.stamp = files, git.Stamp(files)
	}
	shas, err := s.git.ResolveCommits(ctx, revs)
	if err != nil {
		return Tips{}
	}
	t.Head, t.Base = shas[0], strings.Join(shas[1:], " ")
	return t
}

// EnsureChange finds the open change for a target or creates it, then syncs it. A branch's open
// change found to be merged is marked so, and a new change takes its place.
func (s *Service) EnsureChange(ctx context.Context, t Target) (store.Change, store.Revision, error) {
	base, head := t.Base, t.Head
	if t.Kind == store.KindBranch {
		var err error
		if base, head, err = s.branchRevision(ctx, t.Branch, t.BaseBranch); err != nil {
			return store.Change{}, store.Revision{}, err
		}
	}
	change, err := s.findChange(ctx, s.store, t, base, head)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return store.Change{}, store.Revision{}, err
	}
	if err != nil {
		// Read the title from git before the write transaction, so other writers do not wait on it.
		title := s.defaultTitle(ctx, t, base, head)
		var created bool
		var revision store.Revision
		err := s.store.Tx(ctx, func(tx *store.Tx) error {
			// Another process may have created it meanwhile.
			var err error
			change, err = s.findChange(ctx, tx, t, base, head)
			if err == nil || !errors.Is(err, store.ErrNotFound) {
				return err
			}
			created = true
			change, err = tx.CreateChange(ctx, store.Change{
				RepoID:     s.repo.ID,
				Kind:       t.Kind,
				Branch:     t.Branch,
				BaseBranch: t.BaseBranch,
				Title:      title,
			})
			if err != nil {
				return err
			}
			revision, err = tx.CreateRevision(ctx, change.ID, base, head)
			return err
		})
		if err != nil {
			return store.Change{}, store.Revision{}, err
		}
		if created {
			return change, revision, nil
		}
	}
	synced, revision, err := s.Sync(ctx, change)
	if err != nil {
		return store.Change{}, store.Revision{}, err
	}
	if synced.State != store.ChangeOpen {
		// The branch landed since gr last looked: work on it from here is a new change.
		return s.EnsureChange(ctx, t)
	}
	return synced, revision, nil
}

// changeFinder is a store or a transaction.
type changeFinder interface {
	OpenBranchChange(ctx context.Context, repoID, branch string) (store.Change, error)
	FrozenChange(ctx context.Context, repoID string, kind store.ChangeKind, baseSHA, headSHA string) (store.Change, error)
}

// findChange finds the open change for a target resolved to base and head.
func (s *Service) findChange(ctx context.Context, q changeFinder, t Target, base, head string) (store.Change, error) {
	if t.Kind == store.KindBranch {
		return q.OpenBranchChange(ctx, s.repo.ID, t.Branch)
	}
	return q.FrozenChange(ctx, s.repo.ID, t.Kind, base, head)
}

func (s *Service) defaultTitle(ctx context.Context, t Target, base, head string) string {
	if t.Kind == store.KindBranch {
		return t.Branch
	}
	if t.Kind == store.KindCommit {
		if c, err := s.git.ReadCommit(ctx, head); err == nil {
			return c.Subject()
		}
	}
	return shortSHA(base) + ".." + shortSHA(head)
}

func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// Sync records a new revision if a branch change's head or base has moved, re-anchoring its threads,
// and marks it merged once its commits have landed on the base branch. It returns the change and its
// latest revision. Nothing is written when nothing moved.
func (s *Service) Sync(ctx context.Context, change store.Change) (store.Change, store.Revision, error) {
	return s.syncing(ctx, change, true)
}

// syncing is Sync. With hold, a branch left behind by a rewritten base is cut where it was, as
// BaseRewritten says; without, as when the base has just been moved by hand, it is cut at the base.
func (s *Service) syncing(ctx context.Context, change store.Change, hold bool) (store.Change, store.Revision, error) {
	if s.stale {
		latest, err := s.store.LatestRevision(ctx, change.ID)
		return change, latest, err
	}
	for range syncAttempts {
		synced, rev, err := s.sync(ctx, change, hold)
		if !errors.Is(err, errStale) {
			return synced, rev, err
		}
		slog.Info("another writer changed threads while re-anchoring, retrying", "change", change.Seq)
	}
	return store.Change{}, store.Revision{}, fmt.Errorf("sync change #%d: %w", change.Seq, errStale)
}

// syncAttempts bounds how often Sync redoes re-anchoring that other writers raced.
const syncAttempts = 3

func (s *Service) sync(ctx context.Context, change store.Change, hold bool) (store.Change, store.Revision, error) {
	latest, err := s.store.LatestRevision(ctx, change.ID)
	if err != nil {
		return store.Change{}, store.Revision{}, err
	}
	if change.Kind != store.KindBranch || change.State != store.ChangeOpen {
		return change, latest, nil
	}

	exists, err := s.git.BranchExists(ctx, change.Branch)
	if err != nil {
		return store.Change{}, store.Revision{}, err
	}
	if !exists {
		// A branch deleted after landing is merged. Any other deleted branch keeps its last revision.
		if !s.landed(ctx, change, latest) {
			return change, latest, nil
		}
		return s.markMerged(ctx, change, latest)
	}

	base, head, onto, err := s.cut(ctx, change.Branch, change.BaseBranch)
	if err != nil {
		return store.Change{}, store.Revision{}, err
	}
	if hold && base != latest.BaseSHA && s.baseGone(ctx, change, latest, head) {
		// The base was rewritten under the branch, which has not been rebased onto it: cut where
		// it was, so the base's old commits do not show up as the change's.
		base, onto = latest.BaseSHA, change.BaseBranch
	}
	// A branch rebased past its base onto the default branch is on that now.
	if onto != change.BaseBranch {
		if change, err = s.moveBase(ctx, change, onto, store.Rebased); err != nil {
			return store.Change{}, store.Revision{}, err
		}
	}
	if base == latest.BaseSHA && head == latest.HeadSHA {
		// Nothing moved here, but a rebase merge puts copies on the base, which moves neither.
		if s.landed(ctx, change, latest) {
			return s.markMerged(ctx, change, latest)
		}
		return change, latest, nil
	}
	// Commits on the branch since are a new change's, as gr offers.
	if s.landed(ctx, change, latest) {
		return s.markMerged(ctx, change, latest)
	}
	if base == head && latest.BaseSHA != latest.HeadSHA {
		// The branch has no commits of its own now, and its last ones did not land: squashed, or
		// reset away. Which is the user's to say: see Emptied.
		return change, latest, nil
	}

	// Git runs before the write transaction, so other writers do not wait on it.
	threads, err := s.store.ListThreads(ctx, store.ThreadFilter{ChangeID: change.ID, AllDrafts: true})
	if err != nil {
		return store.Change{}, store.Revision{}, err
	}
	r, err := s.newReanchorer(ctx, base, head)
	if err != nil {
		return store.Change{}, store.Revision{}, err
	}
	moves, err := r.plan(ctx, threads)
	if err != nil {
		return store.Change{}, store.Revision{}, err
	}
	marks, err := s.store.ListChangeMarks(ctx, change.ID)
	if err != nil {
		return store.Change{}, store.Revision{}, err
	}
	carried, err := r.carryMarks(ctx, marks)
	if err != nil {
		return store.Change{}, store.Revision{}, err
	}
	if s.beforeReanchorWrite != nil {
		s.beforeReanchorWrite()
	}
	var revision store.Revision
	err = s.store.Tx(ctx, func(tx *store.Tx) error {
		current, err := tx.LatestRevision(ctx, change.ID)
		if err != nil {
			return err
		}
		if current.BaseSHA == base && current.HeadSHA == head {
			// Another process recorded this revision first, and re-anchored.
			revision = current
			return nil
		}
		if current.ID != latest.ID {
			return errStale
		}
		if revision, err = tx.CreateRevision(ctx, change.ID, base, head); err != nil {
			return err
		}
		slog.Info("new revision", "change", change.Seq, "revision", revision.Seq, "base", base, "head", head)
		for _, m := range carried {
			if err := tx.AddMark(ctx, change.ID, m.Author, m.Mark); err != nil {
				return err
			}
		}
		if len(carried) > 0 {
			slog.Info("carried reviewed marks to rewritten commits", "revision", revision.Seq, "marks", len(carried))
		}
		return apply(ctx, tx, change.ID, revision, moves)
	})
	if err != nil {
		return store.Change{}, store.Revision{}, err
	}
	return change, revision, nil
}

func (s *Service) markMerged(ctx context.Context, change store.Change, latest store.Revision) (store.Change, store.Revision, error) {
	if err := s.setState(ctx, change, store.ChangeMerged, store.Detected); err != nil {
		return store.Change{}, store.Revision{}, err
	}
	change.State = store.ChangeMerged
	slog.Info("change merged", "change", change.Seq)
	return change, latest, nil
}

// landed reports whether a change's last revision's commits are on its base branch, merged
// whatever its branch has done since: the commits themselves, or copies of each with the same
// diff, as a rebase merge makes. A base gr cannot read has nothing landed on it.
func (s *Service) landed(ctx context.Context, change store.Change, latest store.Revision) bool {
	if latest.BaseSHA == latest.HeadSHA {
		return false
	}
	on, err := s.landedOn(ctx, change, latest)
	if err != nil {
		slog.Debug("cannot tell whether a change landed", "change", change.Seq, "err", err)
	}
	return err == nil && on
}

func (s *Service) landedOn(ctx context.Context, change store.Change, latest store.Revision) (bool, error) {
	refs := s.baseRefs(ctx, change.BaseBranch)
	for _, ref := range refs {
		if on, err := s.git.IsAncestor(ctx, latest.HeadSHA, ref); err != nil || on {
			return on, err
		}
	}
	commits, err := s.git.Commits(ctx, latest.BaseSHA, latest.HeadSHA)
	if err != nil || len(commits) == 0 {
		return false, err
	}
	// Copies are committed after what they copy was written, so only the base's commits since the
	// oldest of the change's can be them: the work this costs is that, not the base's history.
	since := commits[0].AuthorTime
	shas := make([]string, len(commits))
	for i, c := range commits {
		shas[i] = c.SHA
		if c.AuthorTime.Before(since) {
			since = c.AuthorTime
		}
	}
	// A copy changes the same paths, so only the base's commits that change those can be one.
	paths, err := s.git.Paths(ctx, latest.BaseSHA, latest.HeadSHA)
	if err != nil {
		return false, err
	}
	candidates, err := s.git.CommitsSince(ctx, latest.BaseSHA, since, paths, refs...)
	if err != nil || len(candidates) == 0 {
		return false, err
	}
	ids, err := s.git.PatchIDs(ctx, append(shas, candidates...))
	if err != nil {
		return false, err
	}
	onBase := map[string]bool{}
	for _, c := range candidates {
		if id := ids[c]; id != "" {
			onBase[id] = true
		}
	}
	// Each commit with a diff has a copy. Some but not all is a change still partly to land.
	matched := 0
	for _, sha := range shas {
		switch id := ids[sha]; {
		case id == "":
		case onBase[id]:
			matched++
		default:
			return false, nil
		}
	}
	return matched > 0, nil
}

// MarkLanded marks merged the open branch changes of changes whose commits have landed on their
// base, as since main was pulled, without recording revisions: enough for a list to be right.
// It returns changes with their states as they are now.
func (s *Service) MarkLanded(ctx context.Context, changes []store.Change) ([]store.Change, error) {
	out := slices.Clone(changes)
	if s.stale {
		return out, nil
	}
	for i, c := range out {
		if c.Kind != store.KindBranch || c.State != store.ChangeOpen {
			continue
		}
		latest, err := s.store.LatestRevision(ctx, c.ID)
		if err != nil {
			return nil, err
		}
		if s.landed(ctx, c, latest) {
			if out[i], _, err = s.markMerged(ctx, c, latest); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// Emptied reports whether an open branch change's branch has no commits of its own any more while
// its latest revision's are not on its base: it landed some way gr cannot see, as squashed, or
// was reset and its work dropped. Whether it merged or was abandoned is the user's to say.
func (s *Service) Emptied(ctx context.Context, change store.Change, latest store.Revision) (bool, error) {
	if change.Kind != store.KindBranch || change.State != store.ChangeOpen || latest.BaseSHA == latest.HeadSHA {
		return false, nil
	}
	exists, err := s.git.BranchExists(ctx, change.Branch)
	if err != nil || !exists {
		return false, err
	}
	base, head, err := s.branchRevision(ctx, change.Branch, change.BaseBranch)
	if err != nil {
		return false, err
	}
	return base == head, nil
}

// BaseRewritten reports whether an open branch change's base branch was rewritten under it, as
// rebased or reset, while its branch is still on the base it was cut at: the change is held there,
// so the base's old commits do not show up as its own, until the branch is rebased.
func (s *Service) BaseRewritten(ctx context.Context, change store.Change, latest store.Revision) (bool, error) {
	if change.Kind != store.KindBranch || change.State != store.ChangeOpen {
		return false, nil
	}
	exists, err := s.git.BranchExists(ctx, change.Branch)
	if err != nil || !exists {
		return false, err
	}
	head, err := s.git.ResolveCommit(ctx, "refs/heads/"+change.Branch)
	if err != nil {
		return false, err
	}
	return s.baseGone(ctx, change, latest, head), nil
}

// baseGone reports whether latest's base is still under head, but on none of the refs the change
// may be cut at. What gr cannot read is not gone.
func (s *Service) baseGone(ctx context.Context, change store.Change, latest store.Revision, head string) bool {
	if latest.BaseSHA == "" {
		return false
	}
	if on, err := s.git.IsAncestor(ctx, latest.BaseSHA, head); err != nil || !on {
		return false
	}
	for _, r := range s.cutRefs(ctx, change.BaseBranch) {
		if on, err := s.git.IsAncestor(ctx, latest.BaseSHA, r.ref); err != nil || on {
			return false
		}
	}
	return true
}

// NewWork is the commits a closed branch change's branch has of its own that the change never
// had, as work started on the branch after it merged, and the branch's head: a new change's to
// review.
func (s *Service) NewWork(ctx context.Context, change store.Change, latest store.Revision) (int, string, error) {
	if change.Kind != store.KindBranch || change.State == store.ChangeOpen {
		return 0, "", nil
	}
	exists, err := s.git.BranchExists(ctx, change.Branch)
	if err != nil || !exists {
		return 0, "", err
	}
	base, head, err := s.branchRevision(ctx, change.Branch, change.BaseBranch)
	if err != nil || base == head || head == latest.HeadSHA {
		return 0, "", err
	}
	commits, err := s.git.Commits(ctx, base, head)
	return len(commits), head, err
}

// ChangeByRef finds a change in this repository by number or id prefix, and syncs it.
func (s *Service) ChangeByRef(ctx context.Context, ref string) (store.Change, store.Revision, error) {
	ref = strings.TrimPrefix(ref, "#")
	var change store.Change
	var err error
	if seq, convErr := strconv.Atoi(ref); convErr == nil {
		change, err = s.store.ChangeBySeq(ctx, s.repo.ID, seq)
	} else {
		change, err = s.store.ResolveChangePrefix(ctx, s.repo.ID, ref)
		if errors.Is(err, store.ErrNotFound) {
			return s.ChangeByOldBranch(ctx, ref)
		}
	}
	if err != nil {
		return store.Change{}, store.Revision{}, err
	}
	return s.Sync(ctx, change)
}

// ChangeByOldBranch finds the change that followed branch before moving off it, as when the
// branch was renamed, and syncs it.
func (s *Service) ChangeByOldBranch(ctx context.Context, branch string) (store.Change, store.Revision, error) {
	change, err := s.store.ChangeByOldBranch(ctx, s.repo.ID, branch)
	if err != nil {
		return store.Change{}, store.Revision{}, err
	}
	return s.Sync(ctx, change)
}

// FindChange finds the open change for a target without creating one, and syncs it. A branch
// target needs only its branch.
func (s *Service) FindChange(ctx context.Context, t Target) (store.Change, store.Revision, error) {
	var change store.Change
	var err error
	if t.Kind == store.KindBranch {
		change, err = s.store.OpenBranchChange(ctx, s.repo.ID, t.Branch)
	} else {
		change, err = s.store.FrozenChange(ctx, s.repo.ID, t.Kind, t.Base, t.Head)
	}
	if err != nil {
		return store.Change{}, store.Revision{}, err
	}
	return s.Sync(ctx, change)
}

// LatestBranchChange finds a branch's newest change in any state.
func (s *Service) LatestBranchChange(ctx context.Context, branch string) (store.Change, store.Revision, error) {
	changes, err := s.store.ListChanges(ctx, s.repo.ID)
	if err != nil {
		return store.Change{}, store.Revision{}, err
	}
	for _, c := range changes {
		if c.Kind == store.KindBranch && c.Branch == branch {
			return s.Sync(ctx, c)
		}
	}
	return store.Change{}, store.Revision{}, store.ErrNotFound
}

// SetBase moves a branch change onto another base, such as a stacked branch's parent, or main once
// the parent lands. The next revision is cut against the new base, and threads re-anchor onto it.
func (s *Service) SetBase(ctx context.Context, change store.Change, base string) (store.Change, store.Revision, error) {
	fail := func(err error) (store.Change, store.Revision, error) { return store.Change{}, store.Revision{}, err }
	if change.Kind != store.KindBranch {
		return fail(fmt.Errorf("change #%d is a %s, not a branch; it has no base branch to move", change.Seq, change.Kind))
	}
	if base == change.Branch {
		return fail(fmt.Errorf("branch %s cannot be its own base", base))
	}
	if base == change.BaseBranch {
		return s.Sync(ctx, change)
	}
	if _, err := s.git.ResolveCommit(ctx, base); err != nil {
		return fail(fmt.Errorf("%q is not a branch or commit", base))
	}
	change, err := s.moveBase(ctx, change, base, store.ByHand)
	if err != nil {
		return fail(err)
	}
	// The last revision's base may not be on the new one, which is no rewrite of it.
	return s.syncing(ctx, change, false)
}

// moveBase records a branch change's base moving to base, how it did.
func (s *Service) moveBase(ctx context.Context, change store.Change, base string, how store.EventHow) (store.Change, error) {
	err := s.store.Tx(ctx, func(tx *store.Tx) error {
		if _, err := tx.CreateEvent(ctx, store.Event{ChangeID: change.ID, Kind: store.EventBase, From: change.BaseBranch, To: base,
			How: how, Author: s.author}); err != nil {
			return err
		}
		return tx.SetChangeBase(ctx, change.ID, base)
	})
	if err != nil {
		return store.Change{}, err
	}
	slog.Info("change base moved", "change", change.Seq, "from", change.BaseBranch, "to", base, "how", how)
	change.BaseBranch = base
	return change, nil
}

// Rename is the change of a branch's earlier name, found by git's record of renaming or copying the
// branch.
type Rename struct {
	Change store.Change
	// From is the earlier name, and To the branch that had it.
	From string
	To   string
	// Kept is set while From is still a branch, copied rather than renamed, or made again since: the
	// change is left where it is, for the user to move or not.
	Kept bool
}

// FollowRename finds the open change of an earlier name of branch, when branch has no change with
// reviews of its own, and moves it onto branch when that name is gone: a renamed branch is the
// same branch, so its change goes with it. While the earlier name is still a branch, it is
// reported and left.
func (s *Service) FollowRename(ctx context.Context, branch string) (Rename, bool, error) {
	none := func(err error) (Rename, bool, error) { return Rename{}, false, err }
	own, err := s.store.OpenBranchChange(ctx, s.repo.ID, branch)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return none(err)
	}
	if err == nil {
		reviews, _, err := s.store.CountChangeContent(ctx, own.ID)
		if err != nil || reviews > 0 {
			return none(err)
		}
	}
	origins, err := s.git.BranchOrigins(ctx, branch)
	if err != nil {
		return none(err)
	}
	for _, o := range origins {
		c, err := s.store.OpenBranchChange(ctx, s.repo.ID, o.Name)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return none(err)
		}
		kept, err := s.git.BranchExists(ctx, o.Name)
		if err != nil {
			return none(err)
		}
		if !kept {
			if c, _, err = s.SetBranch(ctx, c, branch, store.ByRename); err != nil {
				return none(err)
			}
		}
		return Rename{Change: c, From: o.Name, To: branch, Kept: kept}, true, nil
	}
	return none(nil)
}

// SetBranch moves a branch change onto another branch, such as the one its branch was renamed to.
// A change already open on that branch goes if it has no reviews, as one opened on the new name
// before the old was followed; with reviews it stays, and the move fails. A title that was the
// branch's name follows it. The move is recorded as how says it came about.
func (s *Service) SetBranch(ctx context.Context, change store.Change, branch string, how store.EventHow) (store.Change, store.Revision, error) {
	fail := func(err error) (store.Change, store.Revision, error) { return store.Change{}, store.Revision{}, err }
	if change.Kind != store.KindBranch {
		return fail(fmt.Errorf("change #%d is a %s, not a branch; it follows no branch to move", change.Seq, change.Kind))
	}
	if branch == change.Branch {
		return s.Sync(ctx, change)
	}
	if branch == change.BaseBranch {
		return fail(fmt.Errorf("branch %s is change #%d's base; a change cannot follow its own base", branch, change.Seq))
	}
	exists, err := s.git.BranchExists(ctx, branch)
	if err != nil {
		return fail(err)
	}
	if !exists {
		return fail(fmt.Errorf("no branch %s", branch))
	}
	err = s.store.Tx(ctx, func(tx *store.Tx) error {
		other, err := tx.OpenBranchChange(ctx, s.repo.ID, branch)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if err == nil {
			reviews, _, err := tx.CountChangeContent(ctx, other.ID)
			if err != nil {
				return err
			}
			if reviews > 0 {
				return fmt.Errorf("change #%d already follows %s, with %s", other.Seq, branch, plural(reviews, "review", "reviews"))
			}
			slog.Info("change without reviews dropped", "change", other.Seq, "branch", branch)
			if err := tx.DeleteChange(ctx, other.ID); err != nil {
				return err
			}
		}
		if change.Title == change.Branch {
			if err := tx.SetChangeTitle(ctx, change.ID, branch); err != nil {
				return err
			}
			change.Title = branch
		}
		if _, err := tx.CreateEvent(ctx, store.Event{ChangeID: change.ID, Kind: store.EventBranch, From: change.Branch, To: branch,
			How: how, Author: s.author}); err != nil {
			return err
		}
		return tx.SetChangeBranch(ctx, change.ID, branch)
	})
	if err != nil {
		return fail(err)
	}
	slog.Info("change branch moved", "change", change.Seq, "from", change.Branch, "to", branch)
	change.Branch = branch
	return s.Sync(ctx, change)
}

// Events are what happened to a change, oldest first: its branch and base moves, and its state.
func (s *Service) Events(ctx context.Context, change store.Change) ([]store.Event, error) {
	return s.store.ListEvents(ctx, change.ID)
}

// DeleteChange deletes a change and everything on it. A change with reviews, anyone's drafts
// included, is deleted only with force, since its reviews and threads go with it.
func (s *Service) DeleteChange(ctx context.Context, change store.Change, force bool) error {
	return s.store.Tx(ctx, func(tx *store.Tx) error {
		reviews, threads, err := tx.CountChangeContent(ctx, change.ID)
		if err != nil {
			return err
		}
		if reviews > 0 && !force {
			return fmt.Errorf("change #%d has %s and %s; force deletes them with it",
				change.Seq, plural(reviews, "review", "reviews"), plural(threads, "thread", "threads"))
		}
		slog.Info("change deleted", "change", change.Seq, "reviews", reviews, "threads", threads)
		return tx.DeleteChange(ctx, change.ID)
	})
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// ListChanges lists this repository's changes, newest first.
func (s *Service) ListChanges(ctx context.Context, states ...store.ChangeState) ([]store.Change, error) {
	return s.store.ListChanges(ctx, s.repo.ID, states...)
}

// RepoChanges is a repository and its open changes.
type RepoChanges struct {
	Repo    store.Repo
	Changes []store.Change
}

// OtherRepos lists the other repositories gr has reviewed that have open changes, the most
// recently used first, with those changes.
func (s *Service) OtherRepos(ctx context.Context) ([]RepoChanges, error) {
	repos, err := s.store.ListRepos(ctx)
	if err != nil {
		return nil, err
	}
	var out []RepoChanges
	for _, r := range repos {
		if r.ID == s.repo.ID {
			continue
		}
		changes, err := s.store.ListChanges(ctx, r.ID, store.ChangeOpen)
		if err != nil {
			return nil, err
		}
		if len(changes) > 0 {
			out = append(out, RepoChanges{Repo: r, Changes: changes})
		}
	}
	return out, nil
}

// SetChangeState abandons or reopens a change.
func (s *Service) SetChangeState(ctx context.Context, change store.Change, state store.ChangeState) error {
	return s.setState(ctx, change, state, store.ByHand)
}

// setState moves change to state, recording it as how says it came about. A change already in
// state is left.
func (s *Service) setState(ctx context.Context, change store.Change, state store.ChangeState, how store.EventHow) error {
	if change.State == state {
		return nil
	}
	return s.store.Tx(ctx, func(tx *store.Tx) error {
		if _, err := tx.CreateEvent(ctx, store.Event{ChangeID: change.ID, Kind: store.EventState, From: string(change.State),
			To: string(state), How: how, Author: s.author}); err != nil {
			return err
		}
		return tx.SetChangeState(ctx, change.ID, state)
	})
}

// Revisions lists a change's revisions, oldest first.
func (s *Service) Revisions(ctx context.Context, change store.Change) ([]store.Revision, error) {
	return s.store.ListRevisions(ctx, change.ID)
}

// RevisionBySeq finds a revision of a change by number.
func (s *Service) RevisionBySeq(ctx context.Context, change store.Change, seq int) (store.Revision, error) {
	return s.store.RevisionBySeq(ctx, change.ID, seq)
}
