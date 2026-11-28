package app

import (
	"net/url"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui/markdown/parser"
)

type chatRefTarget struct {
	Chat string
	Item string
}

type chatRefEdit struct {
	start, end int
	text       string
}

func parseChatRefDest(dest string) (chatRefTarget, bool) {
	u, err := url.Parse(strings.TrimSpace(dest))
	if err != nil || !strings.EqualFold(u.Scheme, "jijm") || !strings.EqualFold(u.Host, "chat") {
		return chatRefTarget{}, false
	}
	path := strings.Trim(u.Path, "/")
	chat, rest, _ := strings.Cut(path, "/")
	if !validChatID(chat) {
		return chatRefTarget{}, false
	}
	target := chatRefTarget{Chat: chat}
	if rest == "" {
		return target, true
	}
	kind, item, _ := strings.Cut(rest, "/")
	if kind != "message" || item == "" || strings.Contains(item, "/") {
		return chatRefTarget{}, false
	}
	target.Item = item
	return target, true
}

func canonicalChatRef(target chatRefTarget) string {
	dest := "jijm://chat/" + target.Chat
	if target.Item != "" {
		dest += "/message/" + url.PathEscape(target.Item)
	}
	return dest
}

func hasChatRefToken(src string) bool {
	if strings.Contains(strings.ToLower(src), "jijm://chat/") {
		return true
	}
	for i := 0; i+8 <= len(src); i++ {
		if validChatID(src[i:i+8]) && chatIDBoundaryBefore(src, i) && chatIDBoundaryAfter(src, i+8) {
			return true
		}
	}
	return false
}

func chatRefsLinked(src string, known func(string) bool) string {
	if !hasChatRefToken(src) {
		return src
	}
	doc := parser.Parse(src)
	var edits []chatRefEdit
	for i := 0; i < doc.Len(); i++ {
		inlines := doc.Inlines(i)
		for at := 0; at < len(inlines); at++ {
			in := inlines[at]
			switch in.Kind {
			case parser.Link:
				if target, ok := parseChatRefDest(in.Dest); ok && !known(target.Chat) {
					label := parser.PlainText(inlines[at:in.Next])
					edits = append(edits, chatRefEdit{start: in.Start, end: in.End, text: label})
				}
				if in.Next > at+1 {
					at = in.Next - 1
				}
			case parser.Image:
				if in.Next > at+1 {
					at = in.Next - 1
				}
			case parser.Code:
				if text, ok := chatRefCodeLink(in.Text, known); ok {
					edits = append(edits, chatRefEdit{start: in.Start, end: in.End, text: text})
				}
			case parser.Text:
				if in.Start >= in.End || in.End > len(src) {
					continue
				}
				edits = append(edits, chatRefTextEdits(src[in.Start:in.End], in.Start, known)...)
			}
		}
	}
	if len(edits) == 0 {
		return src
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].start < edits[j].start })
	var b strings.Builder
	b.Grow(len(src) + 32*len(edits))
	last := 0
	for _, e := range edits {
		if e.start < last || e.end > len(src) {
			continue
		}
		b.WriteString(src[last:e.start])
		b.WriteString(e.text)
		last = e.end
	}
	b.WriteString(src[last:])
	return b.String()
}

func chatRefCodeLink(code string, known func(string) bool) (string, bool) {
	raw := strings.TrimSpace(code)
	if validChatID(raw) && known(raw) {
		return "[`" + raw + "`](jijm://chat/" + raw + ")", true
	}
	if target, ok := parseChatRefDest(raw); ok && known(target.Chat) {
		return "[" + raw + "](" + canonicalChatRef(target) + ")", true
	}
	return "", false
}

func chatRefTextEdits(s string, base int, known func(string) bool) []chatRefEdit {
	var edits []chatRefEdit
	for i := 0; i < len(s); {
		if target, end, ok := scanChatRefURI(s, i); ok {
			if known(target.Chat) {
				edits = append(edits, chatRefEdit{
					start: base + i,
					end:   base + end,
					text:  "[" + s[i:end] + "](" + canonicalChatRef(target) + ")",
				})
				i = end
				continue
			}
		}
		if i+8 <= len(s) && validChatID(s[i:i+8]) && chatIDBoundaryBefore(s, i) && chatIDBoundaryAfter(s, i+8) {
			id := s[i : i+8]
			if known(id) {
				edits = append(edits, chatRefEdit{
					start: base + i,
					end:   base + i + 8,
					text:  "[" + id + "](jijm://chat/" + id + ")",
				})
				i += 8
				continue
			}
		}
		i++
	}
	return edits
}

func scanChatRefURI(s string, at int) (chatRefTarget, int, bool) {
	const prefix = "jijm://chat/"
	if len(s)-at < len(prefix)+8 || !strings.EqualFold(s[at:at+len(prefix)], prefix) ||
		!chatIDBoundaryBefore(s, at) {
		return chatRefTarget{}, 0, false
	}
	id := s[at+len(prefix) : at+len(prefix)+8]
	if !validChatID(id) {
		return chatRefTarget{}, 0, false
	}
	target := chatRefTarget{Chat: id}
	end := at + len(prefix) + 8
	if strings.HasPrefix(s[end:], "/message/") {
		start := end + len("/message/")
		j := start
		for j < len(s) && chatRefEntryByte(s[j]) {
			j++
		}
		entry := strings.TrimRight(s[start:j], ".,;:!?")
		if entry == "" {
			return chatRefTarget{}, 0, false
		}
		decoded, err := url.PathUnescape(entry)
		if err != nil || decoded == "" || strings.Contains(decoded, "/") {
			return chatRefTarget{}, 0, false
		}
		target.Item = decoded
		end = start + len(entry)
		if end < len(s) && !chatIDBoundaryAfter(s, end) {
			return chatRefTarget{}, 0, false
		}
		return target, end, true
	}
	if end < len(s) && (s[end] == '/' || !chatIDBoundaryAfter(s, end)) {
		return chatRefTarget{}, 0, false
	}
	return target, end, true
}

func chatRefEntryByte(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	}
	return strings.IndexByte("-_.~%:@+", c) >= 0
}

func chatIDBoundaryBefore(s string, i int) bool {
	if i <= 0 {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(s[:i])
	if unicode.IsSpace(r) {
		return true
	}
	if r < utf8.RuneSelf {
		return !chatIDWordByte(byte(r))
	}
	return !unicode.IsLetter(r) && !unicode.IsNumber(r)
}

func chatIDBoundaryAfter(s string, i int) bool {
	if i >= len(s) {
		return true
	}
	r, _ := utf8.DecodeRuneInString(s[i:])
	if unicode.IsSpace(r) {
		return true
	}
	if r < utf8.RuneSelf {
		if r == '.' {
			if i+1 >= len(s) {
				return true
			}
			next, _ := utf8.DecodeRuneInString(s[i+1:])
			return !unicode.IsLetter(next) && !unicode.IsNumber(next) && next != '_' && next != '-'
		}
		return !chatIDWordByte(byte(r))
	}
	return !unicode.IsLetter(r) && !unicode.IsNumber(r)
}

func chatIDWordByte(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	}
	return strings.IndexByte("_-/.:%@#\\&=+~<>", c) >= 0
}

func (a *App) chatRefMarkdown(text string) string {
	return chatRefsLinked(text, func(id string) bool { return a.chatByID(id) != nil })
}
