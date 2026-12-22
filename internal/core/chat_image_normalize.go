package core

import (
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// NormalizeAssistantImageRefs rewrites the ways an engine naturally refers
// to a local picture — an inline Markdown image inside prose, a bare path in
// a sentence or on its own line, a plain Markdown link to a picture file —
// into the canonical form the chat renders inline: the picture alone in its
// own paragraph. The engine never has to know this channel exists; jijm
// normalizes at the boundary where a reply becomes a chat item.
//
// resolve maps a written destination to the absolute local path to embed,
// reporting false for anything that is not a readable picture file. The text
// is returned unchanged when nothing resolves. Fenced and indented code keep
// their bytes, at most MaxMessageImages pictures are embedded, and a file
// referenced twice is embedded once.
func NormalizeAssistantImageRefs(text string, resolve func(dest string) (string, bool)) string {
	if resolve == nil || !strings.Contains(text, ".") {
		return text
	}
	out, changed := normalizeImageSegments(text, resolve, &imageNormState{seen: map[string]bool{}})
	if !changed {
		return text
	}
	return out
}

type imageNormState struct {
	seen  map[string]bool
	count int
}

type imageAccept int

const (
	imageAccepted imageAccept = iota
	imageDuplicate
	imageFull
)

func (s *imageNormState) accept(abs string) imageAccept {
	if s.seen[abs] {
		return imageDuplicate
	}
	if s.count >= MaxMessageImages {
		return imageFull
	}
	s.seen[abs] = true
	s.count++
	return imageAccepted
}

var (
	markdownRefRE = regexp.MustCompile(`(!?)\[([^\]]*)\]\((<[^>]+>|[^)\s]+)(?:\s+["'][^"']*["'])?\)`)
	bareImageRE   = regexp.MustCompile(`(?:file://[^\s()<>\[\]"']+|/?(?:[\w.\-]+/)*[\w.\-]+\.(?i:png|jpe?g|gif|webp))`)
	spacesRE      = regexp.MustCompile(`[ \t]{2,}`)
)

type imageRef struct {
	start, end int
	alt, dest  string
}

// normalizeImageSegments walks the text line by line, keeping fenced and
// indented code verbatim and normalizing the prose between them.
func normalizeImageSegments(text string, resolve func(string) (string, bool), state *imageNormState) (string, bool) {
	var blocks []string
	var pending []string
	var fence string
	var fenceLines []string
	changed := false
	flush := func() {
		if len(pending) == 0 {
			return
		}
		out, ch := normalizeImageParagraphs(strings.Join(pending, "\n"), resolve, state)
		changed = changed || ch
		if strings.TrimSpace(out) != "" {
			blocks = append(blocks, out)
		}
		pending = nil
	}
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimRight(raw, "\r")
		trimmed := strings.TrimLeft(line, " ")
		indented := strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t")
		if fence != "" {
			fenceLines = append(fenceLines, line)
			if strings.HasPrefix(trimmed, fence) && strings.Trim(trimmed, fence[:1]) == "" {
				blocks = append(blocks, strings.Join(fenceLines, "\n"))
				fence, fenceLines = "", nil
			}
			continue
		}
		if !indented && (strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~")) {
			flush()
			fence = trimmed[:3]
			fenceLines = []string{line}
			continue
		}
		if indented {
			flush()
			blocks = append(blocks, line)
			continue
		}
		pending = append(pending, line)
	}
	if fence != "" {
		blocks = append(blocks, strings.Join(fenceLines, "\n"))
	}
	flush()
	return strings.Join(blocks, "\n\n"), changed
}

func normalizeImageParagraphs(segment string, resolve func(string) (string, bool), state *imageNormState) (string, bool) {
	paras := strings.Split(segment, "\n\n")
	changed := false
	kept := paras[:0]
	for _, para := range paras {
		out, ch := normalizeImageParagraph(para, resolve, state)
		changed = changed || ch
		if ch && strings.TrimSpace(para) != "" && strings.TrimSpace(out) == "" {
			continue // a duplicate picture, removed entirely
		}
		kept = append(kept, out)
	}
	return strings.Join(kept, "\n\n"), changed
}

