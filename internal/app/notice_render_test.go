package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func renderNotice(t *testing.T, item ChatItem) *ui.Tester {
	t.Helper()
	a := &App{}
	return ui.NewTester(func() {
		a.noticeMessage(item)
	}, float32(900), float32(200))
}
