package hostcore

import (
	"context"
	"jijm/internal/model"
	"time"
)

func (t *Terminals) requestRead(address string, lines int) {
	if address == "" || t.hc == nil {
		return
	}
	t.mu.Lock()
	if t.stopped {
		t.mu.Unlock()
		return
	}
	entry := t.texts[address]
	if entry == nil {
		entry = &textState{}
		t.texts[address] = entry
	}
	if entry.loading {
		if lines > entry.again {
			entry.again = lines
		}
		t.mu.Unlock()
		return
	}
	entry.loading = true
	t.mu.Unlock()
	go t.readText(address, lines)
}

func (t *Terminals) readText(address string, lines int) {
	ctx, cancel := context.WithTimeout(t.ctx, terminalReadTime)
	result, err := t.hc.Read(ctx, address, lines)
	cancel()
	t.post(func() {
		t.finishRead(address, lines, result, err)
	})
}

func (t *Terminals) finishRead(address string, lines int, result model.ReadResult, err error) {
	t.mu.Lock()
	if t.stopped {
		t.mu.Unlock()
		return
	}
	entry := t.texts[address]
	if entry == nil {
		entry = &textState{}
		t.texts[address] = entry
	}
	entry.loading = false
	if err == nil {
		entry.text = result.Text
		entry.complete = result.Complete
		entry.at = time.Now().UnixMilli()
	}
	next := entry.again
	entry.again = 0
	t.mu.Unlock()
	if err == nil {
		t.changed()
	}
	if next > lines {
		t.requestRead(address, next)
	}
}
