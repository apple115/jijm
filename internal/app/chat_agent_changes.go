package app

import (
	"context"
	"reflect"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

// The Agent changes panel is the conversation's own change journal: every
// file-writing tool call this chat made, in the order it made them, with
// the whole file around each edit. It is deliberately not the Git panel:
// Git answers what the working tree looks like now (staged, unstaged and
// manual edits included), while this answers what the Agent did in this
// conversation. The two sit behind separate toggles and never share a tab.
//
// Rebuilding the before-text needs no git history: the current file is
// read once, then this chat's edits are inverted newest-first (a replace
// swaps its new text back for the old, a patch reverses its hunks). Any
// edit that cannot be inverted exactly — a write over a file this chat
// did not create, a pure deletion whose insertion point is lost — makes
// the row fall back to the edits' own snippets instead of guessing at a
// context it does not have.

const agentChangeMaxBytes = 512 * 1024

type agentChangeFile struct {
	Path        string // project-relative, slash-separated, as chatChangePath names it
	Abs         string // resolved path on the origin's machine (local targets only)
	Origin      chatFileOrigin
	Ops         []chatFileEdit
	BeforeText  string
	AfterText   string
	HasSnapshot bool
	Confidence  string
}

func (f agentChangeFile) key() string {
	return f.Origin.ChatID + "\x00" + f.Abs + "\x00" + f.Path
}

// agentChangeKeyFor names a changed file the way the journal keys it, for
// a row that holds only the row's project-relative path: the chat, then
// the resolved absolute path. It is the one place the two presentations
// of this chat's changes agree on a file's identity.
func agentChangeKeyFor(origin chatFileOrigin, rel string) string {
	abs := rel
	if !isRemoteFilesTarget(origin.Target) {
		abs = resolvedChatFile(origin.Target.Root, rel)
	}
	return origin.ChatID + "\x00" + abs + "\x00" + rel
}

// openAgentChangeFileInPanel opens the Agent changes journal with one
// file expanded and its current text loading: the row under a reply
// lands here, on the whole-file diff around that file's edits.
func (a *App) openAgentChangeFileInPanel(origin chatFileOrigin, rel string) {
	key := agentChangeKeyFor(origin, rel)
	st := &a.agentChanges
	st.ensure()
	st.expanded[key] = true
	a.openAgentChanges()
	for _, f := range a.agentChangeFiles() {
		if f.key() == key {
			a.loadAgentChangeFile(f)
		}
	}
}

type agentChangeContent struct {
	text     string
	snapshot bool
	before   string
	err      string
	loaded   bool
	loading  bool
}

type agentChangesState struct {
	files    map[string]agentChangeContent
	seqs     map[string]int
	seq      int
	expanded map[string]bool
	whole    map[string]bool
}

func (st *agentChangesState) ensure() {
	if st.files == nil {
		st.files = map[string]agentChangeContent{}
	}
	if st.seqs == nil {
		st.seqs = map[string]int{}
	}
	if st.expanded == nil {
		st.expanded = map[string]bool{}
	}
	if st.whole == nil {
		st.whole = map[string]bool{}
	}
}

// agentChangeFiles aggregates this conversation's completed file-writing
// tool calls by file, in first-touch order. Edits are reparsed from each
// call's raw input so rows restored from the document (whose persisted
// file chips carry no ops) rebuild the same journal; a call whose input
// no longer parses falls back to the ops its result already recorded.
func (a *App) agentChangeFiles() []agentChangeFile {
	items := a.chat
	if len(items) == 0 {
		if chat := a.active(); chat != nil {
			items = chat.items
		}
	}
	origin := a.chatFileOriginFor(a.active())
	var out []agentChangeFile
	index := map[string]int{}
	for _, item := range items {
		if item.Kind != ChatTool {
			continue
		}
		refs := observedChatFiles(item)
		if len(refs) == 0 {
			refs = chatToolFiles(item.ToolName, item.ToolInput)
			if len(refs) == 0 {
				refs = completedChatFiles(item)
			} else if item.ToolDone && !item.ToolOK {
				// A finished-and-failed call changed nothing we may claim.
				// Missing completion (older Pi chats) still carries the
				// edits the agent asked to apply; show those candidates.
				refs = nil
			}
		}
		for _, ref := range refs {
			if !ref.Tool || ref.Dir {
				continue
			}
			path, ok := a.chatChangePath(origin, ref.Path)
			if !ok {
				continue
			}
			abs := ref.Path
			if !isRemoteFilesTarget(origin.Target) {
				abs = resolvedChatFile(origin.Target.Root, ref.Path)
			}
			key := origin.ChatID + "\x00" + abs + "\x00" + path
			at, seen := index[key]
			if !seen {
				if len(out) >= chatFileLimit {
					continue
				}
				at = len(out)
				index[key] = at
				out = append(out, agentChangeFile{Path: path, Abs: abs, Origin: origin})
			}
			if len(ref.Ops) > 0 {
				out[at].Ops = append(out[at].Ops, ref.Ops...)
			} else if ref.Tool && strings.TrimSpace(ref.Patch) != "" {
				// The host's real-time file monitor records shell-written
				// files as before/after patches; they are the same op shape.
				out[at].Ops = append(out[at].Ops, chatFileEdit{Kind: "patch", Patch: ref.Patch})
			}
			if ref.BeforeSnapshot != "" && ref.AfterSnapshot != "" {
				if !out[at].HasSnapshot {
					out[at].BeforeText = ref.BeforeText
					out[at].HasSnapshot = true
				}
				out[at].AfterText = ref.AfterText
				out[at].Confidence = strongerAgentConfidence(out[at].Confidence, ref.Confidence)
			}
		}
	}
	return out
}

// observedChatFiles are the patches the host's real-time file monitor
// recorded for this call. Unlike a tool's proposed input, they describe
// bytes that actually changed on disk, so they stay valid even when the
// tool's completion event was lost or the command exited non-zero.
func observedChatFiles(item ChatItem) []chatFileRef {
	var out []chatFileRef
	for _, ref := range item.Files {
		if ref.Tool && !ref.Dir && len(ref.Ops) == 0 && strings.TrimSpace(ref.Patch) != "" {
			out = append(out, ref)
		}
	}
	return out
}

func strongerAgentConfidence(old, next string) string {
	rank := func(v string) int {
		switch v {
		case "exact":
			return 3
		case "scoped":
			return 2
		case "inferred":
			return 1
		}
		return 0
	}
	if rank(next) > rank(old) {
		return next
	}
	return old
}

func sameAgentChangeFiles(x, y []agentChangeFile) bool {
	if len(x) != len(y) {
		return false
	}
	for i := range x {
		if x[i].Path != y[i].Path || x[i].Abs != y[i].Abs || x[i].HasSnapshot != y[i].HasSnapshot ||
			x[i].BeforeText != y[i].BeforeText || x[i].AfterText != y[i].AfterText || x[i].Confidence != y[i].Confidence ||
			!reflect.DeepEqual(x[i].Ops, y[i].Ops) {
			return false
		}
	}
	return true
}

type agentChangeSummary struct {
	files          int
	added, deleted int
}

func (a *App) agentChangeSummary() agentChangeSummary {
	var sum agentChangeSummary
	for _, f := range a.agentChangeFiles() {
		sum.files++
		added, deleted := agentOpsCounts(f.Ops)
		sum.added += added
		sum.deleted += deleted
	}
	return sum
}

// agentOpsCounts totals an edit list's own line changes. A write counts
// only its additions: what it overwrote is not in the input.
func agentOpsCounts(ops []chatFileEdit) (added, deleted int) {
	for _, op := range ops {
		switch op.Kind {
		case "write":
			added += len(reviewFileLines(op.NewText))
		case "replace":
			for _, e := range reviewLineEdits(reviewFileLines(op.OldText), reviewFileLines(op.NewText)) {
				if e.kind == '+' {
					added++
				} else {
					deleted++
				}
			}
		case "patch":
			for _, h := range agentPatchHunks(op.Patch) {
				for _, line := range h.lines {
					switch {
					case strings.HasPrefix(line, "+"):
						added++
					case strings.HasPrefix(line, "-"):
						deleted++
					}
				}
			}
		}
	}
	return added, deleted
}

// agentChangeBeforeAfter inverts this chat's edits, newest first, against
// the file's current text. ok is false when any step cannot be inverted
// exactly; the caller then shows the snippets instead of a reconstruction.
func agentChangeBeforeAfter(current string, ops []chatFileEdit) (before string, ok bool) {
	cur := current
	for i := len(ops) - 1; i >= 0; i-- {
		op := ops[i]
		switch op.Kind {
		case "write":
			if cur != op.NewText {
				return "", false
			}
			if i == 0 {
				// The chat created the file with this write.
				return "", true
			}
			return "", false
		case "replace":
			next, done := reverseAgentReplace(cur, op.OldText, op.NewText, op.ReplaceAll)
			if !done {
				return "", false
			}
			cur = next
		case "patch":
			switch {
			case op.AddFile:
				return "", true
			case op.DeleteFile:
				return "", false
			default:
				next, done := reverseAgentPatch(op.Patch, cur)
				if !done {
					return "", false
				}
				cur = next
			}
		default:
			return "", false
		}
	}
	return cur, true
}

// reverseAgentReplace puts oldText back where newText now sits. A pure
// deletion (empty newText) has lost its insertion point and cannot be
// inverted; a repeated newText is matched at its last occurrence, the
// same bet an editor's own undo makes.
func reverseAgentReplace(text, oldText, newText string, all bool) (string, bool) {
	if newText == "" {
		return "", false
	}
	if all {
		if !strings.Contains(text, newText) {
			return "", false
		}
		return strings.ReplaceAll(text, newText, oldText), true
	}
	at := strings.LastIndex(text, newText)
	if at < 0 {
		return "", false
	}
	return text[:at] + oldText + text[at+len(newText):], true
}

// agentChangesOpen reports whether the right card is showing the Agent
// journal: chat desk only, never the Git workbench page, never a bot chat.
func (a *App) agentChangesOpen() bool {
	if a.workbenchPage == pageGit || !a.chatDeskVisible() {
		return false
	}
	if a.activeBotChat() != nil {
		return false
	}
	return a.git.open && a.inspector.tab == inspectorAgentChanges
}

// openAgentChanges shows the journal in the right card. Git's own state
// is left alone: the tab switch is the whole move, so returning to Git
// finds its selection and loading untouched.
func (a *App) openAgentChanges() {
	if a.workbenchPage != pageChat {
		a.setWorkbenchPage(pageChat)
	}
	if a.activeBotChat() != nil {
		return
	}
	a.git.open = true
	a.inspector.tab = inspectorAgentChanges
	for _, f := range a.agentChangeFiles() {
		a.loadAgentChangeFile(f)
	}
}

// toggleAgentChanges opens the journal, or closes the card when it is
// already showing it. Closing goes through the Git panel's own close so
// its in-flight loads are invalidated the same way as from its toggle.
func (a *App) toggleAgentChanges() {
	if a.agentChangesOpen() {
		// The Git panel's own close invalidates its in-flight loads;
		// the journal shares that card, so it shares the teardown.
		a.toggleChatTools()
		return
	}
	a.openAgentChanges()
}

func (a *App) loadAgentChangeFiles() {
	for _, f := range a.agentChangeFiles() {
		a.loadAgentChangeFile(f)
	}
}

// loadAgentChangeFile reads one changed file's current text on its own
// machine, through the same host Files source the Files tab reads. The
// reply lands only when this chat still shows that file version.
func (a *App) loadAgentChangeFile(f agentChangeFile) {
	st := &a.agentChanges
	st.ensure()
	key := f.key()
	if c, ok := st.files[key]; ok && (c.loaded || c.loading) {
		return
	}
	if f.HasSnapshot {
		st.seq++
		st.seqs[key] = st.seq
		st.files[key] = agentChangeContent{text: f.AfterText, before: f.BeforeText, snapshot: true, loaded: true}
		return
	}
	read, ok := a.agentChangeReader(f)
	if !ok {
		st.files[key] = agentChangeContent{err: i18n.T("Host is offline", "Host 离线，无法读取文件"), loaded: true}
		return
	}
	st.seq++
	seq := st.seq
	st.seqs[key] = seq
	st.files[key] = agentChangeContent{loading: true}
	chatID := f.Origin.ChatID
	go func() {
		text, errText := read()
		a.submit(func() {
			if a.activeChatID != chatID {
				return
			}
			st.ensure()
			if st.seqs[key] != seq {
				return
			}
			switch {
			case errText != "":
				st.files[key] = agentChangeContent{err: errText, loaded: true}
			case len(text) > agentChangeMaxBytes || strings.IndexByte(text, 0) >= 0:
				st.files[key] = agentChangeContent{err: i18n.T("File is too large to diff here", "文件过大，无法在此对比"), loaded: true}
			default:
				st.files[key] = agentChangeContent{text: text, loaded: true}
			}
			a.publishUI()
		})
	}()
}

// agentChangeReader resolves the host read for one changed file: a remote
// chat reads its host project by relative path, a local chat reads its
// resolved absolute path through its files source. The returned reader
// captures only plain values, so the goroutine holds no UI state.
func (a *App) agentChangeReader(f agentChangeFile) (func() (string, string), bool) {
	if isRemoteFilesTarget(f.Origin.Target) {
		files, ref, ok := a.agentChangeRemoteSource()
		if !ok {
			return nil, false
		}
		rel := f.Path
		return func() (string, string) {
			ctx, cancel := context.WithTimeout(context.Background(), filesTimeout)
			defer cancel()
			reply, err := files.Read(ctx, ref, rel)
			if err != nil || reply.Binary || reply.Truncated {
				return "", agentChangeReadErr(err)
			}
			return reply.Text, ""
		}, true
	}
	source, ok := a.filesSourceFor(f.Origin.Target)
	if !ok || source.files == nil {
		return nil, false
	}
	rel, ok := filesHostRel(f.Origin.Target.Root, f.Abs)
	if !ok || rel == "" {
		return nil, false
	}
	files, ref := source.files, source.ref
	return func() (string, string) {
		ctx, cancel := context.WithTimeout(context.Background(), filesTimeout)
		defer cancel()
		reply, err := files.Read(ctx, ref, rel)
		if err != nil || reply.Binary || reply.Truncated {
			return "", agentChangeReadErr(err)
		}
		return reply.Text, ""
	}, true
}

func agentChangeReadErr(err error) string {
	if err != nil {
		return i18n.T("Could not read the file", "无法读取文件") + ": " + err.Error()
	}
	return i18n.T("Could not read the file", "无法读取文件")
}

// agentChangeToggle is the composer's Agent changes action, beside the
// panel and terminal toggles: icon, the word 改动 and how many files this
// conversation touched. One click opens or closes the journal card.
func (a *App) agentChangeToggle() {
	sum := sel(a, a.agentChangeSummary)
	open := sel(a, a.agentChangesOpen)
	b := ui.ButtonBase().KeepFocus().Label("agent changes toggle").
		Tooltip(i18n.T("Agent changes in this conversation", "查看本会话 Agent 的改动")).
		Style(s.Height(24), s.NoShrink(true), s.Padding(0, 8), s.Gap(5), s.Radius(6),
			s.Align(s.Center), s.Background(s.Transparent), s.Hover(s.Background(s.Palette.SurfaceHover)))
	b.Children(func() {
		ui.Dynamic(func() {
			v := sum.Get()
			color := s.Palette.TextMuted
			if open.Get() {
				color = s.Palette.Text
			}
			ui.Icon(iconChatDiff).Style(s.FontSize(12), s.TextColor(color))
			ui.Text(i18n.T("Changes", "改动")).Style(s.FontSize(10.5), s.TextColor(color), s.SingleLine(true))
			if v.files > 0 {
				ui.Textf("%d", v.files).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			}
			if v.added > 0 {
				ui.Textf("+%d", v.added).Style(s.Font("monospace"), s.FontSize(10), s.TextColor(s.Palette.Success), s.SingleLine(true))
			}
			if v.deleted > 0 {
				ui.Textf("−%d", v.deleted).Style(s.Font("monospace"), s.FontSize(10), s.TextColor(s.Palette.Danger), s.SingleLine(true))
			}
		})
	})
	b.OnClick(func() {
		a.toggleAgentChanges()
		a.publishUI()
	})
}

// agentChangesPanel is the right card's Agent journal: one row per file
// the Agent touched in this conversation, newest activity last, each
// expanding to the whole file's before/after diff (unchanged lines
// collapsed and expandable in place) or, when the before-text cannot be
// rebuilt exactly, to the edits' own snippets with an honest note.
// agentChangesSnapshot is everything the panel draws from in one memo:
// the journal's files plus each file's expansion, whole-file choice and
// loaded or loading state, so a click or a finished read repaints the
// list without a publish round-trip of its own.
type agentChangesSnapshot struct {
	files    []agentChangeFile
	contents map[string]agentChangeContent
	expanded map[string]bool
	whole    map[string]bool
}

func sameAgentChangesSnapshot(x, y agentChangesSnapshot) bool {
	if !sameAgentChangeFiles(x.files, y.files) {
		return false
	}
	if !reflect.DeepEqual(x.expanded, y.expanded) || !reflect.DeepEqual(x.whole, y.whole) {
		return false
	}
	return reflect.DeepEqual(x.contents, y.contents)
}

func (a *App) agentChangesSnapshot() agentChangesSnapshot {
	st := &a.agentChanges
	st.ensure()
	contents := make(map[string]agentChangeContent, len(st.files))
	for k, v := range st.files {
		contents[k] = v
	}
	expanded := make(map[string]bool, len(st.expanded))
	for k, v := range st.expanded {
		expanded[k] = v
	}
	whole := make(map[string]bool, len(st.whole))
	for k, v := range st.whole {
		whole[k] = v
	}
	return agentChangesSnapshot{files: a.agentChangeFiles(), contents: contents, expanded: expanded, whole: whole}
}

func (a *App) agentChangesPanel() {
	snap := selFunc(a, a.agentChangesSnapshot, sameAgentChangesSnapshot)
	ui.Column().Label("agent changes panel").Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
		a.chatToolHeader("agent changes header", func() {
			ui.Text(i18n.T("Agent changes", "Agent 改动")).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(500), s.TextColor(s.Palette.Text), s.SingleLine(true))
			ui.Row().Style(s.Grow(1))
			iconButton(jui.IconRefresh, "refresh agent changes", i18n.T("Refresh", "刷新"), false, func() {
				st := &a.agentChanges
				st.ensure()
				st.files = map[string]agentChangeContent{}
				a.loadAgentChangeFiles()
				a.publishUI()
			})
		})
		ui.Dynamic(func() {
			list := snap.Get().files
			if len(list) == 0 {
				ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(4), s.Padding(16)).Children(func() {
					ui.Text(i18n.T("No agent changes yet", "还没有 Agent 改动")).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(500), s.TextColor(s.Palette.TextMuted))
					ui.Text(i18n.T("Files the Agent writes or edits in this conversation appear here", "Agent 在本会话写过或改过的文件会出现在这里")).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted))
				})
				return
			}
			ui.ScrollView().Label("agent change list").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(4, 4, 6, 4)).Children(func() {
					for _, f := range list {
						a.agentChangeRow(f)
					}
				})
			})
		})
	})
}

