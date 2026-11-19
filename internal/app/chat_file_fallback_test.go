package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"jijm/internal/hc"
)

// chatFallbackRPC answers the Files helper by operation and git by argv. It
// records every call so a test can prove when a suffix search did or did not
// run, and on which machine.
type chatFallbackRPC struct {
	mu          sync.Mutex
	ops         []filesOperation
	ons         []string
	files       map[string]string
	stats       map[string]string
	findHits    []filesHit
	findLimited bool
	gitRoots    map[string]string
	gitTracked  string
	gitNumstat  string
	gitDiff     string
}

func (f *chatFallbackRPC) FileRead(context.Context, string, string) (string, error) {
	return "", errors.New("unexpected file read")
}

func (f *chatFallbackRPC) Exec(_ context.Context, spec hc.ExecSpec) (hc.ExecResult, error) {
	var op filesOperation
	isFilesOp := len(spec.Input) > 0 && json.Unmarshal(spec.Input, &op) == nil
	f.mu.Lock()
	f.ons = append(f.ons, spec.On)
	if isFilesOp {
		f.ops = append(f.ops, op)
	}
	f.mu.Unlock()

	if isFilesOp {
		switch op.Op {
		case "find":
			reply, _ := json.Marshal(filesReply{Hits: f.findHits, Limited: f.findLimited})
			return okExec(string(reply)), nil
		case "stat":
			if reply, ok := f.stats[op.Path]; ok {
				return okExec(reply), nil
			}
			if _, ok := f.files[op.Path]; ok {
				return okExec(`{"kind":"file"}`), nil
			}
			return okExec(`{"error":"路径不存在"}`), nil
		case "read":
			if reply, ok := f.files[op.Path]; ok {
				return okExec(reply), nil
			}
			return okExec(`{"error":"路径不存在"}`), nil
		default:
			return okExec(`{"error":"未知文件操作"}`), nil
		}
	}

	args := strings.Join(spec.Argv, " ")
	switch {
	case strings.Contains(args, "rev-parse"):
		root, ok := f.gitRoots[spec.Cwd]
		if !ok {
			code := int32(128)
			return hc.ExecResult{Stderr: "fatal: cannot change to '" + spec.Cwd + "'", Code: &code}, nil
		}
		return okExec(root + "\n"), nil
	case strings.Contains(args, "ls-files"):
		return okExec(f.gitTracked), nil
	case strings.Contains(args, "--numstat"):
		return okExec(f.gitNumstat), nil
	default:
		return okExec(f.gitDiff), nil
	}
}

func (f *chatFallbackRPC) snapshot() (ops []filesOperation, ons []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]filesOperation(nil), f.ops...), append([]string(nil), f.ons...)
}

func findOps(ops []filesOperation) []filesOperation {
	var found []filesOperation
	for _, op := range ops {
		if op.Op == "find" {
			found = append(found, op)
		}
	}
	return found
}

func TestChatFileFallbackExactPathDoesNotSearch(t *testing.T) {
	a, tt, posted := chatFileFixture(t, "[查看](sub/main.go)")
	rpc := &chatFallbackRPC{files: map[string]string{
		"/srv/project/sub/main.go": `{"text":"exact\n","size":6,"revision":"r"}`,
	}}
	a.files.rpc = rpc
	clickChatPath(t, tt)
	nextPost(t, posted)

	if a.files.data.text != "exact\n" {
		t.Fatalf("data %+v", a.files.data)
	}
	if a.files.notice != "" {
		t.Fatalf("exact path grew a notice: %q", a.files.notice)
	}
	ops, _ := rpc.snapshot()
	if len(findOps(ops)) != 0 {
		t.Fatalf("exact path ran a fallback search: %+v", ops)
	}
}

func TestChatFileFallbackUniqueSuffixOpensResolvedFile(t *testing.T) {
	const (
		resolved = "/srv/project/game-server/server/common/constant/lang.go"
		rel      = "game-server/server/common/constant/lang.go"
	)
	a, tt, posted := chatFileFixture(t, "[查看](server/common/constant/lang.go:7)")
	rpc := &chatFallbackRPC{
		files:    map[string]string{resolved: `{"text":"package constant\n","size":17,"revision":"r"}`},
		findHits: []filesHit{{Path: resolved, Name: rel}},
	}
	a.files.rpc = rpc
	clickChatPath(t, tt)
	nextPost(t, posted) // the missing read reports the suffix search
	nextPost(t, posted) // the resolved file's read arrives

	if a.files.req.file != resolved || a.files.req.target.on != "chat-box" {
		t.Fatalf("request %+v", a.files.req)
	}
	if a.files.data.text != "package constant\n" {
		t.Fatalf("data %+v", a.files.data)
	}
	if a.files.notice != "精确路径不存在，已匹配到 "+rel {
		t.Fatalf("notice %q", a.files.notice)
	}
	if a.files.workspace.jumpLine != 7 {
		t.Fatalf("line jump lost in the fallback: %d", a.files.workspace.jumpLine)
	}
	ops, ons := rpc.snapshot()
	finds := findOps(ops)
	if len(finds) != 1 || finds[0].Root != "/srv/project" || finds[0].Query != "server/common/constant/lang.go" {
		t.Fatalf("find %+v", finds)
	}
	for _, on := range ons {
		if on != "chat-box" {
			t.Fatalf("fallback ran on %q instead of the chat machine", on)
		}
	}
}

