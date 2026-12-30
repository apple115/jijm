package app

import (
	"context"
	"errors"
	"fmt"
	"os"
)

const wirePathMissingErr = "路径不存在"

func isFilesPathMissingErr(err error) bool {
	return err != nil && (errors.Is(err, os.ErrNotExist) || err.Error() == wirePathMissingErr)
}

type filesFallback struct {
	hits    []filesHit
	limited bool
}

func chatFileFallbackAllowed(req filesRequest) bool {
	return req.link != nil && req.linkRef != "" && !req.fallbackDone
}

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

func filesPathMissing(ctx context.Context, client filesRPC, target filesTarget, path string) bool {
	_, err := runFilesOperation(ctx, client, target, filesOperation{Op: "stat", Path: path})
	return isFilesPathMissingErr(err)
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
			target: req.target, file: fb.hits[0].Path, line: req.line, anchor: req.anchor,
			link: req.link, git: req.git, fallbackDone: true,
			notice: chatFileMatchedNotice(fb, req.target.Root),
		})
	default:
		w := &a.files.workspace
		a.files.rows = nil
		a.files.data = filesData{}
		a.files.loading = false

		a.files.req.file, a.files.req.dir = "", req.target.Root
		w.searchSeq++
		w.searching, w.searched = false, true
		w.searchErr = ""
		w.hits, w.limited, w.skipped = fb.hits, fb.limited, 0
		w.selected, w.resultRow = -1, -1
		w.scrollResultsTop()
		a.files.notice = chatFileCandidatesNotice(fb)
	}
}