func (a *App) agentChangeRow(f agentChangeFile) {
	key := f.key()
	st := &a.agentChanges
	st.ensure()
	open := st.expanded[key]
	added, deleted := agentOpsCounts(f.Ops)
	dir, name := splitChatChangePath(f.Path)
	row := ui.ButtonBase().Style(s.Width(s.Fill), s.Height(jui.RowHeightList), s.Padding(0, 8), s.Radius(6), s.Gap(6),
		s.When(open, s.Background(s.Palette.SurfacePressed)),
		s.When(!open, s.Hover(s.Background(s.Palette.SurfaceHover)))).
		Label("agent change row " + f.Path).Tooltip(f.Path)
	row.Children(func() {
		spans := make([]ui.Span, 0, 2)
		if dir != "" {
			spans = append(spans, ui.Span{Text: dir, Style: s.Of(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(s.Palette.TextMuted))})
		}
		spans = append(spans, ui.Span{Text: name, Style: s.Of(s.Font("monospace"), s.FontSize(textSize(textCode, -0.5)), s.TextColor(s.Palette.Text))})
		ui.Spans(spans).Style(s.SingleLine(true), s.Grow(1), s.MinWidth(0)).Tooltip(f.Path)
		if added > 0 {
			ui.Textf("+%d", added).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(s.Palette.Success), s.SingleLine(true), s.NoShrink(true))
		}
		if deleted > 0 {
			ui.Textf("−%d", deleted).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(s.Palette.Danger), s.SingleLine(true), s.NoShrink(true))
		}
		if f.Confidence == "inferred" {
			ui.Text(i18n.T("inferred", "推断")).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.NoShrink(true)).
				Tooltip(i18n.T("Attributed while this was the only active file-writing tool", "仅在该工具独占写文件时推断归属"))
		}
		if len(f.Ops) > 1 {
			ui.Textf("%d 次编辑", len(f.Ops)).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.NoShrink(true))
		}
	})
	row.OnClick(func() {
		st.ensure()
		if st.expanded[key] {
			st.expanded[key] = false
		} else {
			st.expanded[key] = true
			a.loadAgentChangeFile(f)
		}
		a.publishUI()
	})
	if open {
		a.agentChangeBody(f, key)
	}
}

