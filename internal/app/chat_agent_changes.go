package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"reflect"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"jijm/internal/core"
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
	Path           string // project-relative, slash-separated, as chatChangePath names it
	Abs            string // resolved path on the origin's machine (local targets only)
	Origin         chatFileOrigin
	Ops            []chatFileEdit
	BeforeSnapshot string
	AfterSnapshot  string
	BeforeText     string
	AfterText      string
	HasSnapshot    bool
	Confidence     string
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
	sig      string
	text     string
	snapshot bool
	before   string
	err      string
	loaded   bool
	loading  bool
}

func agentChangeFileSig(f agentChangeFile) string {
	h := sha256.New()
	fmt.Fprintf(h, "%t|%s|%s|%d|", f.HasSnapshot, f.BeforeSnapshot, f.AfterSnapshot, len(f.Ops))
	h.Write([]byte(f.BeforeText))
	h.Write([]byte{0})
	h.Write([]byte(f.AfterText))
	for _, op := range f.Ops {
		fmt.Fprintf(h, "\x00%s|%t|%t|%t|%t|", op.Kind, op.AddFile, op.DeleteFile, op.ReplaceAll, op.Overwrite)
		h.Write([]byte(op.OldText))
		h.Write([]byte{0})
		h.Write([]byte(op.NewText))
		h.Write([]byte{0})
		h.Write([]byte(op.Patch))
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

type agentChangeCachedCounts struct {
	sig            string
	added, deleted int
}

type agentChangesState struct {
	files    map[string]agentChangeContent
	seqs     map[string]int
	seq      int
	expanded map[string]bool
	whole    map[string]bool
	counts   map[string]agentChangeCachedCounts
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
	if st.counts == nil {
		st.counts = map[string]agentChangeCachedCounts{}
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
	var allSnap []bool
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
			abs := path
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
				allSnap = append(allSnap, true)
			}
			if len(ref.Ops) > 0 {
				out[at].Ops = append(out[at].Ops, ref.Ops...)
			} else if ref.Tool && strings.TrimSpace(ref.Patch) != "" {
				// The host's real-time file monitor records shell-written
				// files as before/after patches; they are the same op shape.
				out[at].Ops = append(out[at].Ops, chatFileEdit{Kind: "patch", Patch: ref.Patch})
			}
			if ref.BeforeSnapshot != "" && ref.AfterSnapshot != "" {
				if allSnap[at] {
					if !out[at].HasSnapshot {
						out[at].BeforeText = ref.BeforeText
						out[at].BeforeSnapshot = ref.BeforeSnapshot
						out[at].HasSnapshot = true
					}
					out[at].AfterText = ref.AfterText
					out[at].AfterSnapshot = ref.AfterSnapshot
				}
				out[at].Confidence = strongerAgentConfidence(out[at].Confidence, ref.Confidence)
			} else {
				allSnap[at] = false
				out[at].HasSnapshot = false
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
			x[i].BeforeSnapshot != y[i].BeforeSnapshot || x[i].AfterSnapshot != y[i].AfterSnapshot ||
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
		added, deleted := a.agentChangeCounts(f)
		sum.added += added
		sum.deleted += deleted
	}
	return sum
}

// agentChangeCounts memoizes one file's line totals by its content signature.
// The summary is selected on every UI publish (one per frame while an agent
// streams), and diffing an unchanged snapshot again on each frame saturates
// the UI thread.
func (a *App) agentChangeCounts(f agentChangeFile) (added, deleted int) {
	st := &a.agentChanges
	st.ensure()
	key, sig := f.key(), agentChangeFileSig(f)
	if c, ok := st.counts[key]; ok && c.sig == sig {
		return c.added, c.deleted
	}
	if f.HasSnapshot {
		added, deleted = core.LineDiffCounts(f.BeforeText, f.AfterText)
	} else {
		added, deleted = agentOpsCounts(f.Ops)
	}
	st.counts[key] = agentChangeCachedCounts{sig: sig, added: added, deleted: deleted}
	return added, deleted
}

// agentOpsCounts totals an edit list's own line changes. A write counts
// only its additions: what it overwrote is not in the input.
func agentOpsCounts(ops []chatFileEdit) (added, deleted int) {
	return core.CountFileEditLines(ops)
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
			if i == 0 && !op.Overwrite {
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
// inverted; a repeated newText is ambiguous and falls back to snippets.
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
	if strings.Count(text, newText) != 1 {
		return "", false
	}
	at := strings.Index(text, newText)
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
	a.syncIPadToolsDrawer()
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
	sig := agentChangeFileSig(f)
	if c, ok := st.files[key]; ok && c.sig == sig && (c.loaded || c.loading) {
		return
	}
	if f.HasSnapshot {
		st.seq++
		st.seqs[key] = st.seq
		st.files[key] = agentChangeContent{sig: sig, text: f.AfterText, before: f.BeforeText, snapshot: true, loaded: true}
		return
	}
	read, ok := a.agentChangeReader(f)
	if !ok {
		st.files[key] = agentChangeContent{sig: sig, err: i18n.T("Host is offline", "Host 离线，无法读取文件"), loaded: true}
		return
	}
	st.seq++
	seq := st.seq
	st.seqs[key] = seq
	st.files[key] = agentChangeContent{sig: sig, loading: true}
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
				st.files[key] = agentChangeContent{sig: sig, err: errText, loaded: true}
			case len(text) > agentChangeMaxBytes || strings.IndexByte(text, 0) >= 0:
				st.files[key] = agentChangeContent{sig: sig, err: i18n.T("File is too large to diff here", "文件过大，无法在此对比"), loaded: true}
			default:
				st.files[key] = agentChangeContent{sig: sig, text: text, loaded: true}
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
		Style(s.Height(24), s.NoShrink(true), s.Padding(0, jui.Space8), s.Gap(jui.Space4), s.Radius(jui.RadiusSM),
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
				ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(jui.Space4), s.Padding(jui.Space16)).Children(func() {
					ui.Text(i18n.T("No agent changes yet", "还没有 Agent 改动")).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(500), s.TextColor(s.Palette.TextMuted))
					ui.Text(i18n.T("Files the Agent writes or edits in this conversation appear here", "Agent 在本会话写过或改过的文件会出现在这里")).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted))
				})
				return
			}
			ui.ScrollView().Label("agent change list").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(jui.Space4, jui.Space4, jui.Space8, jui.Space4)).Children(func() {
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
	added, deleted := a.agentChangeCounts(f)
	dir, name := splitChatChangePath(f.Path)
	row := ui.ButtonBase().Style(s.Width(s.Fill), s.Height(jui.RowHeightList), s.Padding(0, jui.Space8), s.Radius(jui.RadiusSM), s.Gap(jui.Space8),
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
		var before, after string
		var ready, ok bool
		if f.HasSnapshot {
			before, after, ready, ok = f.BeforeText, f.AfterText, true, true
		} else {
			switch {
			case content.loading && !content.loaded:
				ui.Row().Style(s.Width(s.Fill), s.Height(28), s.Padding(0, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
					a.spinner("agent-change-diff", s.Palette.TextMuted)
					ui.Text(i18n.T("Reading the file…", "正在读取文件…")).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted))
				})
				return
			case !content.loaded || content.err != "":
				if content.loaded && content.err != "" && len(f.Ops) > 0 {
					a.agentChangeSnippets(f, content.err)
					return
				}
				msg := content.err
				if msg == "" {
					msg = i18n.T("Could not read the file", "无法读取文件")
				}
				ui.Text(msg).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.Danger), s.Width(s.Fill), s.Padding(jui.Space8, jui.Space12)).Selectable()
				return
			default:
				after = content.text
				before, ok = agentChangeBeforeAfter(content.text, f.Ops)
				ready = true
			}
		}
		if !ready {
			return
		}
		if !ok {
			a.agentChangeSnippets(f, "")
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
		newBuf := editor.NewBuffer(after)
		if lang := limnEditorLanguage(f.Path); lang != nil {
			oldBuf.SetLanguage(lang)
			newBuf.SetLanguage(lang)
		}
		stt.Old, stt.New = oldBuf, newBuf
		ui.Row().Style(s.Width(s.Fill), s.Height(26), s.Padding(0, jui.Space8, 0, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
			ui.Text(i18n.T("Whole-file context", "整文件上下文")).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			ui.Spacer()
			wholeBtn := ui.ButtonBase().Label("agent change whole "+f.Path).
				Style(s.Height(20), s.Padding(0, jui.Space8), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Justify(s.Center),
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
	})
}

// agentChangeSnippets is the honest fallback: the edits' own old/new
// spans, when the file's before-text cannot be rebuilt exactly.
func (a *App) agentChangeSnippets(f agentChangeFile, note string) {
	if note == "" {
		note = i18n.T("The file changed outside these edits, so only the edits themselves can be shown", "该文件在此之外还有改动，这里只显示编辑本身")
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space4), s.Padding(jui.Space8, jui.Space12, jui.Space8, jui.Space12)).Children(func() {
		ui.Text(note).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted))
		for i, op := range f.Ops {
			_ = i
			switch op.Kind {
			case "write":
				ui.Text(i18n.T("Wrote the whole file", "写入了整个文件")).Style(s.FontSize(textSize(textInterface, -1)), s.FontWeight(500), s.TextColor(s.Palette.TextMuted))
				a.agentChangeSnippetText(op.NewText, s.Palette.Success)
			case "replace":
				if op.OldText != "" {
					a.agentChangeSnippetText(op.OldText, s.Palette.Danger)
				}
				if op.NewText != "" {
					a.agentChangeSnippetText(op.NewText, s.Palette.Success)
				}
			case "patch":
				a.agentChangeSnippetText(strings.TrimSuffix(op.Patch, "\n"), s.Palette.TextMuted)
			}
		}
	})
}

