package host

import (
	"context"
	"errors"
	"testing"
)

func TestWriteOpExtrasValidation(t *testing.T) {
	cases := []struct {
		name string
		op   WriteOp
		bad  bool
	}{
		{"stash apply", WriteOp{Kind: WriteStashApply, Ref: "stash@{0}"}, false},
		{"stash apply no ref", WriteOp{Kind: WriteStashApply}, true},
		{"stash pop bad ref", WriteOp{Kind: WriteStashPop, Ref: "stash@{x}"}, true},
		{"stash drop option", WriteOp{Kind: WriteStashDrop, Ref: "-p"}, true},
		{"cherry pick", WriteOp{Kind: WriteCherryPick, Commit: "abc1234"}, false},
		{"cherry pick option", WriteOp{Kind: WriteCherryPick, Commit: "-abc1234"}, true},
		{"cherry pick short", WriteOp{Kind: WriteCherryPick, Commit: "abc"}, true},
		{"cherry abort", WriteOp{Kind: WriteCherryPickAbort}, false},
		{"branch at", WriteOp{Kind: WriteCreateBranch, Name: "feat", Commit: "abc1234"}, false},
		{"branch at bad", WriteOp{Kind: WriteCreateBranch, Name: "feat", Commit: "main"}, true},
	}
	for _, tc := range cases {
		if err := validateWriteOp(tc.op); (err != nil) != tc.bad {
			t.Errorf("%s: validate = %v, want bad=%v", tc.name, err, tc.bad)
		}
	}
}

func TestRemoteGitExtrasParity(t *testing.T) {
	link := &parityLink{handler: func(method string, params map[string]any, result any) error {
		switch method {
		case "git.stashes":
			out, ok := result.(*StashesResult)
			if !ok {
				t.Fatalf("stash result type %T", result)
			}
			*out = StashesResult{Stashes: []Stash{{Ref: "stash@{0}", Message: "wip", TimeMS: 1700000000000}}}
		case "git.log":
			out, ok := result.(*LogSearchResult)
			if !ok {
				t.Fatalf("log result type %T", result)
			}
			*out = LogSearchResult{Commits: []CommitSummary{{
				Hash: "abc1234", Short: "abc1234", Subject: "fix auth", Author: "Ada", TimeMS: 1700000000000,
			}}}
		default:
			t.Fatalf("unexpected method %s", method)
		}
		return nil
	}}
	remote := NewRemoteHost("box", link, Caps{Version: HostGitExtrasAPIVersion, Domains: DomainsAll})
	ctx := context.Background()

	stashes, err := remote.Git().Stashes(ctx, ProjectRef{ProjectID: "proj-1"}, "/work")
	if err != nil {
		t.Fatal(err)
	}
	if len(stashes) != 1 || stashes[0].Ref != "stash@{0}" || stashes[0].TimeMS != 1700000000000 {
		t.Fatalf("stashes = %+v", stashes)
	}
	if link.calls[0] != "git.stashes" {
		t.Fatalf("calls = %v", link.calls)
	}
	if p := link.params[0]; p["project_id"] != "proj-1" || p["repo"] != "/work" {
		t.Fatalf("stash params = %+v", p)
	}

	commits, err := remote.Git().LogSearch(ctx, ProjectRef{ProjectID: "proj-1"}, "/work",
		LogQuery{Text: "fix", Author: "Ada", Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if len(commits) != 1 || commits[0].Subject != "fix auth" || commits[0].TimeMS != 1700000000000 {
		t.Fatalf("commits = %+v", commits)
	}
	if link.calls[1] != "git.log" {
		t.Fatalf("calls = %v", link.calls)
	}
	if p := link.params[1]; p["text"] != "fix" || p["author"] != "Ada" || p["limit"] != 20 {
		t.Fatalf("log params = %+v", p)
	}
}

func TestRemoteGitExtrasRefusesOldHost(t *testing.T) {
	link := &parityLink{}
	old := NewRemoteHost("box", link, Caps{Version: HostGitExtrasAPIVersion - 1, Domains: DomainsAll})
	ctx := context.Background()

	if _, err := old.Git().Stashes(ctx, ProjectRef{ProjectID: "proj-1"}, ""); !errors.Is(err, ErrOutdated) {
		t.Fatalf("stashes on old host = %v", err)
	}
	if _, err := old.Git().LogSearch(ctx, ProjectRef{ProjectID: "proj-1"}, "", LogQuery{Text: "x"}); !errors.Is(err, ErrOutdated) {
		t.Fatalf("log on old host = %v", err)
	}
	if _, err := old.Git().Write(ctx, ProjectRef{ProjectID: "proj-1"}, "",
		WriteOp{Kind: WriteStashApply, Ref: "stash@{0}"}); !errors.Is(err, ErrOutdated) {
		t.Fatalf("stash write on old host = %v", err)
	}
	if _, err := old.Git().Write(ctx, ProjectRef{ProjectID: "proj-1"}, "",
		WriteOp{Kind: WriteCreateBranch, Name: "feat", Commit: "abc1234"}); !errors.Is(err, ErrOutdated) {
		t.Fatalf("branch-at-commit on old host = %v", err)
	}
	if len(link.calls) != 0 {
		t.Fatalf("old host was probed with %v", link.calls)
	}
}
