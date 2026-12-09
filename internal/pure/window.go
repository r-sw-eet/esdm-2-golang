package pure

import (
	"sort"
	"strconv"
)

// Last is the newest event of the done prefix whose hash is known.
type Last struct {
	ID   string
	Hash string
}

type admitted struct {
	position int64
	hash     *string
	bytes    int
	done     bool
}

// Window holds the events of a feed that are admitted in stream order and done in any order; the cursor that may be
// saved is the position of the last event before the first open one.
type Window struct {
	open    []admitted
	reached *int64
	last    *Last
	bytes   int
}

// NewWindow starts at a saved cursor, nil when there is none.
func NewWindow(start *int64, last *Last) *Window {
	return &Window{reached: start, last: last}
}

// IsFull tells whether the next event has to wait for the oldest open one.
func (w *Window) IsFull(limit, limitBytes int) bool {
	return len(w.open) > limit || w.bytes >= limitBytes
}

// Admit takes the next event of the feed in line.
func (w *Window) Admit(position int64, hash *string, bytes int) {
	w.bytes += bytes
	w.open = append(w.open, admitted{position: position, hash: hash, bytes: bytes})
}

// Done marks an event as handled; the gap-free prefix moves on.
func (w *Window) Done(position int64) {
	i := sort.Search(len(w.open), func(i int) bool { return w.open[i].position >= position })
	if i < len(w.open) && w.open[i].position == position {
		w.open[i].done = true
	}
	for len(w.open) > 0 && w.open[0].done {
		event := w.open[0]
		w.open = w.open[1:]
		w.bytes -= event.bytes
		reached := event.position
		w.reached = &reached
		if event.hash != nil {
			w.last = &Last{ID: strconv.FormatInt(event.position, 10), Hash: *event.hash}
		}
	}
}

// Savable is the cursor that may be saved, nil when there is none.
func (w *Window) Savable() *int64 {
	return w.reached
}

// LastKnown is the newest event of the done prefix whose hash is known.
func (w *Window) LastKnown() *Last {
	return w.last
}