func TestChatFileFallbackRequiresAChatLink(t *testing.T) {
	req := filesRequest{linkRef: "server/x.go"}
	if chatFileFallbackAllowed(req) {
		t.Fatal("a non-chat request may search")
	}
	req.link = &chatFileBinding{}
	req.fallbackDone = true
	if chatFileFallbackAllowed(req) {
		t.Fatal("a fallback request may search again")
	}
	req.fallbackDone = false
	if !chatFileFallbackAllowed(req) {
		t.Fatal("a relative chat link may not search")
	}
}

func TestChatFileFallbackEscapingReferenceDoesNotSearch(t *testing.T) {
	a, tt, posted := chatFileFixture(t, "[查看](../outside/main.go)")
	rpc := &chatFallbackRPC{findHits: []filesHit{{Path: "/srv/outside/main.go", Name: "outside/main.go"}}}
	a.files.rpc = rpc
	clickChatPath(t, tt)
	nextPost(t, posted)

	if !strings.Contains(a.files.data.err, "路径不存在") {
		t.Fatalf("error %q", a.files.data.err)
	}
	ops, _ := rpc.snapshot()
	if len(findOps(ops)) != 0 {
		t.Fatalf("escaping reference ran a fallback search: %+v", ops)
	}
}

func TestChatFileFallbackAbsoluteMissingDoesNotSearch(t *testing.T) {
	a, tt, posted := chatFileFixture(t, "[查看](/srv/elsewhere/missing.go)")
	rpc := &chatFallbackRPC{findHits: []filesHit{{Path: "/srv/elsewhere/missing.go", Name: "missing.go"}}}
	a.files.rpc = rpc
	clickChatPath(t, tt)
	nextPost(t, posted)

	if !strings.Contains(a.files.data.err, "路径不存在") {
		t.Fatalf("error %q", a.files.data.err)
	}
	ops, _ := rpc.snapshot()
	if len(findOps(ops)) != 0 {
		t.Fatalf("absolute path ran a fallback search: %+v", ops)
	}
}

func TestChatFileFallbackNoMatchKeepsMissingError(t *testing.T) {
	a, tt, posted := chatFileFixture(t, "[查看](server/common/constant/lang.go)")
	rpc := &chatFallbackRPC{}
	a.files.rpc = rpc
	clickChatPath(t, tt)
	nextPost(t, posted)

	if !strings.Contains(a.files.data.err, "路径不存在") || !strings.Contains(a.files.data.err, "未找到匹配") {
		t.Fatalf("error %q", a.files.data.err)
	}
	if a.files.req.file != "/srv/project/server/common/constant/lang.go" {
		t.Fatalf("zero hits moved the request: %+v", a.files.req)
	}
	if a.files.workspace.searched {
		t.Fatal("zero hits opened the search page")
	}
	ops, _ := rpc.snapshot()
	if len(findOps(ops)) != 1 {
		t.Fatalf("zero hits did not search once: %+v", ops)
	}
}

