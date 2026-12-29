package events

import (
	"sync"
	"sync/atomic"
	"time"
)

const maxRecentLogs = 100

type LiveEvent struct {
	Type      string `json:"type"`
	Seq       int64  `json:"seq,omitempty"`
	Timestamp string `json:"timestamp"`
	Data      any    `json:"data,omitempty"`
}

type LogEntry struct {
	Timestamp string         `json:"timestamp"`
	Level     string         `json:"level"`
	Message   string         `json:"message"`
	Fields    map[string]any `json:"fields,omitempty"`
}

type Bus struct {
	mu      sync.RWMutex
	nextID  uint64
	subs    map[uint64]chan LiveEvent
	logs    []LogEntry
	liveSeq atomic.Int64
}

func NewBus() *Bus {
	return &Bus{
		subs: make(map[uint64]chan LiveEvent),
		logs: make([]LogEntry, 0, maxRecentLogs),
	}
}

func (b *Bus) Subscribe(bufSize int) (uint64, <-chan LiveEvent, func()) {
	if bufSize <= 0 {
		bufSize = 64
	}
	ch := make(chan LiveEvent, bufSize)
	b.mu.Lock()
	b.nextID++
	id := b.nextID
	b.subs[id] = ch
	b.mu.Unlock()

	cancel := func() {
		b.mu.Lock()
		if existing, ok := b.subs[id]; ok {
			delete(b.subs, id)
			close(existing)
		}
		b.mu.Unlock()
	}
	return id, ch, cancel
}

// Publish sends evt to all subscribers without ever blocking the caller.
// If a slow subscriber's buffer is full, its oldest buffered event is dropped.
func (b *Bus) Publish(evtType string, seq int64, data any) {
	if seq == 0 {
		seq = b.liveSeq.Add(1)
	}
	evt := LiveEvent{
		Type:      evtType,
		Seq:       seq,
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		Data:      data,
	}

	b.mu.RLock()
	for _, ch := range b.subs {
		select {
		case ch <- evt:
		default:
			// Drop oldest buffered event to make room for fresher state.
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- evt:
			default:
			}
		}
	}
	b.mu.RUnlock()
}

func (b *Bus) PushLog(entry LogEntry) {
	b.mu.Lock()
	if entry.Timestamp == "" {
		entry.Timestamp = time.Now().UTC().Format(time.RFC3339Nano)
	}
	b.logs = append([]LogEntry{entry}, b.logs...)
	if len(b.logs) > maxRecentLogs {
		b.logs = b.logs[:maxRecentLogs]
	}
	b.mu.Unlock()

	b.Publish("log", 0, entry)
}

func (b *Bus) RecentLogs() []LogEntry {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]LogEntry, len(b.logs))
	copy(out, b.logs)
	return out
}