func normalizeImageParagraph(para string, resolve func(string) (string, bool), state *imageNormState) (string, bool) {
	if strings.TrimSpace(para) == "" {
		return para, false
	}
	// A lone path on its own line, spaces and all.
	if !strings.Contains(para, "\n") {
		if abs, ok := resolveImageDest(strings.TrimSpace(para), resolve); ok {
			switch state.accept(abs) {
			case imageAccepted:
				return imageParagraph(imageAlt("", abs), abs), true
			case imageDuplicate:
				return "", true
			}
		}
	}

	code := inlineCodeRanges(para)
	var refs []imageRef
	var mdRanges [][2]int
	for _, m := range markdownRefRE.FindAllStringSubmatchIndex(para, -1) {
		span := [2]int{m[0], m[1]}
		mdRanges = append(mdRanges, span)
		if inSpans(span[0], code) {
			continue
		}
		refs = append(refs, imageRef{start: span[0], end: span[1],
			alt: para[m[4]:m[5]], dest: para[m[6]:m[7]]})
	}
	for _, m := range bareImageRE.FindAllStringIndex(para, -1) {
		span := [2]int{m[0], m[1]}
		if inSpans(span[0], code) || overlaps(span, mdRanges) {
			continue
		}
		if span[0] > 0 {
			prev := para[span[0]-1]
			if prev == '/' || prev == ':' || prev == '(' || prev == '<' || prev == '=' ||
				prev == '_' || prev == '-' || prev == '.' ||
				(prev >= '0' && prev <= '9') || (prev >= 'a' && prev <= 'z') || (prev >= 'A' && prev <= 'Z') {
				continue
			}
			if strings.HasSuffix(para[:span[0]], "://") {
				continue
			}
		}
		refs = append(refs, imageRef{start: span[0], end: span[1], dest: para[span[0]:span[1]]})
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].start < refs[j].start })

	var accepted []imageRef
	var acceptedAbs []string
	var remove [][2]int
	for _, ref := range refs {
		abs, ok := resolveImageDest(ref.dest, resolve)
		if !ok {
			continue
		}
		kind := state.accept(abs)
		if kind == imageFull {
			continue // stays in the prose, unembedded
		}
		remove = append(remove, [2]int{ref.start, ref.end})
		if kind == imageAccepted {
			accepted = append(accepted, ref)
			acceptedAbs = append(acceptedAbs, abs)
		}
	}
	if len(remove) == 0 {
		return para, false
	}
	parts := []string{}
	if prose := cleanupImageProse(removeSpans(para, remove)); prose != "" {
		parts = append(parts, prose)
	}
	for i, ref := range accepted {
		parts = append(parts, imageParagraph(imageAlt(ref.alt, acceptedAbs[i]), acceptedAbs[i]))
	}
	return strings.Join(parts, "\n\n"), true
}

// resolveImageDest unwraps one written destination and asks the host whether
// it names a readable picture. Remote URLs never resolve to a local file.
func resolveImageDest(dest string, resolve func(string) (string, bool)) (string, bool) {
	dest = strings.TrimSpace(dest)
	if strings.HasPrefix(dest, "<") && strings.HasSuffix(dest, ">") {
		dest = strings.TrimSpace(dest[1 : len(dest)-1])
	}
	if strings.HasPrefix(strings.ToLower(dest), "file://") {
		path, _, ok := ParseFileURL(dest)
		if !ok {
			return "", false
		}
		dest = path
	}
	if dest == "" || strings.HasPrefix(dest, "#") || strings.Contains(dest, "://") {
		return "", false
	}
	if _, ok := ImageMIME(dest); !ok {
		return "", false
	}
	return resolve(dest)
}

func imageParagraph(alt, abs string) string {
	dest := abs
	if strings.ContainsAny(abs, " ()") {
		dest = "<" + abs + ">"
	}
	return "![" + alt + "](" + dest + ")"
}

func imageAlt(alt, abs string) string {
	alt = strings.NewReplacer("[", "", "]", "", "\n", " ", "\r", " ").Replace(strings.TrimSpace(alt))
	if alt != "" {
		return alt
	}
	base := filepath.Base(abs)
	return strings.TrimSuffix(base, filepath.Ext(base))
}

func cleanupImageProse(text string) string {
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(spacesRE.ReplaceAllString(line, " "), " \t")
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func removeSpans(text string, spans [][2]int) string {
	var b strings.Builder
	pos := 0
	for _, span := range spans {
		b.WriteString(text[pos:span[0]])
		pos = span[1]
	}
	b.WriteString(text[pos:])
	return b.String()
}

func overlaps(span [2]int, spans [][2]int) bool {
	for _, other := range spans {
		if span[0] < other[1] && other[0] < span[1] {
			return true
		}
	}
	return false
}

func inSpans(pos int, spans [][2]int) bool {
	for _, span := range spans {
		if pos >= span[0] && pos < span[1] {
			return true
		}
	}
	return false
}

// inlineCodeRanges returns the byte ranges of backtick code spans, so paths
// mentioned inside code stay text.
func inlineCodeRanges(text string) [][2]int {
	var ranges [][2]int
	for i := 0; i < len(text); {
		if text[i] != '`' {
			i++
			continue
		}
		j := i
		for j < len(text) && text[j] == '`' {
			j++
		}
		run := text[i:j]
		if end := strings.Index(text[j:], run); end >= 0 {
			ranges = append(ranges, [2]int{i, j + end + len(run)})
			i = j + end + len(run)
		} else {
			break
		}
	}
	return ranges
}
