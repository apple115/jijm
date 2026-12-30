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

const agentChangeMaxBytes = 512 * 1024

type agentChangeFile struct {
	Path           string
	Abs            string
	Origin         chatFileOrigin
	Ops            []chatFileEdit
	BeforeSnapshot string
	AfterSnapshot  string
	BeforeText     string
	AfterText      string
	HasSnapshot    bool
	Counted        bool
	Added          int
	Deleted        int
	Confidence     string
}

func (f agentChangeFile) key() string {
	return f.Origin.ChatID + "\x00" + f.Abs + "\x00" + f.Path
}

func agentChangeKeyFor(origin chatFileOrigin, rel string) string {
	abs := rel
	if !isRemoteFilesTarget(origin.Target) {
		abs = resolvedChatFile(origin.Target.Root, rel)
	}
	return origin.ChatID + "\x00" + abs + "\x00" + rel
}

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
	diffs    map[string]agentChangeDiffCache
}

// agentChangeDiffCache holds a DiffState built for one pair of texts.
// The editor's DiffState is meant to be kept across frames: it caches
// the computed diff, highlights and expanded separators, all of which
// a freshly made state per render would redo (and lose) every frame.
type agentChangeDiffCache struct {
	sig   string
	state *editor.DiffState
}

func (st *agentChangesState) diffState(key, sig string, build func() *editor.DiffState) *editor.DiffState {
	st.ensure()
	if c, ok := st.diffs[key]; ok && c.sig == sig && c.state != nil {
		return c.state
	}
	state := build()
	st.diffs[key] = agentChangeDiffCache{sig: sig, state: state}
	return state
}

func agentChangeTextsSig(a, b string) string {
	h := sha256.New()
	h.Write([]byte(a))
	h.Write([]byte{0})
	h.Write([]byte(b))
	return hex.EncodeToString(h.Sum(nil)[:8])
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
	if st.diffs == nil {
		st.diffs = map[string]agentChangeDiffCache{}
	}
}

func (a *App) agentChangeFiles() []agentChangeFile {
	chat := a.active()
	items := a.chat
	if len(items) == 0 && chat != nil {
		items = chat.items
	}
	origin := a.chatFileOriginFor(chat)
	var out []agentChangeFile
	var allSnap []bool
	index := map[string]int{}
	addRef := func(ref chatFileRef) {
		if !ref.Tool || ref.Dir {
			return
		}
		path, ok := a.chatChangePath(origin, ref.Path)
		if !ok {
			return
		}
		abs := path
		if !isRemoteFilesTarget(origin.Target) {
			abs = resolvedChatFile(origin.Target.Root, ref.Path)
		}
		key := origin.ChatID + "\x00" + abs + "\x00" + path
		at, seen := index[key]
		if !seen {
			if len(out) >= chatFileLimit {
				return
			}
			at = len(out)
			index[key] = at
			out = append(out, agentChangeFile{Path: path, Abs: abs, Origin: origin})
			allSnap = append(allSnap, true)
		}
		if len(ref.Ops) > 0 {
			out[at].Ops = append(out[at].Ops, ref.Ops...)
		} else if ref.Tool && strings.TrimSpace(ref.Patch) != "" {
			out[at].Ops = append(out[at].Ops, chatFileEdit{Kind: "patch", Patch: ref.Patch})
		}
		if ref.Counted {
			out[at].Added += ref.Added
			out[at].Deleted += ref.Deleted
			out[at].Counted = true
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
	if chat != nil && chat.docChangesLoaded && chat.docHasMoreBefore && len(chat.docFileChanges) > 0 {
		for _, ref := range chat.docFileChanges {
			addRef(ref)
		}
		return out
	}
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
				refs = nil
			}
		}
		for _, ref := range refs {
			addRef(ref)
		}
	}
	return out
}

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