func (a *App) agentChangeBody(f agentChangeFile, key string) {
	st := &a.agentChanges
	st.ensure()
	content := st.files[key]
	ui.Column().Style(s.Width(s.Fill)).Label("agent change diff " + f.Path).Children(func() {
		switch {
		case content.loading && !content.loaded:
			ui.Row().Style(s.Width(s.Fill), s.Height(28), s.Padding(0, 12), s.Gap(7), s.Align(s.Center)).Children(func() {
				a.spinner("agent-change-diff", s.Palette.TextMuted)
				ui.Text(i18n.T("Reading the file…", "正在读取文件…")).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted))
			})
		case !content.loaded || content.err != "":
			msg := content.err
			if msg == "" {
				msg = i18n.T("Could not read the file", "无法读取文件")
			}
			ui.Text(msg).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.Danger), s.Width(s.Fill), s.Padding(6, 12)).Selectable()
		default:
			before, ok := "", false
			if content.snapshot {
				before, ok = content.before, true
			} else {
				before, ok = agentChangeBeforeAfter(content.text, f.Ops)
			}
			if !ok {
				a.agentChangeSnippets(f)
				return
			}
			stt := newGitDiffState()
			stt.FitContent = true
			stt.ContextLines = 3
			stt.ExpansionLines = 100
			stt.ExpandUnchanged = st.whole[key]
			c := ui.Current()
			stt.Theme = gitDiffTheme(c.Theme())
			oldBuf := editor.NewBuffer(before)
			newBuf := editor.NewBuffer(content.text)
			if lang := limnEditorLanguage(f.Path); lang != nil {
				oldBuf.SetLanguage(lang)
				newBuf.SetLanguage(lang)
			}
			stt.Old, stt.New = oldBuf, newBuf
			ui.Row().Style(s.Width(s.Fill), s.Height(26), s.Padding(0, 8, 0, 12), s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Text(i18n.T("Whole-file context", "整文件上下文")).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
				ui.Spacer()
				wholeBtn := ui.ButtonBase().Label("agent change whole "+f.Path).
					Style(s.Height(20), s.Padding(0, 6), s.Radius(4), s.Align(s.Center), s.Justify(s.Center),
						s.When(st.whole[key], s.Background(s.Palette.SurfacePressed)),
						s.When(!st.whole[key], s.Hover(s.Background(s.Palette.SurfaceHover)))).
					Tooltip(i18n.T("Show the whole file", "显示整个文件"))
				wholeBtn.Children(func() {
					ui.Text(i18n.T("Whole file", "整文件")).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
				})
				wholeBtn.OnClick(func() {
					st.ensure()
					st.whole[key] = !st.whole[key]
					a.publishUI()
				})
				jui.IconButton(jui.IconFile, "agent change open file "+f.Path, i18n.T("Open file", "打开文件"), false, func() {
					a.openAgentChangeFile(f)
				}).Style(s.Width(24), s.Height(24))
				jui.IconButton(jui.IconRefresh, "agent change retry "+f.Path, i18n.T("Refresh", "刷新"), false, func() {
					delete(st.files, key)
					a.loadAgentChangeFile(f)
					a.publishUI()
				}).Style(s.Width(24), s.Height(24))
			})
			editor.DiffView(stt).Style(s.Width(s.Fill))
		}
	})
}