func (a *App) agentChangeSnippetText(text string, color s.Color) {
	if a.mobileMode {
		ui.Text(text).Selectable().Style(s.Width(s.Fill), s.Font("monospace"), s.FontSize(textSize(textCode, -0.5)), s.TextColor(color), s.Padding(jui.SpaceTight, jui.Space8))
		return
	}
	ui.TextArea(ui.NewSignal(text)).ReadOnly(true).Style(s.Width(s.Fill), s.Font("monospace"), s.FontSize(textSize(textCode, -0.5)), s.TextColor(color), s.BorderWidth(0), s.Background(s.Transparent), s.Padding(jui.SpaceTight, jui.Space8))
}

// openAgentChangeFile opens the changed file in the Files tab at its
// first edited line, through the same navigation a chat file link uses.
func (a *App) openAgentChangeFile(f agentChangeFile) {
	line := 0
	for _, op := range f.Ops {
		if op.Kind == "patch" {
			for _, h := range core.ParsePatchHunks(op.Patch) {
				if h.NewStart > 0 {
					line = h.NewStart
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

// reverseAgentPatch applies a patch backwards to the current text,
// verifying every context and added line it walks past. An unnumbered
// hunk is located by unique context match instead of a stale line number.
func reverseAgentPatch(patch, cur string) (string, bool) {
	hunks := core.ParsePatchHunks(patch)
	if len(hunks) == 0 {
		return "", false
	}
	hasTrailingNL := strings.HasSuffix(cur, "\n")
	lines := core.SplitLines(cur)
	for hi := len(hunks) - 1; hi >= 0; hi-- {
		next, ok := reverseAgentHunk(lines, hunks[hi])
		if !ok {
			return "", false
		}
		lines = next
	}
	if len(lines) == 0 {
		return "", true
	}
	if hasTrailingNL {
		return core.JoinLines(lines), true
	}
	return strings.Join(lines, "\n"), true
}

func reverseAgentHunk(lines []string, h core.PatchHunk) ([]string, bool) {
	var wantNew, wantOld []string
	for _, line := range h.Lines {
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
	if len(wantNew) == 0 {
		// Pure deletion with no context lost its insertion point.
		return nil, false
	}
	at := -1
	if h.HasRange && (h.NewStart > 0 || h.OldStart > 0) {
		start := h.NewStart - 1
		if h.NewStart == 0 {
			start = h.OldStart
		}
		if start >= 0 && start+len(wantNew) <= len(lines) && equalStrings(lines[start:start+len(wantNew)], wantNew) {
			at = start
		}
	}
	if at < 0 {
		matches := 0
		for i := 0; i <= len(lines)-len(wantNew); i++ {
			if equalStrings(lines[i:i+len(wantNew)], wantNew) {
				at = i
				matches++
				if matches > 1 {
					return nil, false
				}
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
