package remote

import (
	"bytes"
	"io"
	"os"
	"sync"
	"time"
)

type streamBuffer struct {
	mu           sync.Mutex
	buf          bytes.Buffer
	readDeadline time.Time
	closed       bool
	notify       chan struct{}
}

func (s *streamBuffer) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		s.mu.Lock()
		if s.buf.Len() > 0 {
			n, err := s.buf.Read(p)
			s.mu.Unlock()
			return n, err
		}
		if s.closed {
			s.mu.Unlock()
			return 0, io.EOF
		}
		deadline := s.readDeadline
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			s.mu.Unlock()
			return 0, os.ErrDeadlineExceeded
		}
		if s.notify == nil {
			s.notify = make(chan struct{})
		}
		notify := s.notify
		s.mu.Unlock()

		if deadline.IsZero() {
			<-notify
			continue
		}
		timer := time.NewTimer(time.Until(deadline))
		select {
		case <-notify:
		case <-timer.C:
		}
		timer.Stop()
	}
}

func (s *streamBuffer) SetReadDeadline(t time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.readDeadline = t
	s.signalLocked()
	return nil
}

// bufferIncoming returns false if the stream's receive buffer would overflow.
func (s *streamBuffer) bufferIncoming(p []byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || len(p) == 0 {
		return true
	}
	if s.buf.Len()+len(p) > relayReceiveBuffer {
		return false
	}
	s.buf.Write(p)
	s.signalLocked()
	return true
}

func (s *streamBuffer) closeRead() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.buf.Reset()
	s.signalLocked()
}

// signalLocked wakes all readers waiting on the current notification.
func (s *streamBuffer) signalLocked() {
	if s.notify != nil {
		close(s.notify)
		s.notify = nil
	}
}
