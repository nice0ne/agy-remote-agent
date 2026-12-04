package telegram

import (
	"strings"
	"sync"
	"time"
)

type Debouncer struct {
	interval time.Duration
	onFlush  func(fullText string)

	mu      sync.Mutex
	buf     strings.Builder
	dirty   bool
	timer   *time.Timer
	stopped bool
}

func NewDebouncer(interval time.Duration, onFlush func(fullText string)) *Debouncer {
	return &Debouncer{interval: interval, onFlush: onFlush}
}

func (d *Debouncer) Push(chunk string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopped {
		return
	}
	d.buf.WriteString(chunk)
	d.dirty = true
	if d.timer == nil {
		d.timer = time.AfterFunc(d.interval, d.fire)
	}
}

func (d *Debouncer) fire() {
	d.mu.Lock()
	d.timer = nil
	if !d.dirty || d.stopped {
		d.mu.Unlock()
		return
	}
	d.dirty = false
	text := d.buf.String()
	d.mu.Unlock()
	d.onFlush(text)
}

func (d *Debouncer) FlushNow() {
	d.mu.Lock()
	if d.timer != nil {
		d.timer.Stop()
		d.timer = nil
	}
	if !d.dirty {
		d.mu.Unlock()
		return
	}
	d.dirty = false
	text := d.buf.String()
	d.mu.Unlock()
	d.onFlush(text)
}
