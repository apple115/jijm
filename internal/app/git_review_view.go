package app

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

var gitReviewViews = []string{"Diff", "讲解", "问题", "关系"}

type gitReviewFileViewState struct {
	diff *editor.DiffState
}

type gitReviewViewState struct {
	source     *editor.State
	sources    map[string]*editor.State
	scroll     [4]*ui.ScrollState
	fileScroll *ui.ScrollState
}

// gitReviewRefreshConfirm is shown when replacing a snapshot would cancel
// a running analysis or discard an existing result.
const gitReviewRefreshConfirm = "刷新会取消当前分析并替换现有结果。再次点击“刷新快照”确认。"
