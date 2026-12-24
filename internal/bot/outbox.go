package bot

import (
	"context"
	"errors"
	"sync"
	"time"
)

type RatePolicy struct {
	PerChat      time.Duration `json:"per_chat,omitempty"`
	Global       time.Duration `json:"global,omitempty"`
	Window       time.Duration `json:"window,omitempty"`
	MaxPerWindow int           `json:"max_per_window,omitempty"`
}

func DefaultRatePolicy() RatePolicy {
	return RatePolicy{
		Window:       time.Hour,
		MaxPerWindow: 20,
	}
}

type RateState struct {
	LastSent    time.Time            `json:"last_sent,omitempty"`
	LastByChat  map[string]time.Time `json:"last_by_chat,omitempty"`
	WindowStart time.Time            `json:"window_start,omitempty"`
	WindowCount int                  `json:"window_count,omitempty"`
}

func cloneRateState(s RateState) RateState {
	out := s
	if s.LastByChat != nil {
		out.LastByChat = make(map[string]time.Time, len(s.LastByChat))
		for k, v := range s.LastByChat {
			out.LastByChat[k] = v
		}
	}
	return out
}

func (p RatePolicy) normalize(s RateState, now time.Time) RateState {
	if s.LastByChat == nil {
		s.LastByChat = make(map[string]time.Time)
	}
	if p.Window > 0 && p.MaxPerWindow > 0 {
		if s.WindowStart.IsZero() || now.Sub(s.WindowStart) >= p.Window {
			s.WindowStart = now
			s.WindowCount = 0
		}
	}
	return s
}

func (p RatePolicy) Allows(state RateState, chatID string, now time.Time) (bool, RateState) {
	state = p.normalize(state, now)
	if p.PerChat > 0 {
		if last := state.LastByChat[chatID]; !last.IsZero() && now.Before(last.Add(p.PerChat)) {
			return false, state
		}
	}
	if p.Global > 0 && !state.LastSent.IsZero() && now.Before(state.LastSent.Add(p.Global)) {
		return false, state
	}
	if p.Window > 0 && p.MaxPerWindow > 0 && state.WindowCount >= p.MaxPerWindow {
		return false, state
	}
	return true, state
}

func (p RatePolicy) Record(state RateState, chatID string, now time.Time) RateState {
	state = cloneRateState(state)
	state = p.normalize(state, now)
	if state.LastByChat == nil {
		state.LastByChat = make(map[string]time.Time)
	}
	state.LastSent = now
	state.LastByChat[chatID] = now
	if p.Window > 0 && p.MaxPerWindow > 0 {
		state.WindowCount++
	}
	return state
}

type Sender interface {
	Send(ctx context.Context, msg Outbound) error
}

type SenderFunc func(ctx context.Context, msg Outbound) error

func (f SenderFunc) Send(ctx context.Context, msg Outbound) error {
	if f == nil {
		return nil
	}
	return f(ctx, msg)
}

type BoardSink func(msg Outbound)

type Delivery struct {
	Message   Outbound  `json:"message"`
	Notify    bool      `json:"notify"`
	BoardOnly bool      `json:"board_only,omitempty"`
	At        time.Time `json:"at"`
}

type DispatchResult struct {
	Delivered []Delivery `json:"delivered,omitempty"`
	Deferred  []Outbound `json:"deferred,omitempty"`
}

type outboxFile struct {
	Version  int        `json:"version"`
	Messages []Outbound `json:"messages"`
	Rate     RateState  `json:"rate"`
}

type Outbox struct {
	dispatchMu sync.Mutex
	mu         sync.Mutex
	store      store
	clock      Clock
	policy     RatePolicy
	messages   []Outbound
	rate       RateState
}

func OpenOutbox(root string, clock Clock, policy RatePolicy) (*Outbox, error) {
	if err := ensureRoot(root); err != nil {
		return nil, err
	}
	return openOutbox(&fileStore{root: root}, clock, policy)
}

func openOutbox(s store, clock Clock, policy RatePolicy) (*Outbox, error) {
	if s == nil {
		return nil, errors.New("bot: missing store")
	}
	if clock == nil {
		clock = SystemClock()
	}
	o := &Outbox{store: s, clock: clock, policy: policy}
	file, err := s.loadOutbox()
	if err != nil {
		return nil, err
	}
	for _, msg := range file.Messages {
		o.messages = append(o.messages, msg.clone())
	}
	o.rate = cloneRateState(file.Rate)
	if o.rate.LastByChat == nil {
		o.rate.LastByChat = make(map[string]time.Time)
	}
	return o, nil
}

func (o *Outbox) Policy() RatePolicy { return o.policy }

func (o *Outbox) saveLocked(messages []Outbound, rate RateState) error {
	if messages == nil {
		messages = []Outbound{}
	}
	return o.store.saveOutbox(outboxFile{
		Version:  1,
		Messages: messages,
		Rate:     rate,
	})
}