func (a *App) agentChangeCounts(f agentChangeFile) (added, deleted int) {
	st := &a.agentChanges
	st.ensure()
	key, sig := f.key(), agentChangeFileSig(f)
	if c, ok := st.counts[key]; ok && c.sig == sig {
		return c.added, c.deleted
	}
	if f.HasSnapshot {
		switch {
		case f.BeforeText != "" || f.AfterText != "":
			added, deleted = core.LineDiffCounts(f.BeforeText, f.AfterText)
		case st.files[key].loaded && st.files[key].snapshot && st.files[key].err == "":
			added, deleted = core.LineDiffCounts(st.files[key].before, st.files[key].text)
		case f.Counted:
			added, deleted = f.Added, f.Deleted
		default:
			added, deleted = agentOpsCounts(f.Ops)
		}
	} else if f.Counted && len(f.Ops) == 0 {
		added, deleted = f.Added, f.Deleted
	} else {
		added, deleted = agentOpsCounts(f.Ops)
	}
	st.counts[key] = agentChangeCachedCounts{sig: sig, added: added, deleted: deleted}
	return added, deleted
}

func agentOpsCounts(ops []chatFileEdit) (added, deleted int) {
	return core.CountFileEditLines(ops)
}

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

func (a *App) agentChangesOpen() bool {
	if a.workbenchPage == pageGit || !a.chatDeskVisible() {
		return false
	}
	if a.activeBotChat() != nil {
		return false
	}
	return a.git.open && a.inspector.tab == inspectorAgentChanges
}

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

func (a *App) toggleAgentChanges() {
	if a.agentChangesOpen() {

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

func (a *App) loadAgentChangeFile(f agentChangeFile) {
	st := &a.agentChanges
	st.ensure()
	key := f.key()
	sig := agentChangeFileSig(f)
	if c, ok := st.files[key]; ok && c.sig == sig && (c.loaded || c.loading) {
		return
	}
	if f.HasSnapshot {
		if f.BeforeText != "" || f.AfterText != "" {
			st.seq++
			st.seqs[key] = st.seq
			st.files[key] = agentChangeContent{sig: sig, text: f.AfterText, before: f.BeforeText, snapshot: true, loaded: true}
			return
		}
		if a.localDocs != nil {
			st.seq++
			seq := st.seq
			st.seqs[key] = seq
			st.files[key] = agentChangeContent{sig: sig, snapshot: true, loading: true}
			chatID := f.Origin.ChatID
			beforeID, afterID := f.BeforeSnapshot, f.AfterSnapshot
			service := a.localDocs
			go func() {
				bData, bOK, bErr := service.LoadChatSnapshot(chatID, beforeID)
				aData, aOK, aErr := service.LoadChatSnapshot(chatID, afterID)
				a.submit(func() {
					if a.activeChatID != chatID {
						return
					}
					st.ensure()
					if st.seqs[key] != seq {
						return
					}
					if bErr != nil || aErr != nil || !bOK || !aOK {
						st.files[key] = agentChangeContent{
							sig: sig, snapshot: true, loaded: true,
							err: i18n.T("Edit only (not local)", "仅显示编辑（非本机）"),
						}
					} else if len(bData) > agentChangeMaxBytes || len(aData) > agentChangeMaxBytes {
						st.files[key] = agentChangeContent{
							sig: sig, snapshot: true, loaded: true,
							err: i18n.T("Too large to diff", "文件过大"),
						}
					} else {
						st.files[key] = agentChangeContent{
							sig: sig, before: string(bData), text: string(aData),
							snapshot: true, loaded: true,
						}
					}
					a.publishUI()
				})
			}()
			return
		}
	}
	read, ok := a.agentChangeReader(f)
	if !ok {
		st.files[key] = agentChangeContent{sig: sig, err: i18n.T("Host offline", "主机离线"), loaded: true}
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
				st.files[key] = agentChangeContent{sig: sig, err: i18n.T("Too large to diff", "文件过大"), loaded: true}
			default:
				st.files[key] = agentChangeContent{sig: sig, text: text, loaded: true}
			}
			a.publishUI()
		})
	}()
}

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
		return i18n.T("Read failed", "读取失败") + ": " + err.Error()
	}
	return i18n.T("Read failed", "读取失败")
}

