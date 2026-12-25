package app

import (
	"context"
	"strings"
	"time"

	"jijm/internal/remote"
)

const (
	remoteBtwUnsupported = "远程主机版本过旧，请升级 host 后使用 /btw"
	btwBuiltinName       = "btw"
	btwBuiltinDesc       = "临时旁白：基于当前上下文提问，不污染主对话"
)

type chatBtwTurn struct {
	ID        string
	Question  string
	Answer    string
	Tools     []string
	Working   bool
	Error     string
	Collapsed bool
}

type chatBtwState struct {
	open    bool
	working bool
	err     string
	version uint64
	turns   []chatBtwTurn

	expanded bool
	height   float32
	dragBase float32
}

func parseBtwCommand(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "/btw") {
		return "", false
	}
	rest := trimmed[len("/btw"):]
	if rest == "" {
		return "", true
	}
	if rest[0] != ' ' && rest[0] != '\t' && rest[0] != '\n' && rest[0] != '\r' {
		return "", false
	}
	return strings.TrimSpace(rest), true
}

func (a *App) sendBtw(c *chatState, text string) {
	if c == nil {
		return
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	a.remoteSendBtw(c, text)
}

func (a *App) interruptBtw(c *chatState) {
	if c == nil || !c.btw.open {
		return
	}
	a.remoteInterruptBtw(c)
}

func (a *App) closeBtw(c *chatState) {
	if c == nil || !c.btw.open {
		return
	}
	a.remoteCloseBtw(c)
}

func (a *App) handleBtwEscape(c *chatState) bool {
	if c == nil || !c.btw.open {
		return false
	}
	if c.btw.working {
		a.interruptBtw(c)
		return true
	}
	a.closeBtw(c)
	c.composer.restoreFocus = true
	return true
}

func (a *App) insertBtwIntoComposer(c *chatState) {
	if c == nil || len(c.btw.turns) == 0 {
		return
	}
	last := c.btw.turns[len(c.btw.turns)-1]
	var b strings.Builder
	b.WriteString("（来自 /btw 旁白）\n")
	if q := strings.TrimSpace(last.Question); q != "" {
		b.WriteString("问：")
		b.WriteString(q)
		b.WriteString("\n")
	}
	if ans := strings.TrimSpace(last.Answer); ans != "" {
		b.WriteString("答：")
		b.WriteString(ans)
	}
	quote := strings.TrimSpace(b.String())
	if quote != "" {
		if existing := strings.TrimSpace(a.draft); existing != "" {
			a.draft = existing + "\n\n" + quote
		} else {
			a.draft = quote + "\n\n"
		}
		if c.meta.ID == a.activeChatID {
			c.draft = a.draft
		}
	}
	a.closeBtw(c)
	c.composer.restoreFocus = true
}

func (a *App) remoteBtwLink(c *chatState) (*remoteChatLink, string) {
	if c == nil {
		return nil, "没有打开的聊天"
	}
	l := a.remoteChatLinkForHost(c.meta.HostID)
	if l == nil {
		return nil, "远程主机未连接"
	}
	if !l.Caps().HasChatBtw() {
		return nil, remoteBtwUnsupported
	}
	return l, ""
}

func (a *App) remoteSendBtw(c *chatState, text string) {
	l, reason := a.remoteBtwLink(c)
	if l == nil {
		a.notify(reason, true)
		return
	}

	for i := range c.btw.turns {
		c.btw.turns[i].Collapsed = true
	}
	c.btw.open = true
	c.btw.working = true
	c.btw.err = ""
	a.publishUI()
	chatID := c.meta.ID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := l.Call(ctx, "chat.btw.send", map[string]any{
			"chat_id": chatID,
			"text":    text,
		}, nil)
		if err != nil {
			a.submit(func() {
				c.btw.working = false
				c.btw.err = err.Error()
				a.publishUI()
			})
		}
	}()
}

func (a *App) remoteInterruptBtw(c *chatState) {
	l, reason := a.remoteBtwLink(c)
	if l == nil {
		a.notify(reason, true)
		return
	}
	chatID := c.meta.ID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = l.Call(ctx, "chat.btw.interrupt", map[string]any{"chat_id": chatID}, nil)
	}()
}

func (a *App) remoteCloseBtw(c *chatState) {
	l, _ := a.remoteBtwLink(c)
	c.btw.open = false
	c.btw.working = false
	c.btw.err = ""
	c.btw.turns = nil
	c.btw.expanded = false
	a.publishUI()
	if l == nil {
		return
	}
	chatID := c.meta.ID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = l.Call(ctx, "chat.btw.close", map[string]any{"chat_id": chatID}, nil)
	}()
}

func applyRemoteChatBtw(l *remoteChatLink, st remote.ChatBtwState) {
	if l == nil || st.ChatID == "" || st.ChatID != l.chatID {
		return
	}
	c := l.app.chatByID(st.ChatID)
	if c == nil || strings.TrimSpace(c.meta.HostID) != l.record.HostID {
		return
	}

	prevCollapsed := make(map[string]bool, len(c.btw.turns))
	for _, t := range c.btw.turns {
		prevCollapsed[t.ID] = t.Collapsed
	}
	turns := make([]chatBtwTurn, 0, len(st.Turns))
	for i, t := range st.Turns {
		collapsed, known := prevCollapsed[t.ID]
		if !known {
			collapsed = i < len(st.Turns)-1
		}
		turns = append(turns, chatBtwTurn{
			ID:        t.ID,
			Question:  t.Question,
			Answer:    t.Answer,
			Tools:     append([]string(nil), t.Tools...),
			Working:   t.Working,
			Error:     t.Error,
			Collapsed: collapsed,
		})
	}
	c.btw.open = st.Open
	c.btw.working = st.Working
	c.btw.err = st.Error
	c.btw.version = st.Version
	c.btw.turns = turns
	l.app.publishUI()
}
