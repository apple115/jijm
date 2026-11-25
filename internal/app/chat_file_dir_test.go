package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
)

// chatPathRPC answers by operation: reads from files, directory listings
// from dirs, and "路径不存在" for anything else. It records every call so a
// test can prove a directory was never read as a file.
type chatPathRPC struct {
	mu    sync.Mutex
	ops   []filesOperation
	lists []string
	files map[string]string
	stats map[string]string
	dirs  map[string]string
}

func (f *chatPathRPC) Exec(_ context.Context, spec hc.ExecSpec) (hc.ExecResult, error) {
	var op filesOperation
	isFileOp := json.Unmarshal(spec.Input, &op) == nil

	if isFileOp {
		f.mu.Lock()
		f.ops = append(f.ops, op)
		f.mu.Unlock()
		if op.Op == "stat" {
			if reply, ok := f.stats[op.Path]; ok {
				return okExec(reply), nil
			}
			return okExec(`{"error":"路径不存在"}`), nil
		}
		if reply, ok := f.files[op.Path]; ok {
			return okExec(reply), nil
		}
		return okExec(`{"error":"路径不存在"}`), nil
	}

	// listPathDir probes with a silent test -d before every listing.
	if len(spec.Argv) == 3 && spec.Argv[0] == "test" && spec.Argv[1] == "-d" {
		f.mu.Lock()
		_, ok := f.dirs[spec.Argv[2]]
		f.mu.Unlock()
		if ok {
			return okExec(""), nil
		}
		code := int32(1)
		return hc.ExecResult{Code: &code}, nil
	}

	path := spec.Argv[len(spec.Argv)-1]
	f.mu.Lock()
	f.lists = append(f.lists, path)
	f.mu.Unlock()
	if out, ok := f.dirs[path]; ok {
		return okExec(out), nil
	}
	code := int32(2)
	return hc.ExecResult{Stderr: "ls: " + path + ": No such file or directory", Code: &code}, nil
}

func (f *chatPathRPC) FileRead(context.Context, string, string) (string, error) {
	return "", errors.New("unexpected file read")
}

func (f *chatPathRPC) snapshot() (ops []filesOperation, lists []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]filesOperation(nil), f.ops...), append([]string(nil), f.lists...)
}

func clickChatPath(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if err := clickImageLink(tt); err != nil {
		t.Fatal(err)
	}
}

func TestChatFilePathOpensFileRelative(t *testing.T) {
	a, tt, posted := chatFileFixture(t, "[查看](sub/main.go)")
	rpc := &chatPathRPC{files: map[string]string{
		"/srv/project/sub/main.go": `{"text":"package main\n","size":13,"revision":"v1"}`,
	}}
	a.files.rpc = rpc
	clickChatPath(t, tt)
	if !a.git.open || a.inspector.tab != inspectorFiles {
		t.Fatal("file link did not open the Files panel")
	}
	if a.files.req.file != "/srv/project/sub/main.go" || a.files.req.dir != "" || a.files.req.target.On != "chat-box" {
		t.Fatalf("request %+v", a.files.req)
	}
	nextPost(t, posted)
	if a.files.data.text != "package main\n" {
		t.Fatalf("file data %+v", a.files.data)
	}
	if ops, lists := rpc.snapshot(); len(ops) != 1 || ops[0].Op != "read" || len(lists) != 0 {
		t.Fatalf("file opened as something else: ops=%+v lists=%q", ops, lists)
	}
}

func TestChatFileDirectoryWithoutSlashBrowsesIt(t *testing.T) {
	a, tt, posted := chatFileFixture(t, "[查看](docs)")
	rpc := &chatPathRPC{
		files: map[string]string{"/srv/project/docs": `{"error":"是一个目录","kind":"dir"}`},
		dirs:  map[string]string{"/srv/project/docs": "guide.md\nsub/\n"},
	}
	a.files.rpc = rpc
	clickChatPath(t, tt)
	if a.files.req.file != "/srv/project/docs" {
		t.Fatalf("first request %+v", a.files.req)
	}
	nextPost(t, posted) // the read reports a directory and asks for a listing
	nextPost(t, posted) // the listing arrives
	if a.files.req.dir != "/srv/project/docs" || a.files.req.file != "" || a.files.req.target.On != "chat-box" {
		t.Fatalf("directory was not browsed: %+v", a.files.req)
	}
	if a.files.loading || len(a.files.data.entries) != 2 || !a.files.data.entries[0].Dir || a.files.data.entries[0].Name != "sub" {
		t.Fatalf("listing %+v", a.files.data)
	}
	ops, lists := rpc.snapshot()
	if len(ops) != 1 || ops[0].Op != "read" || len(lists) == 0 || lists[0] != "/srv/project/docs" {
		t.Fatalf("directory route: ops=%+v lists=%q", ops, lists)
	}
}