func (a *App) agentChangeToggle() {
	open := sel(a, a.agentChangesOpen)
	a.chatStatusToggle("agent changes toggle", i18n.T("Agent changes", "Agent 改动"), open, iconChatDiff, func() {
		a.toggleAgentChanges()
		a.publishUI()
	})
}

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
					ui.Text(i18n.T("No changes", "无改动")).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(500), s.TextColor(s.Palette.TextMuted))
					ui.Text("").Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted))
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
				Tooltip(i18n.T("Inferred writer", "独占写入推断"))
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
			switch {
			case f.BeforeText != "" || f.AfterText != "":
				before, after, ready, ok = f.BeforeText, f.AfterText, true, true
			case content.loading && !content.loaded:
				ui.Row().Style(s.Width(s.Fill), s.Height(28), s.Padding(0, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
					a.spinner("agent-change-diff", s.Palette.TextMuted)
					ui.Text(i18n.T("Loading…", "加载中…")).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted))
				})
				return
			case content.loaded && content.err == "":
				before, after, ready, ok = content.before, content.text, true, true
			case content.loaded && content.err != "":
				if len(f.Ops) > 0 {
					a.agentChangeSnippets(f, content.err)
					return
				}
				ui.Text(content.err).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.Danger), s.Width(s.Fill), s.Padding(jui.Space8, jui.Space12)).Selectable()
				return
			default:
				a.loadAgentChangeFile(f)
				return
			}
		} else {
			switch {
			case content.loading && !content.loaded:
				ui.Row().Style(s.Width(s.Fill), s.Height(28), s.Padding(0, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
					a.spinner("agent-change-diff", s.Palette.TextMuted)
					ui.Text(i18n.T("Loading…", "加载中…")).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted))
				})
				return
			case !content.loaded || content.err != "":
				if content.loaded && content.err != "" && len(f.Ops) > 0 {
					a.agentChangeSnippets(f, content.err)
					return
				}
				msg := content.err
				if msg == "" {
					msg = i18n.T("Read failed", "读取失败")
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
		stt := st.diffState(key, agentChangeTextsSig(before, after), func() *editor.DiffState {
			s := newGitDiffState()
			s.FitContent = true
			s.ContextLines = 3
			s.ExpansionLines = 100
			oldBuf := editor.NewBuffer(before)
			newBuf := editor.NewBuffer(after)
			if lang := limnEditorLanguage(f.Path); lang != nil {
				oldBuf.SetLanguage(lang)
				newBuf.SetLanguage(lang)
			}
			s.Old, s.New = oldBuf, newBuf
			return s
		})
		stt.ExpandUnchanged = st.whole[key]
		stt.Theme = gitDiffTheme(ui.Untrack(func() *ui.Theme { return ui.Current().Theme() }))
		ui.Row().Style(s.Width(s.Fill), s.Height(26), s.Padding(0, jui.Space8, 0, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
			ui.Text(i18n.T("Full file", "整文件")).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			ui.Spacer()
			wholeBtn := ui.ButtonBase().Label("agent change whole "+f.Path).
				Style(s.Height(20), s.Padding(0, jui.Space8), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Justify(s.Center),
					s.When(st.whole[key], s.Background(s.Palette.SurfacePressed)),
					s.When(!st.whole[key], s.Hover(s.Background(s.Palette.SurfaceHover)))).
				Tooltip("")
			wholeBtn.Children(func() {
				ui.Text(i18n.T("Full file", "整文件")).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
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
		a.agentChangeDiffView(stt, f.Path)
	})
}

// agentChangeDiffView renders a diff. On mobile the content is two
// screen-widths wide inside a sideways scroller, so long lines wrap
// later and the rest can be read by swiping instead of folding tight.
func (a *App) agentChangeDiffView(stt *editor.DiffState, path string) {
	if !a.mobileMode {
		editor.DiffView(stt).Style(s.Width(s.Fill))
		return
	}
	size := ui.Current().Size()
	ui.ScrollView().Label("agent change diff scroll "+path).Style(s.Width(s.Fill), s.Direction(s.Horizontal), s.Overflow(s.ScrollX)).Children(func() {
		editor.DiffView(stt).Style(s.Width(func() s.Length {
			w := size.Get().Width
			if w <= 0 {
				w = 390
			}
			return s.Length(w * 2)
		}))
	})
}

func (a *App) agentChangeSnippets(f agentChangeFile, note string) {
	if note == "" {
		note = i18n.T("External edits · diff only", "含外部改动，仅示编辑")
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space4), s.Padding(jui.Space8, jui.Space12, jui.Space8, jui.Space12)).Children(func() {
		ui.Text(note).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted))
		for _, op := range f.Ops {
			switch op.Kind {
			case "write":
				ui.Text(i18n.T("Full write", "整文件写入")).Style(s.FontSize(textSize(textInterface, -1)), s.FontWeight(500), s.TextColor(s.Palette.TextMuted))
				a.agentChangeSnippetLines(core.SplitLines(op.NewText), '+')
			case "replace":
				if op.OldText != "" {
					a.agentChangeSnippetLines(core.SplitLines(op.OldText), '-')
				}
				if op.NewText != "" {
					a.agentChangeSnippetLines(core.SplitLines(op.NewText), '+')
				}
			case "patch":
				a.agentChangePatchSnippet(f, op.Patch)
			}
		}
	})
}

