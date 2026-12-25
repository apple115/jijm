package doc

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

type ChatDoc struct {
	Schema  int              `json:"schema"`
	ChatID  string           `json:"chat_id"`
	VV      VV               `json:"vv"`
	Items   map[string]*Item `json:"items"`
	pending pendingOps       `json:"-"`
}

type Item struct {
	ID        string           `json:"-"`
	Kind      string           `json:"kind"`
	Author    string           `json:"author"`
	HLC       HLC              `json:"hlc"`
	CreatedMS int64            `json:"created_ms"`
	Text      []TextChunk      `json:"text,omitempty"`
	Fields    map[string]Field `json:"fields,omitempty"`
	Blobs     []BlobRef        `json:"blobs,omitempty"`
	Exec      *Exec            `json:"exec,omitempty"`
}

type TextChunk struct {
	Device string `json:"device"`
	Seq    uint64 `json:"seq"`
	HLC    HLC    `json:"hlc"`
	Text   string `json:"text"`
}

type Field struct {
	Value any   `json:"value"`
	Stamp Stamp `json:"stamp"`
}

type BlobRef struct {
	BlobID    string `json:"blob_id"`
	Name      string `json:"name,omitempty"`
	MediaType string `json:"media_type,omitempty"`
	Size      int64  `json:"size,omitempty"`
	W         int    `json:"w,omitempty"`
	H         int    `json:"h,omitempty"`
}

type Exec struct {
	State   string `json:"state"`
	Attempt int    `json:"attempt,omitempty"`
	Error   string `json:"error,omitempty"`
	Stamp   Stamp  `json:"stamp"`
}

func NewChatDoc(id string) *ChatDoc {
	return &ChatDoc{
		Schema: Schema,
		ChatID: id,
		VV:     VV{},
		Items:  make(map[string]*Item),
	}
}

func (c *ChatDoc) Snapshot() ChatDoc {
	cp := *c
	cp.pending = nil
	return cp
}

func (c *ChatDoc) CloneSnapshot() *ChatDoc {
	if c == nil {
		return nil
	}
	vv := make(VV, len(c.VV))
	for k, v := range c.VV {
		vv[k] = v
	}
	items := make(map[string]*Item, len(c.Items))
	for id, item := range c.Items {
		if item == nil {
			continue
		}
		items[id] = cloneItem(item)
	}
	return &ChatDoc{
		Schema: c.Schema,
		ChatID: c.ChatID,
		VV:     vv,
		Items:  items,
	}
}

func (c *ChatDoc) PendingOps() []Op {
	return c.pending.sorted()
}

func (c *ChatDoc) OverlayLocalState(local *ChatDoc) {
	if local == nil {
		return
	}
	if c.Items == nil {
		c.Items = make(map[string]*Item)
	}
	for id, src := range local.Items {
		if src == nil {
			continue
		}
		dst := c.Items[id]
		if dst == nil {
			c.Items[id] = cloneItem(src)
			continue
		}
		overlayItem(dst, src)
	}
}

func cloneItem(src *Item) *Item {
	cp := *src
	if len(src.Text) > 0 {
		cp.Text = append([]TextChunk(nil), src.Text...)
	}
	if len(src.Fields) > 0 {
		cp.Fields = make(map[string]Field, len(src.Fields))
		for name, field := range src.Fields {
			cp.Fields[name] = field
		}
	}
	if len(src.Blobs) > 0 {
		cp.Blobs = append([]BlobRef(nil), src.Blobs...)
	}
	if src.Exec != nil {
		exec := *src.Exec
		cp.Exec = &exec
	}
	return &cp
}

