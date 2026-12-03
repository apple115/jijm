# Workbench host RPC v11

Status: approved 2026-11-30 (user: “开始吧 hostRpc吧”). Parent design:
`docs/ryugi/specs/2026-11-30-agent-workbench-design.md`; approved artifact:
`.ryugi/artifacts/document/agent-workbench/doc.xml`.

## 1. Goal

Give the Git workbench the host protocol it needs, with one local and one
remote implementation:

- stash list / apply / pop / drop
- full-history log search (subject, SHA, author)
- cherry-pick, branch from a commit
- repo-level PR review queue, PR checks, commit→PR, PR activity

`HostAPIVersion` goes from 10 to 11. A v10 host keeps every existing read
and write; the new controls are version-gated, never silently degraded.

## 2. Non-goals

No UI, no page/layout work, no project-level host link, no AI, no memory
editing, no file handoff, no scheduled tasks, no SSH changes, no GitHub
Actions/Issues changes, no protocol change to existing methods.

## 3. Decisions

- `HostAPIVersion = 11`.
- `HostGitExtrasAPIVersion = 11`, `HostGitHubSearchAPIVersion = 11`.
- `Caps.HasGitExtras()` and `Caps.HasGitHubSearch()` gate the new calls.
- New Git writes travel through the existing `git.write` with new kinds;
  there is no new write method.
- New reads are new wire methods; the host method table must cover them.
- Local and remote answer identical types; tests pin the parity.
- Existing `Snapshot`, `git.status`, `git.diff` and `git.write` behavior is
  unchanged. New fields are `omitempty`.
- A host below v11 returns `host.ErrOutdated` for new calls and is not
  probed.

## 4. Design

### 4.1 Version and capabilities

```go
const HostAPIVersion = 11

const (
    HostGitExtrasAPIVersion    = 11
    HostGitHubSearchAPIVersion = 11
)

func (c Caps) HasGitExtras() bool    { return c.Version >= HostGitExtrasAPIVersion }
func (c Caps) HasGitHubSearch() bool { return c.Version >= HostGitHubSearchAPIVersion }
```

### 4.2 Git reads

```go
type Stash struct {
    Ref     string `json:"ref"`      // "stash@{0}"
    Message string `json:"message"`
    TimeMS  int64  `json:"time_ms"`
}

type LogQuery struct {
    Text   string `json:"text,omitempty"`   // subject/body/SHA/author, case-insensitive
    Author string `json:"author,omitempty"`
    Limit  int    `json:"limit,omitempty"`  // default 50, max 200
}

type Git interface {
    // existing methods
    Stashes(ctx context.Context, project ProjectRef, repo string) ([]Stash, error)
    LogSearch(ctx context.Context, project ProjectRef, repo string, q LogQuery) ([]CommitSummary, error)
}
```

Wire:

| method | params | result |
| --- | --- | --- |
| `git.stashes` | `{project_id, repo}` | `{stashes: [...]}` |
| `git.log` | `{project_id, repo, text, author, limit}` | `{commits: [...]}` |

Local implementation (`internal/git`):

- `Stashes` runs `git stash list --format=%gd%x00%gs%x00%ct`; limit 100;
  newest first; a stash message keeps its own text.
- `LogSearch` runs `git log --max-count=N --regexp-ignore-case
  --grep=<text> [--author=<text>] --format=<logFormat>` without graph; a
  4–64 hex query also probes exact SHA with `git rev-parse --verify` +
  `git show -s --format=<logFormat>`. Deduplicate and sort newest first.
- Both use the existing runner and are bounded by the existing Git read
  timeout (45s). Output truncation follows the existing frame limit.

### 4.3 Git writes

```go
const (
    WriteStashApply      = "stash_apply"
    WriteStashPop        = "stash_pop"
    WriteStashDrop       = "stash_drop"
    WriteCherryPick      = "cherry_pick"
    WriteCherryPickAbort = "cherry_pick_abort"
)

type WriteOp struct {
    // existing fields
    Ref    string `json:"ref,omitempty"`    // stash@{n}
    Commit string `json:"commit,omitempty"` // cherry-pick; create_branch base
}
```

- `WriteCreateBranch` gains optional `Commit`: empty = HEAD (existing),
  non-empty = create at that commit and switch.
- Validation: `Ref` must match `^stash@\{[0-9]+\}$`; `Commit` must match
  `^[0-9a-fA-F]{4,64}$`; neither may start with `-`.
- Local methods: `Repo.StashApply/StashPop/StashDrop(ctx, ref)`,
  `Repo.CherryPick(ctx, commit)`, `Repo.CherryPickAbort(ctx)`,
  `Repo.CreateBranchAt(ctx, name, commit)`.
- A refused git command stays a `WriteResult.Error` carrying stderr; a
  conflict leaves the worktree conflicted so the next status read shows it.
  `WriteCherryPickAbort` runs `git cherry-pick --abort`.
- `git.write` is unchanged on the wire; the host `validate()` and dispatch
  gain the new kinds. A v10 host never receives them because the client
  gates on `HasGitExtras`.

### 4.4 GitHub

