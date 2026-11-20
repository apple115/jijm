package workflow

import (
	"context"
	"errors"
	"log"
	"os"
	"strings"
	"sync"
	"time"
)

// Service belongs to the host that owns the document directory. hc events
// are wakeups; each pass queries authoritative evidence again. A periodic
// scan also picks up submissions from other processes and missed events.
type Service struct {
	cancel context.CancelFunc
	done   chan struct{}
	wake   chan struct{}
}

const scanInterval = 3 * time.Second

func Start(parent context.Context, root string, workers Workers) *Service {
	ctx, cancel := context.WithCancel(parent)
	s := &Service{cancel: cancel, done: make(chan struct{}), wake: make(chan struct{}, 1)}
	go s.serve(ctx, root, workers)
	s.Wake()
	return s
}
func (s *Service) Wake() {
	if s == nil {
		return
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
}
func (s *Service) Close() {
	if s != nil {
		s.cancel()
		<-s.done
	}
}

func (s *Service) serve(ctx context.Context, root string, workers Workers) {
	defer close(s.done)
	ticker := time.NewTicker(scanInterval)
	defer ticker.Stop()
	var active sync.WaitGroup
	defer active.Wait()
	type completion struct {
		id        string
		delivered bool
	}
	finished := make(chan completion)
	busy := map[string]bool{}
	delivered := map[string]bool{}
	for {
		select {
		case <-ctx.Done():
			return
		case item := <-finished:
			delete(busy, item.id)
			if item.delivered {
				delivered[item.id] = true
			}
			continue
		case <-ticker.C:
		case <-s.wake:
		}
		files, err := os.ReadDir(root)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				log.Printf("workflow scan: %v", err)
			}
			continue
		}
		for _, f := range files {
			id, ok := strings.CutSuffix(f.Name(), ".plan")
			if !ok || !validID.MatchString(id) || busy[id] || delivered[id] {
				continue
			}
			busy[id] = true
			active.Add(1)
			go func() {
				defer active.Done()
				err := Reconcile(ctx, root, id, workers)
				if err != nil && ctx.Err() == nil {
					log.Printf("workflow %s: %v", id, err)
				}
				_, st, readErr := Status(root, id)
				select {
				case finished <- completion{id, err == nil && readErr == nil && st.Delivered != ""}:
				case <-ctx.Done():
				}
			}()
		}
	}
}