// agentChangeSnippets is the honest fallback: the edits' own old/new
// spans, when the file's before-text cannot be rebuilt exactly.
func (a *App) agentChangeSnippets(f agentChangeFile) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(4), s.Padding(6, 12, 8, 12)).Children(func() {
		ui.Text(i18n.T("The file changed outside these edits, so only the edits themselves can be shown", "该文件在此之外还有改动，这里只显示编辑本身")).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted))
		for i, op := range f.Ops {
			_ = i
			switch op.Kind {
			case "write":
				ui.Text(i18n.T("Wrote the whole file", "写入了整个文件")).Style(s.FontSize(textSize(textInterface, -1)), s.FontWeight(500), s.TextColor(s.Palette.TextMuted))
				agentChangeSnippetText(op.NewText, s.Palette.Success)
			case "replace":
				if op.OldText != "" {
					agentChangeSnippetText(op.OldText, s.Palette.Danger)
				}
				if op.NewText != "" {
					agentChangeSnippetText(op.NewText, s.Palette.Success)
				}
			case "patch":
				agentChangeSnippetText(strings.TrimSuffix(op.Patch, "\n"), s.Palette.TextMuted)
			}
		}
	})
}

func agentChangeSnippetText(text string, color s.Color) {
	ui.TextArea(ui.NewSignal(text)).ReadOnly(true).Style(s.Width(s.Fill), s.Font("monospace"), s.FontSize(textSize(textCode, -0.5)), s.TextColor(color), s.BorderWidth(0), s.Background(s.Transparent), s.Padding(2, 6))
}

