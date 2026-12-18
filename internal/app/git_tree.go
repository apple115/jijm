package app

import (
	"slices"
	"strings"
	"time"

	"jijm/internal/model"
)

// gitTreeRefKind is the semantic family of one decorated ref chip. It picks
// both the chip palette and the stable display order.
type gitTreeRefKind uint8

const (
	gitTreeRefHead gitTreeRefKind = iota
	gitTreeRefBranch
	gitTreeRefTag
	gitTreeRefRemote
)

// gitTreeRef is one ref from git's %D decoration, already split into its
// semantic kind and the label shown on the chip.
type gitTreeRef struct {
	Kind  gitTreeRefKind
	Label string
}

// gitTreeLocalBranches collects the branch names the panel knows are local,
// so a branch with a slash (release/0.15) is not mistaken for a remote ref.
func gitTreeLocalBranches(data gitData) map[string]bool {
	local := make(map[string]bool, len(data.Branches)+len(data.Worktrees)+1)
	if data.Status.Branch != "" {
		local[data.Status.Branch] = true
	}
	for _, branch := range data.Branches {
		if branch.Name != "" {
			local[branch.Name] = true
		}
	}
	for _, worktree := range data.Worktrees {
		if worktree.Branch != "" {
			local[worktree.Branch] = true
		}
	}
	return local
}

// parseGitTreeRefs splits git's %D output into chips, sorted HEAD, branch,
// tag, remote. git decorates local and remote branches both by bare name, so
// a slash name known to be a local branch stays a branch and any other slash
// name reads as a remote-tracking ref.
func parseGitTreeRefs(raw string, localBranches map[string]bool) []gitTreeRef {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var refs []gitTreeRef
	for _, token := range strings.Split(raw, ", ") {
		token = strings.TrimSpace(token)
		if token == "" {
			continue
		}
		switch {
		case token == "HEAD":
			refs = append(refs, gitTreeRef{Kind: gitTreeRefHead, Label: "HEAD"})
		case strings.HasPrefix(token, "HEAD -> "):
			refs = append(refs, gitTreeRef{
				Kind:  gitTreeRefHead,
				Label: "HEAD → " + strings.TrimSpace(strings.TrimPrefix(token, "HEAD -> ")),
			})
		case strings.HasPrefix(token, "tag: "):
			refs = append(refs, gitTreeRef{Kind: gitTreeRefTag, Label: strings.TrimSpace(strings.TrimPrefix(token, "tag: "))})
		default:
			kind := gitTreeRefBranch
			if !localBranches[token] && strings.Contains(token, "/") {
				kind = gitTreeRefRemote
			}
			refs = append(refs, gitTreeRef{Kind: kind, Label: token})
		}
	}
	slices.SortStableFunc(refs, func(a, b gitTreeRef) int {
		return gitTreeRefOrder(a.Kind) - gitTreeRefOrder(b.Kind)
	})
	return refs
}

func gitTreeRefOrder(kind gitTreeRefKind) int {
	switch kind {
	case gitTreeRefHead:
		return 0
	case gitTreeRefBranch:
		return 1
	case gitTreeRefTag:
		return 2
	default:
		return 3
	}
}

// findGitTreeCommit locates the commit a search should reveal. Exact ref
// matches win across the whole page, then ref substrings, then short hash,
// full hash, subject and author. It never filters the topology.
func findGitTreeCommit(commits []model.Commit, query string, localBranches map[string]bool) (model.Commit, bool) {
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return model.Commit{}, false
	}
	refs := make([][]gitTreeRef, len(commits))
	for i, commit := range commits {
		refs[i] = parseGitTreeRefs(commit.Refs, localBranches)
	}
	for i, commit := range commits {
		for _, ref := range refs[i] {
			if gitTreeRefExact(ref, needle) {
				return commit, true
			}
		}
	}
	for i, commit := range commits {
		for _, ref := range refs[i] {
			if gitTreeRefContains(ref, needle) {
				return commit, true
			}
		}
	}
	for _, commit := range commits {
		if strings.Contains(strings.ToLower(commit.Short), needle) ||
			strings.Contains(strings.ToLower(commit.Hash), needle) ||
			strings.Contains(strings.ToLower(commit.Subject), needle) ||
			strings.Contains(strings.ToLower(commit.Author), needle) {
			return commit, true
		}
	}
	return model.Commit{}, false
}

func gitTreeRefExact(ref gitTreeRef, needle string) bool {
	if strings.ToLower(ref.Label) == needle {
		return true
	}
	if ref.Kind == gitTreeRefHead {
		if target, ok := strings.CutPrefix(ref.Label, "HEAD → "); ok {
			return strings.ToLower(target) == needle
		}
	}
	return false
}

func gitTreeRefContains(ref gitTreeRef, needle string) bool {
	return strings.Contains(strings.ToLower(ref.Label), needle)
}

func gitTreeNodeKindLabel(kind gitNodeKind) string {
	switch kind {
	case gitNodeMerge:
		return "合并提交"
	case gitNodeJunction:
		return "分叉 / 汇合点"
	case gitNodeRoot:
		return "根提交"
	default:
		return "普通提交 · 单父提交"
	}
}

// gitTreeCommitTooltip is the Tree row's hover card: everything the
// single-line row omits (full hash, author, absolute time, node kind,
// parents and every ref) stays here, and all of it is plain text the UI's
// tooltip can wrap.
func gitTreeCommitTooltip(commit model.Commit, row gitGraphRow, refs []gitTreeRef, byHash map[string]model.Commit, now time.Time) string {
	lines := []string{commit.Subject, commit.Hash}
	author := strings.TrimSpace(commit.Author)
	email := strings.TrimSpace(commit.Email)
	switch {
	case author != "" && email != "":
		lines = append(lines, "作者: "+author+" <"+email+">")
	case author != "":
		lines = append(lines, "作者: "+author)
	case email != "":
		lines = append(lines, "作者: "+email)
	}
	if commit.Time > 0 {
		when := time.Unix(commit.Time, 0).Format("2006-01-02 15:04")
		if age := relativeTime(commit.Time, now); age != "" {
			when += " · " + age
		}
		lines = append(lines, "时间: "+when)
	}
	lines = append(lines, "节点: "+gitTreeNodeKindLabel(gitNodeKindOf(commit, row)))
	parents := gitCommitParents(commit)
	if len(parents) == 0 {
		lines = append(lines, "父提交: 无（根提交）")
	} else {
		short := make([]string, 0, len(parents))
		for _, parent := range parents {
			name := parent
			if known, ok := byHash[parent]; ok && known.Short != "" {
				name = known.Short
			} else if len(name) > 7 {
				name = name[:7]
			}
			short = append(short, name)
		}
		lines = append(lines, "父提交: "+strings.Join(short, "、"))
	}
	if len(refs) > 0 {
		lines = append(lines, "引用:")
		for _, ref := range refs {
			lines = append(lines, "  "+ref.Label)
		}
	}
	return strings.Join(lines, "\n")
}