func (o *Outbox) Enqueue(msg Outbound) (Outbound, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	now := o.clock.Now()
	if msg.ID == "" {
		msg.ID = eventID("msg", now, runtimeSeq.Add(1))
	}
	if msg.Class == "" {
		msg.Class = ClassInfo
	}
	if !msg.Class.valid() {
		return Outbound{}, errors.New("bot: invalid outbound class")
	}
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = now
	}
	if msg.Revision == 0 {
		msg.Revision = 1
	}
	msg = msg.clone()
	next := append([]Outbound(nil), o.messages...)
	key := outboundKey(msg)
	for i := range next {
		if outboundKey(next[i]) != key {
			continue
		}
		merged := mergeOutbound(next[i], msg, false)
		merged.Revision = next[i].Revision + 1
		next[i] = merged
		if err := o.saveLocked(next, o.rate); err != nil {
			return Outbound{}, err
		}
		o.messages = next
		return merged.clone(), nil
	}
	next = append(next, msg)
	if err := o.saveLocked(next, o.rate); err != nil {
		return Outbound{}, err
	}
	o.messages = next
	return msg.clone(), nil
}

func mergeOutbound(dst, src Outbound, countSrc bool) Outbound {
	out := dst
	newer := src.CreatedAt.After(dst.CreatedAt) ||
		(src.CreatedAt.Equal(dst.CreatedAt) && src.Revision >= dst.Revision)
	if newer {
		out.Text = src.Text
		out.Reason = src.Reason
		if src.Payload != nil {
			out.Payload = append([]byte(nil), src.Payload...)
		}
		out.CreatedAt = src.CreatedAt
	}
	if out.Reason == "" {
		out.Reason = src.Reason
	}
	if out.Payload == nil && src.Payload != nil {
		out.Payload = append([]byte(nil), src.Payload...)
	}
	out.Merged = dst.Merged + src.Merged + 1
	if !countSrc {
		out.Merged = dst.Merged + 1
	}
	return out.clone()
}

func Coalesce(messages []Outbound) []Outbound {
	out := make([]Outbound, 0, len(messages))
	index := make(map[string]int)
	for _, msg := range messages {
		key := outboundKey(msg)
		if i, ok := index[key]; ok {
			out[i] = mergeOutbound(out[i], msg, true)
			continue
		}
		index[key] = len(out)
		out = append(out, msg.clone())
	}
	return out
}

func (o *Outbox) Pending() []Outbound {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]Outbound, 0, len(o.messages))
	for _, msg := range o.messages {
		out = append(out, msg.clone())
	}
	return out
}

func (o *Outbox) Len() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.messages)
}

func (o *Outbox) Dispatch(ctx context.Context, sender Sender, board BoardSink, level ProactiveLevel) (DispatchResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !level.valid() {
		level = ProactiveQuiet
	}
	o.dispatchMu.Lock()
	defer o.dispatchMu.Unlock()
	now := o.clock.Now()

	o.mu.Lock()
	snapshot := Coalesce(o.messages)
	rate := cloneRateState(o.rate)
	o.mu.Unlock()

	var result DispatchResult
	consumed := make(map[string]int)
	var boardOnly []Outbound
	for i, msg := range snapshot {
		if !ShouldNotify(msg.Class, level) {
			consumed[msg.ID] = msg.Revision
			boardOnly = append(boardOnly, msg.clone())
			result.Delivered = append(result.Delivered, Delivery{
				Message:   msg.clone(),
				BoardOnly: true,
				At:        now,
			})
			continue
		}
		if sender == nil {
			result.Deferred = appendClones(result.Deferred, snapshot[i:]...)
			break
		}
		allowed, nextRate := o.policy.Allows(rate, msg.ChatID, now)
		if !allowed {
			result.Deferred = appendClones(result.Deferred, snapshot[i:]...)
			break
		}
		if err := sender.Send(ctx, msg.clone()); err != nil {
			result.Deferred = appendClones(result.Deferred, snapshot[i:]...)
			if commitErr := o.commit(consumed, rate); commitErr != nil {
				return result, commitErr
			}
			return result, err
		}
		rate = o.policy.Record(nextRate, msg.ChatID, now)
		consumed[msg.ID] = msg.Revision
		result.Delivered = append(result.Delivered, Delivery{
			Message: msg.clone(),
			Notify:  true,
			At:      now,
		})
	}
	if err := o.commit(consumed, rate); err != nil {
		return result, err
	}
	if board != nil {
		for _, msg := range boardOnly {
			board(msg.clone())
		}
	}
	return result, nil
}

func appendClones(dst []Outbound, src ...Outbound) []Outbound {
	for _, msg := range src {
		dst = append(dst, msg.clone())
	}
	return dst
}

func (o *Outbox) commit(consumed map[string]int, rate RateState) error {
	if len(consumed) == 0 {
		return nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	next := make([]Outbound, 0, len(o.messages))
	for _, msg := range o.messages {
		if rev, ok := consumed[msg.ID]; ok && rev == msg.Revision {
			continue
		}
		next = append(next, msg)
	}
	if err := o.saveLocked(next, rate); err != nil {
		return err
	}
	o.messages = next
	o.rate = rate
	return nil
}
