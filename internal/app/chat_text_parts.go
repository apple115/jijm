package app

type chatTextParts struct {
	text       string
	files      []chatFileRef
	links      []chatLinkRef
	images     []string
	filesDone  bool
	linksDone  bool
	imagesDone bool
}

func (c *chatState) partsFor(item ChatItem) *chatTextParts {
	if c == nil || item.ID == "" {
		return &chatTextParts{text: item.Text}
	}
	if c.textParts != nil {
		if p := c.textParts[item.ID]; p != nil && p.text == item.Text {
			return p
		}
	}
	if c.textParts == nil {
		c.textParts = make(map[string]*chatTextParts)
	}
	p := &chatTextParts{text: item.Text}
	c.textParts[item.ID] = p
	return p
}

func (p *chatTextParts) fileRefs() []chatFileRef {
	if !p.filesDone {
		p.files = chatTextFiles(p.text)
		p.filesDone = true
	}
	return p.files
}

func (p *chatTextParts) linkRefs(c *chatState) []chatLinkRef {
	if !p.linksDone {
		p.links = chatAssistantLinks(c, p.text)
		p.linksDone = true
	}
	return p.links
}

func (p *chatTextParts) imageDests() []string {
	if !p.imagesDone {
		p.images = markdownImageDest(p.text)
		p.imagesDone = true
	}
	return p.images
}

func (c *chatState) itemStreaming(id string) bool {
	if c == nil || c.stream == nil || id == "" {
		return false
	}
	return c.stream.live[id]
}

func (a *App) partsForItem(item ChatItem) *chatTextParts {
	if c := a.active(); c != nil {
		return c.partsFor(item)
	}
	return &chatTextParts{text: item.Text}
}

func (a *App) itemStreaming(item ChatItem) bool {
	return a.active().itemStreaming(item.ID)
}

func (a *App) streamShownText(id string) string {
	if c := a.active(); c != nil && c.stream != nil && id != "" {
		return c.stream.shown[id]
	}
	return ""
}