func overlayItem(dst, src *Item) {
	if dst.Kind == "" {
		dst.Kind = src.Kind
	}
	if dst.Author == "" {
		dst.Author = src.Author
	}
	if dst.HLC == (HLC{}) {
		dst.HLC = src.HLC
	}
	if dst.CreatedMS == 0 {
		dst.CreatedMS = src.CreatedMS
	}
	for _, chunk := range src.Text {
		if !hasTextChunk(dst.Text, chunk.Device, chunk.Seq) {
			dst.Text = append(dst.Text, chunk)
		}
	}
	if dst.Fields == nil {
		dst.Fields = make(map[string]Field)
	}
	for name, field := range src.Fields {
		peer, ok := dst.Fields[name]
		if chatFieldWins(peer, ok, field) {
			dst.Fields[name] = field
		}
	}
	for _, blob := range src.Blobs {
		if !hasBlob(dst.Blobs, blob.BlobID) {
			dst.Blobs = append(dst.Blobs, blob)
		}
	}
	if localExecWins(src.Exec, dst.Exec) {
		exec := *src.Exec
		dst.Exec = &exec
	}
}

func hasTextChunk(chunks []TextChunk, device string, seq uint64) bool {
	for _, chunk := range chunks {
		if chunk.Device == device && chunk.Seq == seq {
			return true
		}
	}
	return false
}

func hasBlob(blobs []BlobRef, id string) bool {
	for _, blob := range blobs {
		if blob.BlobID == id {
			return true
		}
	}
	return false
}

func chatFieldWins(peer Field, peerOK bool, local Field) bool {
	if peerOK && peer.Stamp.After(local.Stamp) {
		return false
	}
	if !peerOK || local.Stamp.After(peer.Stamp) {
		return true
	}
	return emptyFieldValue(peer.Value) && !emptyFieldValue(local.Value)
}

func emptyFieldValue(value any) bool {
	switch v := value.(type) {
	case nil:
		return true
	case string:
		return v == ""
	case []any:
		return len(v) == 0
	case map[string]any:
		return len(v) == 0
	}
	return false
}

func localExecWins(local, peer *Exec) bool {
	if local == nil {
		return false
	}
	if peer == nil {
		return true
	}
	switch {
	case local.Attempt == 0:
		return local.Stamp.After(peer.Stamp)
	case local.Attempt < peer.Attempt:
		return false
	case local.Attempt == peer.Attempt:
		return local.Stamp.After(peer.Stamp)
	default:
		return true
	}
}

func (c *ChatDoc) Apply(op Op) error {
	if err := op.validate(); err != nil {
		return err
	}
	if op.Doc != "chat-"+c.ChatID {
		return fmt.Errorf("doc: chat op names document %q, want chat-%s", op.Doc, c.ChatID)
	}
	return applySequenced(c.VV, &c.pending, op, c.applyOne)
}