func TestChatFileFallbackMultipleHitsListsCandidates(t *testing.T) {
	hits := []filesHit{
		{Path: "/srv/project/game-server/lang.go", Name: "game-server/lang.go"},
		{Path: "/srv/project/tools/lang.go", Name: "tools/lang.go"},
	}
	a, tt, posted := chatFileFixture(t, "[查看](lang.go)")
	rpc := &chatFallbackRPC{
		files: map[string]string{
			hits[0].Path: `{"text":"one\n","size":4,"revision":"r"}`,
			hits[1].Path: `{"text":"two\n","size":4,"revision":"r"}`,
		},
		findHits: hits,
	}
	a.files.rpc = rpc
	clickChatPath(t, tt)
	nextPost(t, posted)

	if a.files.req.file != "" || a.files.req.dir != "/srv/project" {
		t.Fatalf("multiple hits auto-opened or lost the root: %+v", a.files.req)
	}
	if !a.files.workspace.searched || len(a.files.workspace.hits) != 2 {
		t.Fatalf("candidates = %+v searched=%v", a.files.workspace.hits, a.files.workspace.searched)
	}
	if a.files.notice != "精确路径不存在，找到 2 个匹配" {
		t.Fatalf("notice %q", a.files.notice)
	}
	if a.files.workspace.document.path != "" {
		t.Fatalf("multiple hits opened %q", a.files.workspace.document.path)
	}

	tt.Frame()
	for _, want := range []string{"精确路径不存在，找到 2 个匹配", "game-server/lang.go", "tools/lang.go"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in %q", want, tt.Texts())
		}
	}

	// A candidate opens through the existing search page controls.
	if err := tt.Click("next file result"); err != nil {
		t.Fatal(err)
	}
	nextPost(t, posted)
	if a.files.req.file != hits[0].Path || a.files.data.text != "one\n" {
		t.Fatalf("candidate did not open: req=%+v data=%+v", a.files.req, a.files.data)
	}
	if a.files.workspace.searched {
		t.Fatal("candidate kept the search page")
	}
}

func TestChatFileFallbackLimitedIsReported(t *testing.T) {
	t.Run("unique", func(t *testing.T) {
		a, tt, posted := chatFileFixture(t, "[查看](lang.go)")
		rpc := &chatFallbackRPC{
			files:       map[string]string{"/srv/project/game-server/lang.go": `{"text":"one\n","size":4,"revision":"r"}`},
			findHits:    []filesHit{{Path: "/srv/project/game-server/lang.go", Name: "game-server/lang.go"}},
			findLimited: true,
		}
		a.files.rpc = rpc
		clickChatPath(t, tt)
		nextPost(t, posted)
		nextPost(t, posted)
		if !strings.Contains(a.files.notice, "已匹配到") || !strings.Contains(a.files.notice, "搜索已达上限") {
			t.Fatalf("limited unique notice %q", a.files.notice)
		}
	})

	t.Run("multiple", func(t *testing.T) {
		a, tt, posted := chatFileFixture(t, "[查看](lang.go)")
		rpc := &chatFallbackRPC{
			findHits: []filesHit{
				{Path: "/srv/project/a/lang.go", Name: "a/lang.go"},
				{Path: "/srv/project/b/lang.go", Name: "b/lang.go"},
			},
			findLimited: true,
		}
		a.files.rpc = rpc
		clickChatPath(t, tt)
		nextPost(t, posted)
		if !a.files.workspace.limited {
			t.Fatal("limited search not marked")
		}
		if !strings.Contains(a.files.notice, "找到 2 个匹配") || !strings.Contains(a.files.notice, "搜索已达上限") {
			t.Fatalf("limited candidates notice %q", a.files.notice)
		}
	})
}

