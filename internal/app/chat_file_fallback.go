package app

import (
	"context"
	"fmt"

	"github.com/egoist/mygo/ui"
)

// filesFallback is a chat link's bounded suffix search when the path joined
// from the project root did not exist. hits carry absolute paths and
// project-relative names.
type filesFallback struct {
	hits    []filesHit
	limited bool
}

// chatFileFallbackAllowed reports whether this request may resolve a missing
// relative chat reference by suffix search. A fallback's own navigation has
// fallbackDone set, so a second miss reports normally instead of searching
// again.
func chatFileFallbackAllowed(req filesRequest) bool {
	return req.link != nil && req.linkRef != "" && !req.fallbackDone
}

// fetchChatFileFallback runs the bounded search on the target machine. A nil
// result means the search itself failed; the caller keeps its original error.
func fetchChatFileFallback(ctx context.Context, client filesRPC, req filesRequest) *filesFallback {
	if !chatFileFallbackAllowed(req) {
		return nil
	}
	reply, err := runFilesOperation(ctx, client, req.target, filesOperation{Op: "find", Query: req.linkRef})
	if err != nil {
		return nil
	}
	return &filesFallback{hits: reply.Hits, limited: reply.Limited}
}

// filesPathMissing asks the target machine whether path does not exist. Any
// other answer leaves the caller's own error in place.
func filesPathMissing(ctx context.Context, client filesRPC, target filesTarget, path string) bool {
	_, err := runFilesOperation(ctx, client, target, filesOperation{Op: "stat", Path: path})
	return err != nil && err.Error() == "路径不存在"
}

func chatFileNoMatch(fb *filesFallback) string {
	if fb.limited {
		return "路径不存在（搜索已达上限，未找到匹配）"
	}
	return "路径不存在（未找到匹配）"
}

func chatFileMatchedNotice(fb *filesFallback, root string) string {
	rel := fb.hits[0].Name
	if rel == "" {
		rel = filesRelativePath(root, fb.hits[0].Path)
	}
	notice := "精确路径不存在，已匹配到 " + rel
	if fb.limited {
		notice += "（搜索已达上限）"
	}
	return notice
}

func chatFileCandidatesNotice(fb *filesFallback) string {
	notice := fmt.Sprintf("精确路径不存在，找到 %d 个匹配", len(fb.hits))
	if fb.limited {
		notice += "（搜索已达上限）"
	}
	return notice
}

// applyChatFileFallback turns a missing chat link into one resolved file or
// the existing search page's candidate list. Several hits never open on
// their own: the person chooses one.
func (a *App) applyChatFileFallback(fb *filesFallback) {
	req := a.files.req
	switch len(fb.hits) {
	case 0:
		a.files.rows = nil
		a.files.data = filesData{file: req.file, err: chatFileNoMatch(fb)}
		a.files.loading = false
	case 1:
		a.files.loading = false
		a.beginFilesNavigation(filesRequest{
			target: req.target, file: fb.hits[0].Path, line: req.line,
			link: req.link, git: req.git, fallbackDone: true,
			notice: chatFileMatchedNotice(fb, req.target.root),
		})
	default:
		w := &a.files.workspace
		a.files.rows = nil
		a.files.data = filesData{}
		a.files.loading = false
		// The missing file's parent may not exist. Browsing returns to the
		// chat's root, which is where the search ran.
		a.files.req.file, a.files.req.dir = "", req.target.root
		w.searchSeq++
		w.searching, w.searched = false, true
		w.searchErr = ""
		w.hits, w.limited, w.skipped = fb.hits, fb.limited, 0
		w.selected, w.resultRow = -1, -1
		w.results.ScrollTo(0, ui.Start)
		a.files.notice = chatFileCandidatesNotice(fb)
	}
}