func isHexBlobID(id string) bool {
	if len(id) != 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func collectFilesSnapshotBlobs(val any, add func(string)) {
	list, ok := val.([]any)
	if !ok {
		return
	}
	for _, entry := range list {
		m, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		for _, key := range [2]string{"before_snapshot", "after_snapshot"} {
			if s, ok := m[key].(string); ok && isHexBlobID(s) {
				add(s)
			}
		}
	}
}

func (c *ChatDoc) ReferencedBlobIDs() []string {
	seen := make(map[string]bool)
	add := func(id string) {
		if id != "" {
			seen[id] = true
		}
	}
	for _, item := range c.Items {
		for _, blob := range item.Blobs {
			add(blob.BlobID)
		}
		if f, ok := item.Fields["files"]; ok {
			collectFilesSnapshotBlobs(f.Value, add)
		}
	}
	for _, op := range c.pending.sorted() {
		switch op.Type {
		case "item.blob":
			var p itemPayload
			if err := json.Unmarshal(op.Payload, &p); err != nil || p.BlobID == nil {
				continue
			}
			add(*p.BlobID)
		case "item.field":
			var p itemPayload
			if err := json.Unmarshal(op.Payload, &p); err != nil || p.Field == nil || *p.Field != "files" {
				continue
			}
			var val any
			if json.Unmarshal(p.Value, &val) == nil {
				collectFilesSnapshotBlobs(val, add)
			}
		}
	}
	ids := make([]string, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (i *Item) MaterializedText() string {
	chunks := append([]TextChunk(nil), i.Text...)
	sort.SliceStable(chunks, func(a, b int) bool {
		left, right := chunks[a], chunks[b]
		if cmp := left.HLC.Compare(right.HLC); cmp != 0 {
			return cmp < 0
		}
		if left.Device != right.Device {
			return left.Device < right.Device
		}
		return left.Seq < right.Seq
	})
	var out strings.Builder
	for _, chunk := range chunks {
		out.WriteString(chunk.Text)
	}
	return out.String()
}

type itemPayload struct {
	ID        *string         `json:"id"`
	ItemID    *string         `json:"item_id"`
	Kind      *string         `json:"kind"`
	Author    *string         `json:"author"`
	HLC       *HLC            `json:"hlc"`
	CreatedMS *int64          `json:"created_ms"`
	Device    *string         `json:"device"`
	Seq       *uint64         `json:"seq"`
	Text      *string         `json:"text"`
	Field     *string         `json:"field"`
	Value     json.RawMessage `json:"value"`
	BlobID    *string         `json:"blob_id"`
	Name      *string         `json:"name"`
	MediaType *string         `json:"media_type"`
	Size      *int64          `json:"size"`
	W         *int            `json:"w"`
	H         *int            `json:"h"`
	State     *string         `json:"state"`
	Attempt   *int            `json:"attempt"`
	Error     *string         `json:"error"`
}

func decodeItem(op Op) (itemPayload, error) {
	var p itemPayload
	if err := json.Unmarshal(op.Payload, &p); err != nil {
		return p, fmt.Errorf("doc: decode %s payload: %w", op.Type, err)
	}
	return p, nil
}

func (c *ChatDoc) applyOne(op Op) error {
	switch op.Type {
	case "item.add":
		p, err := decodeItem(op)
		if err != nil {
			return err
		}
		if p.ID == nil || *p.ID == "" {
			return errors.New("doc: item.add payload missing id")
		}
		c.applyItemAdd(*p.ID, op, p)
	case "item.text":
		p, err := decodeItem(op)
		if err != nil {
			return err
		}
		if p.ID == nil || *p.ID == "" || p.Text == nil {
			return errors.New("doc: item.text payload missing id or text")
		}
		c.applyItemText(*p.ID, op, p)
	case "item.field":
		p, err := decodeItem(op)
		if err != nil {
			return err
		}
		if p.ID == nil || *p.ID == "" || p.Field == nil || p.Value == nil {
			return errors.New("doc: item.field payload missing id, field or value")
		}
		if err := c.applyItemField(*p.ID, op, p); err != nil {
			return err
		}
	case "item.blob":
		p, err := decodeItem(op)
		if err != nil {
			return err
		}
		if p.ID == nil || *p.ID == "" || p.BlobID == nil || *p.BlobID == "" {
			return errors.New("doc: item.blob payload missing id or blob_id")
		}
		c.applyItemBlob(*p.ID, p)
	case "item.exec":
		p, err := decodeItem(op)
		if err != nil {
			return err
		}
		if p.ItemID == nil || *p.ItemID == "" || p.State == nil {
			return errors.New("doc: item.exec payload missing item_id or state")
		}
		c.applyItemExec(*p.ItemID, op, p)
	case "item.retry":
		p, err := decodeItem(op)
		if err != nil {
			return err
		}
		if p.ItemID == nil || *p.ItemID == "" || p.Attempt == nil {
			return errors.New("doc: item.retry payload missing item_id or attempt")
		}
		c.applyItemRetry(*p.ItemID, op, p)
	default:
		return fmt.Errorf("doc: unsupported chat op %q", op.Type)
	}
	return nil
}

func (c *ChatDoc) item(id string) *Item {
	item := c.Items[id]
	if item == nil {
		item = &Item{ID: id, Fields: make(map[string]Field)}
		c.Items[id] = item
	}
	if item.Fields == nil {
		item.Fields = make(map[string]Field)
	}
	return item
}

func (c *ChatDoc) applyItemAdd(id string, op Op, p itemPayload) {
	item := c.item(id)
	if p.Kind != nil && item.Kind == "" {
		item.Kind = *p.Kind
	}
	if p.Author != nil && item.Author == "" {
		item.Author = *p.Author
	}
	if item.HLC == (HLC{}) {
		item.HLC = op.HLC
	}
	if item.CreatedMS == 0 && p.CreatedMS != nil {
		item.CreatedMS = *p.CreatedMS
	}
}

func (c *ChatDoc) applyItemText(id string, op Op, p itemPayload) {
	item := c.item(id)
	device := op.Device
	if p.Device != nil && *p.Device != "" {
		device = *p.Device
	}
	seq := op.Seq
	if p.Seq != nil {
		seq = *p.Seq
	}
	hlc := op.HLC
	if p.HLC != nil {
		hlc = *p.HLC
	}
	for _, chunk := range item.Text {
		if chunk.Device == device && chunk.Seq == seq {
			return
		}
	}
	item.Text = append(item.Text, TextChunk{Device: device, Seq: seq, HLC: hlc, Text: *p.Text})
}

func (c *ChatDoc) applyItemField(id string, op Op, p itemPayload) error {
	item := c.item(id)
	stamp := Stamp{HLC: op.HLC, Device: op.Device}
	if p.HLC != nil {
		stamp.HLC = *p.HLC
	}
	if old, ok := item.Fields[*p.Field]; ok && !stamp.After(old.Stamp) {
		return nil
	}
	var value any
	if err := json.Unmarshal(p.Value, &value); err != nil {
		return fmt.Errorf("doc: decode item.field value: %w", err)
	}
	item.Fields[*p.Field] = Field{Value: value, Stamp: stamp}
	return nil
}

func (c *ChatDoc) applyItemBlob(id string, p itemPayload) {
	item := c.item(id)
	for _, blob := range item.Blobs {
		if blob.BlobID == *p.BlobID {
			return
		}
	}
	ref := BlobRef{BlobID: *p.BlobID}
	if p.Name != nil {
		ref.Name = *p.Name
	}
	if p.MediaType != nil {
		ref.MediaType = *p.MediaType
	}
	if p.Size != nil {
		ref.Size = *p.Size
	}
	if p.W != nil {
		ref.W = *p.W
	}
	if p.H != nil {
		ref.H = *p.H
	}
	item.Blobs = append(item.Blobs, ref)
}

func (c *ChatDoc) applyItemExec(id string, op Op, p itemPayload) {
	item := c.item(id)
	stamp := Stamp{HLC: op.HLC, Device: op.Device}
	if item.Exec != nil && !stamp.After(item.Exec.Stamp) {
		return
	}
	exec := &Exec{State: *p.State, Stamp: stamp}
	if p.Attempt != nil {
		exec.Attempt = *p.Attempt
	}
	if p.Error != nil {
		exec.Error = *p.Error
	}
	item.Exec = exec
}

func (c *ChatDoc) applyItemRetry(id string, op Op, p itemPayload) {
	item := c.item(id)
	stamp := Stamp{HLC: op.HLC, Device: op.Device}

	if item.Exec != nil {
		switch {
		case *p.Attempt == 0:
			if !stamp.After(item.Exec.Stamp) {
				return
			}
		case *p.Attempt < item.Exec.Attempt:
			return
		case *p.Attempt == item.Exec.Attempt && !stamp.After(item.Exec.Stamp):
			return
		}
	}
	exec := &Exec{State: "queued", Attempt: *p.Attempt, Stamp: stamp}
	if item.Exec != nil {
		exec.Error = item.Exec.Error
	}
	item.Exec = exec
}