func (a *App) agentChangePatchSnippet(f agentChangeFile, patch string) {
	if patches, err := editor.ParsePatch(patch); err == nil {
		rendered := false
		st := &a.agentChanges
		for i := range patches {
			p := patches[i]
			if len(p.Hunks) == 0 {
				continue
			}
			patchKey := fmt.Sprintf("%s\x00patch\x00%d", f.key(), i)
			stt := st.diffState(patchKey, agentChangeTextsSig(patch, f.Path), func() *editor.DiffState {
				s := newGitDiffState()
				s.FitContent = true
				s.SetPatch(p)
				if lang := limnEditorLanguage(f.Path); lang != nil {
					s.Old.SetLanguage(lang)
					s.New.SetLanguage(lang)
				}
				return s
			})
			stt.Theme = gitDiffTheme(ui.Untrack(func() *ui.Theme { return ui.Current().Theme() }))
			a.agentChangeDiffView(stt, f.Path)
			rendered = true
		}
		if rendered {
			return
		}
	}
	// Non-unified patches (e.g. Codex apply_patch): show each hunk line with
	// its own sign gutter so wrapped lines stay aligned under the text.
	hunks := core.ParsePatchHunks(patch)
	if len(hunks) == 0 {
		a.agentChangeSnippetLines(core.SplitLines(strings.TrimSuffix(patch, "\n")), ' ')
		return
	}
	for _, h := range hunks {
		if h.HasRange {
			ui.Text(fmt.Sprintf("@@ -%d,%d +%d,%d @@", h.OldStart, h.OldLines, h.NewStart, h.NewLines)).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(s.Palette.TextMuted), s.Padding(jui.Space4, 0, jui.SpaceTight, 0))
		}
		for _, line := range h.Lines {
			if line == "" || line[0] == '\\' {
				continue
			}
			a.agentChangeDiffLine(line[0], line[1:])
		}
	}
}

func (a *App) agentChangeSnippetLines(lines []string, kind byte) {
	if len(lines) == 0 {
		return
	}
	rows := func(width func() s.Length) {
		ui.Column().Style(s.Width(width), s.Gap(jui.SpaceTight)).Children(func() {
			for _, line := range lines {
				a.agentChangeDiffLine(kind, line)
			}
		})
	}
	if !a.mobileMode {
		rows(func() s.Length { return s.Fill })
		return
	}
	size := ui.Current().Size()
	ui.ScrollView().Label("agent change snippet scroll").Style(s.Width(s.Fill), s.Direction(s.Horizontal), s.Overflow(s.ScrollX)).Children(func() {
		rows(func() s.Length {
			w := size.Get().Width
			if w <= 0 {
				w = 390
			}
			return s.Length(w * 2)
		})
	})
}

func (a *App) agentChangeDiffLine(kind byte, text string) {
	fg, bg, sign := s.Palette.TextMuted, s.Transparent, ""
	switch kind {
	case '+':
		fg, bg, sign = s.Palette.Success, s.Palette.Success.Alpha(0.10), "+"
	case '-':
		fg, bg, sign = s.Palette.Danger, s.Palette.Danger.Alpha(0.10), "-"
	}
	if text == "" {
		text = " "
	}
	ui.Row().Style(s.Width(s.Fill), s.Background(bg), s.Radius(jui.RadiusXS), s.Padding(0, jui.Space4), s.Gap(jui.Space4)).Children(func() {
		ui.Text(sign).Style(s.Width(12), s.Font("monospace"), s.FontSize(textSize(textCode, -0.5)), s.TextColor(fg), s.SingleLine(true), s.NoShrink(true))
		ui.Text(text).Selectable().Style(s.Grow(1), s.MinWidth(0), s.Font("monospace"), s.FontSize(textSize(textCode, -0.5)), s.TextColor(s.Palette.Text))
	})
}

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
