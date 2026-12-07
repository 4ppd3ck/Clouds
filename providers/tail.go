package providers

import (
	"context"
	"time"

	"clouds/cloud"
)

// pollInterval is how often a follow asks the cloud for newer lines. It is
// a var so tests can shorten it.
var pollInterval = 2 * time.Second

// pollMisses is how many consecutive failed polls a follow tolerates before
// it gives up and reports the last error.
const pollMisses = 5

// pollFloor is how far back a follow asks for events. It keeps a stale
// history (or none at all) from turning the first poll into a backlog.
const pollFloor = 10 * time.Minute

// tailPage is one fetch of events for a follow: the lines oldest first, with
// each event's identity alongside (same index) for the polling cursor.
type tailPage struct {
	lines  []cloud.LogLine
	events []cursorEvent
}

// cursorEvent identifies one fetched event for the polling cursor.
type cursorEvent struct {
	id  string    // event id as the cloud assigns it ("" -> none)
	at  time.Time // zero when the timestamp could not be read
	raw string    // timestamp exactly as the API returned it
}

// streamCursor is where a follow's polling stands: the newest timestamp
// seen, plus the ids of the events sharing it. Cloud time filters are
// inclusive, so those events come back on every poll until something newer
// arrives; the ids let the follow recognise and skip them.
type streamCursor struct {
	at  time.Time
	raw string
	ids map[string]bool
}

// stamp returns the cursor's time as the API spells it, for reuse in a filter.
func (c streamCursor) stamp() string {
	if c.raw != "" {
		return c.raw
	}
	return c.at.UTC().Format(time.RFC3339Nano)
}

// passed reports whether e was already shown: either it is older than the
// cursor, or it shares the cursor's timestamp and is one of the events
// emitted there.
func (c streamCursor) passed(e cursorEvent) bool {
	if e.at.IsZero() { // unreadable timestamp: never treat it as old
		return false
	}
	if e.at.Before(c.at) {
		return true
	}
	return e.id != "" && e.at.Equal(c.at) && c.ids[e.id]
}

// advance moves the cursor to the newest event in es.
func (c streamCursor) advance(es []cursorEvent) streamCursor {
	next := c
	for _, e := range es {
		if e.at.After(next.at) {
			next = streamCursor{at: e.at, raw: e.raw}
		}
	}
	ids := map[string]bool{}
	if next.at.Equal(c.at) { // nothing newer: keep skipping what was already shown
		for id := range c.ids {
			ids[id] = true
		}
	}
	for _, e := range es {
		if e.id != "" && e.at.Equal(next.at) {
			ids[e.id] = true
		}
	}
	next.ids = ids
	return next
}

// reversePage flips a newest-first page into the oldest-first order follows
// emit in.
func reversePage(p tailPage) tailPage {
	for i, j := 0, len(p.lines)-1; i < j; i, j = i+1, j-1 {
		p.lines[i], p.lines[j] = p.lines[j], p.lines[i]
		p.events[i], p.events[j] = p.events[j], p.events[i]
	}
	return p
}

// pollTail drives the polling follow shared by the AWS and GCP providers.
// recent fetches the history once; after that, since fetches everything at
// or after the cursor every pollInterval. Lines are emitted oldest first
// until ctx is cancelled (nil return), or the last error is returned after
// pollMisses consecutive failed polls.
func pollTail(ctx context.Context, recent func() (tailPage, error), since func(streamCursor) (tailPage, error), emit func([]cloud.LogLine)) error {
	history, err := recent()
	if err != nil {
		return err
	}
	// Stand on the newest history event so its late neighbours are picked
	// up too, but no further back than pollFloor: a quiet or stale source
	// must not turn the first poll into a backlog download.
	cursor := streamCursor{at: time.Now().Add(-pollFloor)}.advance(history.events)
	if len(history.lines) > 0 {
		emit(history.lines)
	}
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	misses := 0
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
		page, err := since(cursor)
		if err != nil {
			if ctx.Err() != nil {
				return nil // cancelled mid-request: not a failure
			}
			misses++
			if misses >= pollMisses {
				return err
			}
			continue
		}
		misses = 0
		batch := make([]cloud.LogLine, 0, len(page.lines))
		for i, e := range page.events {
			if !cursor.passed(e) {
				batch = append(batch, page.lines[i])
			}
		}
		cursor = cursor.advance(page.events)
		if len(batch) > 0 {
			emit(batch)
		}
	}
}