func TestChatFileWorkspaceDiffResolvesMissingRelativePath(t *testing.T) {
	const (
		resolved = "/srv/project/game-server/server/common/constant/lang.go"
		rel      = "game-server/server/common/constant/lang.go"
	)
	a, tt, posted := chatFileFixture(t, "[查看](server/common/constant/lang.go)")
	rpc := &chatFallbackRPC{
		files:    map[string]string{resolved: `{"text":"package constant\n","size":17,"revision":"r"}`},
		findHits: []filesHit{{Path: resolved, Name: rel}},
		gitRoots: map[string]string{
			"/srv/project/game-server/server/common/constant": "/srv/project/game-server",
		},
		gitTracked: "server/common/constant/lang.go\x00",
		gitNumstat: "4\t2\tserver/common/constant/lang.go\x00",
		gitDiff:    "diff --git a/server/common/constant/lang.go b/server/common/constant/lang.go\n--- a/server/common/constant/lang.go\n+++ b/server/common/constant/lang.go\n@@ -1 +1,2 @@\n-old\n+new\n+more\n",
	}
	a.files.rpc = rpc
	if err := tt.RightClick("chat file server/common/constant/lang.go"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("查看工作区差异"); err != nil {
		t.Fatal(err)
	}
	nextPost(t, posted)

	if a.files.req.file != resolved {
		t.Fatalf("diff kept the missing path: %+v", a.files.req)
	}
	if a.files.data.diff == nil || !a.files.data.diff.counted {
		t.Fatalf("diff %+v", a.files.data.diff)
	}
	if a.files.data.diff.added != 8 || a.files.data.diff.deleted != 4 {
		t.Fatalf("diff counts +%d -%d", a.files.data.diff.added, a.files.data.diff.deleted)
	}
	if !strings.Contains(a.files.notice, "已匹配到 "+rel) {
		t.Fatalf("notice %q", a.files.notice)
	}
	if a.files.req.linkRef != "" || !a.files.req.fallbackDone {
		t.Fatalf("diff request can search again: %+v", a.files.req)
	}
	ops, _ := rpc.snapshot()
	if len(findOps(ops)) != 1 || findOps(ops)[0].Query != "server/common/constant/lang.go" {
		t.Fatalf("find %+v", findOps(ops))
	}

	// Opening the file from the resolved diff must use the resolved path
	// and must not search a second time.
	tt.Frame()
	if err := tt.Click("chat diff open file"); err != nil {
		t.Fatal(err)
	}
	nextPost(t, posted)
	if a.files.req.file != resolved || a.files.data.text != "package constant\n" {
		t.Fatalf("open from diff: req=%+v data=%+v", a.files.req, a.files.data)
	}
	ops, _ = rpc.snapshot()
	if len(findOps(ops)) != 1 {
		t.Fatalf("opening the resolved file searched again: %+v", findOps(ops))
	}
}

func TestChatFileWorkspaceDiffMultipleHitsListsCandidates(t *testing.T) {
	a, tt, posted := chatFileFixture(t, "[查看](lang.go)")
	rpc := &chatFallbackRPC{findHits: []filesHit{
		{Path: "/srv/project/a/lang.go", Name: "a/lang.go"},
		{Path: "/srv/project/b/lang.go", Name: "b/lang.go"},
	}}
	a.files.rpc = rpc
	if err := tt.RightClick("chat file lang.go"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("查看工作区差异"); err != nil {
		t.Fatal(err)
	}
	nextPost(t, posted)

	if a.files.data.diff != nil {
		t.Fatal("ambiguous diff showed a result")
	}
	if !a.files.workspace.searched || len(a.files.workspace.hits) != 2 {
		t.Fatalf("candidates = %+v searched=%v", a.files.workspace.hits, a.files.workspace.searched)
	}
	if !strings.Contains(a.files.notice, "找到 2 个匹配") {
		t.Fatalf("notice %q", a.files.notice)
	}
}

// The machine helper matches a full relative suffix first and only falls
// back to the basename when nothing matches, never reading file contents and
// never leaving the root or following a symlink.
func TestFilesHelperFindMatchesSuffixBeforeBasename(t *testing.T) {
	client, target, _ := filesTempFixture(t)
	ctx := context.Background()
	write := func(rel, text string) string {
		t.Helper()
		p := filepath.Join(target.root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	want := write("game-server/server/common/constant/lang.go", "package constant\n")
	write("tools/lang.go", "package tools\n")
	write("node_modules/server/common/constant/lang.go", "ignored\n")
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "server", "common", "constant", "lang.go")
	if err := os.MkdirAll(filepath.Dir(outsideFile), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outsideFile, []byte("outside\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(target.root, "escape")); err != nil {
		t.Fatal(err)
	}

	r, err := runFilesOperation(ctx, client, target, filesOperation{Op: "find", Query: "server/common/constant/lang.go"})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Hits) != 1 || r.Hits[0].Path != want || r.Hits[0].Name != "game-server/server/common/constant/lang.go" {
		t.Fatalf("suffix hits = %+v", r.Hits)
	}
	if r.Limited {
		t.Fatalf("small search limited: %+v", r)
	}

	r, err = runFilesOperation(ctx, client, target, filesOperation{Op: "find", Query: "missing/common/other/lang.go"})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, hit := range r.Hits {
		got[hit.Name] = true
		if strings.Contains(hit.Path, "escape") || strings.Contains(hit.Path, "node_modules") || hit.Path == outsideFile {
			t.Fatalf("search escaped the root or an excluded directory: %+v", hit)
		}
	}
	if len(r.Hits) != 2 || !got["game-server/server/common/constant/lang.go"] || !got["tools/lang.go"] {
		t.Fatalf("basename hits = %+v", r.Hits)
	}
}

func TestFilesHelperFindCapsHitsAtTwoHundred(t *testing.T) {
	client, target, _ := filesTempFixture(t)
	ctx := context.Background()
	for i := 0; i < 205; i++ {
		dir := filepath.Join(target.root, fmt.Sprintf("d%03d", i))
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "same.txt"), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	r, err := runFilesOperation(ctx, client, target, filesOperation{Op: "find", Query: "missing/same.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Hits) != 200 || !r.Limited {
		t.Fatalf("bounded find: %d hits limited=%v", len(r.Hits), r.Limited)
	}
}