func TestChatFileTrailingSlashBrowsesDirectory(t *testing.T) {
	for _, tc := range []struct{ name, dest, root, dir string }{
		{"relative", "docs/", "/srv/project", "/srv/project/docs"},
		{"absolute", "/srv/other/docs/", "/srv/other", "/srv/other/docs"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, tt, posted := chatFileFixture(t, "[查看]("+tc.dest+")")
			rpc := &chatPathRPC{
				stats: map[string]string{tc.dir: `{"kind":"dir"}`},
				dirs:  map[string]string{tc.dir: "one.txt\n"},
			}
			a.files.rpc = rpc
			clickChatPath(t, tt)
			if a.files.req.file != tc.dir || a.files.req.dir != "" || !a.files.req.dirHint {
				t.Fatalf("explicit directory was not verified first: %+v", a.files.req)
			}
			if a.files.req.target.Root != tc.root || a.files.req.target.On != "chat-box" {
				t.Fatalf("browsing boundary %+v", a.files.req.target)
			}
			nextPost(t, posted) // stat confirms a directory and asks for a listing
			nextPost(t, posted) // the listing arrives
			if a.files.req.dir != tc.dir || a.files.req.file != "" {
				t.Fatalf("directory was not browsed: %+v", a.files.req)
			}
			if len(a.files.data.entries) != 1 || a.files.data.entries[0].Name != "one.txt" {
				t.Fatalf("listing %+v", a.files.data)
			}
			ops, lists := rpc.snapshot()
			if len(ops) != 1 || ops[0].Op != "stat" || len(lists) == 0 || lists[0] != tc.dir {
				t.Fatalf("trailing slash was not verified before listing: ops=%+v lists=%q", ops, lists)
			}
		})
	}
}

func TestChatFileMissingAndDeniedPathsSayWhy(t *testing.T) {
	for _, tc := range []struct{ name, dest, reply, want string }{
		{"missing", "missing.go", `{"error":"路径不存在"}`, "路径不存在"},
		{"denied", "secret.go", `{"error":"没有访问权限"}`, "没有访问权限"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, tt, posted := chatFileFixture(t, "[查看]("+tc.dest+")")
			path := "/srv/project/" + tc.dest
			a.files.rpc = &chatPathRPC{files: map[string]string{path: tc.reply}}
			clickChatPath(t, tt)
			nextPost(t, posted)
			if !strings.Contains(a.files.data.err, tc.want) {
				t.Fatalf("error %q does not say %q", a.files.data.err, tc.want)
			}
			if a.files.req.file != path || a.files.req.dir != "" {
				t.Fatalf("failed file turned into something else: %+v", a.files.req)
			}
		})
	}
}

func TestChatFileMissingTrailingSlashDirectorySaysWhy(t *testing.T) {
	a, tt, posted := chatFileFixture(t, "[查看](gone/)")
	rpc := &chatPathRPC{}
	a.files.rpc = rpc
	clickChatPath(t, tt)
	if a.files.req.file != "/srv/project/gone" || !a.files.req.dirHint {
		t.Fatalf("request %+v", a.files.req)
	}
	nextPost(t, posted)
	if !strings.Contains(a.files.data.err, "路径不存在") {
		t.Fatalf("error %q does not say the directory is missing", a.files.data.err)
	}
	if ops, lists := rpc.snapshot(); len(ops) != 1 || ops[0].Op != "stat" || len(lists) != 0 {
		t.Fatalf("missing path reached a listing: ops=%+v lists=%q", ops, lists)
	}
}

func TestChatFileWithTrailingSlashThatIsAFileSaysNotADirectory(t *testing.T) {
	a, tt, posted := chatFileFixture(t, "[查看](main.go/)")
	rpc := &chatPathRPC{stats: map[string]string{"/srv/project/main.go": `{"kind":"file"}`}}
	a.files.rpc = rpc
	clickChatPath(t, tt)
	nextPost(t, posted)
	if !strings.Contains(a.files.data.err, "路径不是目录") {
		t.Fatalf("error %q does not say this is not a directory", a.files.data.err)
	}
	if a.files.req.file != "/srv/project/main.go" || a.files.req.dir != "" {
		t.Fatalf("file turned into a directory: %+v", a.files.req)
	}
	if ops, lists := rpc.snapshot(); len(ops) != 1 || ops[0].Op != "stat" || len(lists) != 0 {
		t.Fatalf("file was listed as a directory: ops=%+v lists=%q", ops, lists)
	}
}