// openAgentChangeFile opens the changed file in the Files tab at its
// first edited line, through the same navigation a chat file link uses.
func (a *App) openAgentChangeFile(f agentChangeFile) {
	line := 0
	for _, op := range f.Ops {
		if op.Kind == "patch" {
			for _, h := range agentPatchHunks(op.Patch) {
				if h.newStart > 0 {
					line = h.newStart
					break
				}
			}
		}
		if line > 0 {
			break
		}
	}
	ref := chatFileRef{Path: f.Path, Line: line}
	if isRemoteFilesTarget(f.Origin.Target) {
		a.openRemoteChatFile(f.Origin, ref, nil)
		return
	}
	a.openChatFile(f.Origin, ref, nil)
}

// agentPatchHunk is one hunk of an Agent edit's own patch, with the
// starts an apply_patch body may omit. git.ParseReviewHunks only reads
// numbered @@ headers, so the journal parses its own.
type agentPatchHunk struct {
	oldStart, oldLines, newStart, newLines int
	lines                                  []string
}

func agentPatchHunks(patch string) []agentPatchHunk {
	var hunks []agentPatchHunk
	var cur *agentPatchHunk
	for _, line := range strings.Split(strings.TrimSuffix(patch, "\n"), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "@@" && strings.HasPrefix(fields[1], "-") {
			oldStart, oldLines := agentPatchRange(fields[1], 1)
			newStart, newLines := 1, 1
			if len(fields) >= 3 && strings.HasPrefix(fields[2], "+") {
				newStart, newLines = agentPatchRange(fields[2], 1)
			}
			hunks = append(hunks, agentPatchHunk{oldStart: oldStart, oldLines: oldLines, newStart: newStart, newLines: newLines})
			cur = &hunks[len(hunks)-1]
			continue
		}
		if line == "@@" {
			hunks = append(hunks, agentPatchHunk{})
			cur = &hunks[len(hunks)-1]
			continue
		}
		if cur != nil && line != "" && (line[0] == '+' || line[0] == '-' || line[0] == ' ' || line[0] == '\\') {
			cur.lines = append(cur.lines, line)
		}
	}
	return hunks
}

