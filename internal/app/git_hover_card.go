package app

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/model"
	jui "jijm/internal/ui"
)

// gitHoverCardWidth is the card width for Git commits: wider than a
// chat card (304) so a full 40-character hash fits on one line.
const gitHoverCardWidth = float32(344)

// gitCommitHoverCard is what a Git commit row shows on hover: the same
// card as a chat row (chatHoverCardStyle), opening to the left of the
// Git lists, which sit on the window's right side, instead of the black
// tooltip the rows used to carry.
type gitCommitHoverCard struct {
	commit      model.Commit
	refsText    string
	nodeLabel   string
	parentsText string
	now         time.Time
}

func gitShortParents(commit model.Commit, byHash map[string]model.Commit) string {
	parents := gitCommitParents(commit)
	if len(parents) == 0 {
		return ""
	}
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
	return strings.Join(short, "、")
}

func gitLogHoverCard(commit model.Commit, now time.Time) gitCommitHoverCard {
	return gitCommitHoverCard{
		commit:      commit,
		refsText:    strings.TrimSpace(commit.Refs),
		parentsText: gitShortParents(commit, nil),
		now:         now,
	}
}

func gitTreeHoverCard(commit model.Commit, row gitGraphRow, refs []gitTreeRef, byHash map[string]model.Commit, now time.Time) gitCommitHoverCard {
	labels := make([]string, 0, len(refs))
	for _, ref := range refs {
		labels = append(labels, ref.Label)
	}
	parentsText := gitShortParents(commit, byHash)
	if parentsText == "" {
		parentsText = "无（根提交）"
	}
	return gitCommitHoverCard{
		commit:      commit,
		refsText:    strings.Join(labels, "、"),
		nodeLabel:   gitTreeNodeKindLabel(gitNodeKindOf(commit, row)),
		parentsText: parentsText,
		now:         now,
	}
}

func (a *App) gitCommitHoverCard(trigger ui.Element, card gitCommitHoverCard) {
	ui.PreviewCardBase(trigger, func(panel ui.Element) {
		t := ui.Current().Theme()
		panel.Style(hoverCardStyle(t, gitHoverCardWidth))
		a.gitCommitHoverCardBody(card, t)
	}, ui.PreviewCardOptions{
		Placement:  ui.Placement{Side: ui.SideLeft, Align: s.Center, Offset: 8},
		Delay:      chatHoverCardDelay,
		CloseDelay: chatHoverCardCloseDelay,
	})
}

func (a *App) gitCommitHoverCardBody(card gitCommitHoverCard, t *ui.Theme) {
	commit := card.commit
	previewColor := t.TextMuted.Mix(t.Text, 0.25)

	ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Start)).Children(func() {
		ui.Text(commit.Subject).Style(s.Grow(1), s.MinWidth(0), s.MaxLines(3),
			s.FontSize(textSize(textInterface, 1.5)), s.FontWeight(600), s.LineHeight(1.4),
			s.TextColor(t.Text))
		if age := relativeTime(commit.Time, card.now); age != "" {
			ui.Text(age).Style(s.NoShrink(true), s.Margin(2.5, 0, 0, 0), s.SingleLine(true),
				s.Font("monospace"), s.FontSize(textSize(textCode, -1.5)), s.LineHeight(1.3),
				s.TextColor(jui.InkTertiaryColor(t)))
		}
	})

	if card.refsText != "" {
		ui.Row().Style(s.Width(s.Fill), s.Margin(8, 0, 0, 0), s.Gap(jui.Space4), s.Align(s.Start)).Children(func() {
			ui.Icon(jui.IconBranch).Style(s.FontSize(11), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true), s.Margin(1.5, 0, 0, 0))
			ui.Text(card.refsText).Style(s.Grow(1), s.MinWidth(0), s.Font("monospace"),
				s.FontSize(textSize(textCode, -1.5)), s.LineHeight(1.4), s.TextColor(t.TextMuted))
		})
	}

	detail := func(text string) {
		ui.Text(text).Style(
			s.Width(s.Fill), s.Margin(9, 0, 0, 0), s.MaxLines(3),
			s.FontSize(textSize(textInterface, 0)), s.LineHeight(1.5), s.TextColor(previewColor),
		).Selectable()
	}
	if commit.Hash != "" {
		// The hash is the card's copy action: a plain button with the
		// standard hover wash, like the copy-hash button in the Git
		// main pane, so touching it shows where a click lands.
		copyHash := ui.ButtonBase().Label("copy git hash").Style(
			s.Width(s.Fill), s.Margin(9, 0, 0, 0), s.Padding(jui.SpaceTight, jui.Space4),
			s.Radius(jui.RadiusXS), s.Gap(jui.Space4), s.Align(s.Center),
			s.Hover(s.Background(s.Palette.SurfaceHover)))
		copyHash.Group()
		copyHash.Children(func() {
			ui.Text(commit.Hash).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true),
				s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.LineHeight(1.4), s.TextColor(previewColor))
			// The copy affordance is revealed on hover, like the row
			// actions on a chat row: touching the hash brings the layer out.
			ui.Icon(iconClipboard).Style(s.FontSize(10), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true),
				s.Opacity(0), s.GroupHover(s.Opacity(1)), s.GroupFocusWithin(s.Opacity(1)),
				ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut}, Opacity: true}))
		})
		copyHash.OnClick(func() {
			ui.Current().WriteClipboard(commit.Hash)
			a.notify("已复制 "+commit.Short, false)
		})
	}
	if author := strings.TrimSpace(gitAuthor(commit)); author != "" {
		detail("作者: " + author)
	}
	if commit.Time > 0 {
		when := time.Unix(commit.Time, 0).Format("2006-01-02 15:04")
		if age := relativeTime(commit.Time, card.now); age != "" {
			when += " · " + age
		}
		detail("时间: " + when)
	}
	if card.nodeLabel != "" {
		detail("节点: " + card.nodeLabel)
	}
	if card.parentsText != "" {
		detail("父提交: " + card.parentsText)
	}
}