```go
type PullRequestQuery struct {
    Scope string `json:"scope,omitempty"` // review_requested | authored
    State string `json:"state,omitempty"` // open | all (default open)
    Limit int    `json:"limit,omitempty"` // default 30, max 50
}

type GitHubPullRequest struct {
    // existing fields
    ReviewDecision string `json:"review_decision,omitempty"`
}

type GitHubReview struct {
    Author string `json:"author"`
    State  string `json:"state"` // APPROVED / CHANGES_REQUESTED / COMMENTED / DISMISSED
    Body   string `json:"body,omitempty"`
    AtMS   int64  `json:"at_ms,omitempty"`
}

type GitHubComment struct {
    Author string `json:"author"`
    Body   string `json:"body"`
    AtMS   int64  `json:"at_ms,omitempty"`
}

type GitHubActivity struct {
    PR       GitHubPullRequest `json:"pr"`
    Checks   []GitHubCheck     `json:"checks,omitempty"`
    Reviews  []GitHubReview    `json:"reviews,omitempty"`
    Comments []GitHubComment   `json:"comments,omitempty"`
}

type GitHub interface {
    // existing Snapshot
    SearchPullRequests(ctx context.Context, project ProjectRef, repo string, q PullRequestQuery) ([]GitHubPullRequest, error)
    PullRequestChecks(ctx context.Context, project ProjectRef, repo string, number int) ([]GitHubCheck, error)
    PullRequestForCommit(ctx context.Context, project ProjectRef, repo, hash string) (*GitHubPullRequest, error)
    PullRequestActivity(ctx context.Context, project ProjectRef, repo string, number int) (GitHubActivity, error)
}
```

Wire:

| method | params | result |
| --- | --- | --- |
| `github.prs` | `{project_id, repo, scope, state, limit}` | `{prs: [...]}` |
| `github.checks` | `{project_id, repo, number}` | `{checks: [...]}` |
| `github.prCommit` | `{project_id, repo, hash}` | `{pr: {...}}` or `{}` |
| `github.prActivity` | `{project_id, repo, number}` | `{pr, checks, reviews, comments}` |

`internal/github` client methods (same runner/gh resolution as Snapshot):

- `SearchPullRequests`: `gh pr list --repo <remote> --state open --search
  "review-requested:@me" --limit N --json
  number,title,state,isDraft,author,url,updatedAt,headRefName,baseRefName,reviewDecision`;
  `ScopeAuthored` uses `--author @me`; `StateAll` passes `--state all`.
- `PullRequestChecks`: reuse the existing `prChecks` (`gh pr checks <n>
  --json name,state,bucket,event,workflow,link`), including exit 8 and
  “no checks reported” as usable states.
- `PullRequestForCommit`: `gh api
  repos/{owner}/{repo}/commits/{sha}/pulls` with the GitHub JSON accept
  header; return the first open/merged PR, or `nil`.
- `PullRequestActivity`: `gh pr view <n> --repo <remote> --json
  number,title,state,isDraft,author,url,updatedAt,headRefName,baseRefName,reviewDecision,statusCheckRollup,reviews,comments`.
- Add `ReviewDecision` to `model.PullRequest` and `pullRequestJSON`;
  `ReviewRequested` is set by the query scope, not a gh field.
- Fatal states keep `ErrCode`: `gh_missing`, `not_logged_in`, `no_remote`,
  `project_missing`, `git_missing`; per-read errors stay in their field.

### 4.5 Wiring

- `internal/host/host.go`: interface additions, types, caps.
- `internal/host/local.go`: local Git reads; `internal/host/github.go`:
  local GitHub reads (share Snapshot's repo/remote/gh resolution).
- `internal/host/remote.go`: remote adapters using `h.call`.
- `internal/remote/hostgit.go`: method table entries and handlers.
- `internal/remote/hostgit_test.go`: extend the method-table coverage test.
- `internal/host/parity_test.go` / `github_test.go`: local↔remote
  round-trips and old-host `ErrOutdated` with zero calls.
- No new timeouts: Git 45s, GitHub 90s, command 15s, writes 20s.

### 4.6 Compatibility

- v10 host + v11 client: existing reads/writes work; new calls return
  `ErrOutdated`; the client checks `HasGitExtras`/`HasGitHubSearch` before
  calling.
- v11 host + v10 client: added JSON fields are `omitempty`; old clients
  ignore them.
- The host announces version 11 in its `hello` caps. No persistence or
  migration.

## 5. Acceptance

- `go test ./internal/git ./internal/host ./internal/remote ./internal/github ./internal/model`
  passes.
- A temp repo exposes stashes, a searchable commit, cherry-pick, and
  branch-at-commit through the new `internal/git` methods.
- A fake gh runner yields review-requested PRs with `review_decision`,
  checks, a commit→PR mapping, and activity reviews/comments.
- The host method table covers every new method; a v10 host returns
  `ErrOutdated` and is never called.
- Existing `git.status`, `git.diff`, `git.write` tests stay green.

## 6. Produces / Consumes

Produces: `host.Stash`, `host.LogQuery`, `host.PullRequestQuery`,
`host.GitHubReview`, `host.GitHubComment`, `host.GitHubActivity`; Git and
GitHub interface methods; wire methods; `Caps.HasGitExtras/HasGitHubSearch`.

Consumes: existing `git.Repo`, `git.Runner`, `host.LocalHost`,
`host.RemoteHost`, `github.Client`, `remote.hostMethods`.

## 7. Review focus

- Stash ref / commit validation cannot reach argv as an option.
- Log search bounds, dedupe, and SHA probe.
- Cherry-pick conflict leaves a readable `WriteResult.Error` and abort path.
- gh search scope and state; reviewDecision parsing; section error states.
- Remote method params/results match local exactly; old host not probed.