func agentPatchRange(s string, fallback int) (start, lines int) {
	start, lines = fallback, 1
	rest := s[1:]
	if i := strings.IndexByte(rest, ','); i >= 0 {
		lines = agentPatchNum(rest[i+1:], 1)
		rest = rest[:i]
	}
	return agentPatchNum(rest, fallback), lines
}

func agentPatchNum(s string, fallback int) int {
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return fallback
		}
		n = n*10 + int(c-'0')
	}
	if n == 0 {
		return fallback
	}
	return n
}

// reverseAgentPatch applies a patch backwards to the current text,
// verifying every context and added line it walks past. An unnumbered
// hunk is located by its context instead of a stale line number.
func reverseAgentPatch(patch, cur string) (string, bool) {
	lines := reviewFileLines(cur)
	hunks := agentPatchHunks(patch)
	for hi := len(hunks) - 1; hi >= 0; hi-- {
		h := hunks[hi]
		next, ok := reverseAgentHunk(lines, h)
		if !ok {
			return "", false
		}
		lines = next
	}
	return reviewJoinLines(lines), true
}

func reverseAgentHunk(lines []string, h agentPatchHunk) ([]string, bool) {
	var wantNew, wantOld []string
	for _, line := range h.lines {
		switch line[0] {
		case '+':
			wantNew = append(wantNew, line[1:])
		case '-':
			wantOld = append(wantOld, line[1:])
		case ' ':
			wantNew = append(wantNew, line[1:])
			wantOld = append(wantOld, line[1:])
		}
	}
	at := -1
	if h.newStart > 0 || h.oldStart > 0 {
		start := h.newStart - 1
		if h.newStart == 0 {
			start = h.oldStart
		}
		if start >= 0 && start+len(wantNew) <= len(lines) && equalStrings(lines[start:start+len(wantNew)], wantNew) {
			at = start
		}
	}
	if at < 0 {
		for i := len(lines) - len(wantNew); i >= 0; i-- {
			if equalStrings(lines[i:i+len(wantNew)], wantNew) {
				at = i
				break
			}
		}
	}
	if at < 0 {
		return nil, false
	}
	out := make([]string, 0, len(lines)+len(wantOld)-len(wantNew))
	out = append(out, lines[:at]...)
	out = append(out, wantOld...)
	out = append(out, lines[at+len(wantNew):]...)
	return out, true
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
