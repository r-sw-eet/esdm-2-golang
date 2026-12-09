//go:build !postgres

package esdm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"time"
)

// Settles is how long an open feed has to stay open before it counts as one that works: a stream that opens and breaks
// off each time is still the failure before it, and a silent one ends as Stall first.
const Settles = Stall + 500*time.Millisecond

// Observe is M1 `observe`: every event after `after` (all of them for nil), then each new one as it is written. A feed
// that hears nothing, not even a heartbeat, for Stall ends as an outage.
func (s *Store) Observe(ctx context.Context, after *int64) (*Feed, error) {
	ctx, cancel := context.WithCancel(ctx)
	g := newGuard(ctx)
	options := readOptions{Recursive: true}
	if after != nil {
		options.LowerBound = &bound{ID: strconv.FormatInt(*after, 10), Type: "exclusive"}
	}
	response, err := s.send(g, methodQuery, "/api/v2/data/observe-events", map[string]any{"subject": "/", "options": options})
	if err != nil {
		g.end()
		cancel()
		return nil, Classify(err)
	}
	feed := &Feed{items: make(chan feedItem), cancel: cancel}
	go func() {
		defer close(feed.items)
		defer g.end()
		defer response.Body.Close()
		failed := observed(g, response.Body, func(event StoredEvent) bool {
			select {
			case feed.items <- feedItem{event: event}:
				return true
			case <-ctx.Done():
				return false
			}
		})
		if failed != nil {
			select {
			case feed.items <- feedItem{err: Classify(failed)}:
			case <-ctx.Done():
			}
		}
	}()
	return feed, nil
}

// observed reads the lines of a feed until it ends or each says no more; a feed has no end item, so any end is a failure.
func observed(g *guard, body io.Reader, each func(StoredEvent) bool) error {
	lines := bufio.NewReaderSize(heardReader{body, g}, 64*1024)
	for {
		line, err := lines.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var read item
			if json.Unmarshal(line, &read) != nil {
				if err != nil {
					return g.failed(errCutOff)
				}
				return &StoreError{Status: http.StatusOK, Description: "an answer line that is no JSON"}
			}
			switch read.Type {
			case "heartbeat":
			case "event":
				var event StoredEvent
				if err := json.Unmarshal(read.Data, &event); err != nil {
					return &StoreError{Status: http.StatusOK, Description: "an event that is not one: " + err.Error()}
				}
				if !each(event) {
					return nil
				}
			case "error":
				var told struct {
					Code        string `json:"code"`
					Description string `json:"description"`
				}
				_ = json.Unmarshal(read.Data, &told)
				return &StoreError{Status: http.StatusOK, Code: lastPart(told.Code), Description: told.Description}
			default:
				return TransientFailure(errFeedEnded.Error())
			}
		}
		if err == io.EOF {
			return g.failed(errCutOff)
		}
		if err != nil {
			return g.failed(err)
		}
	}
}

// Head is M1 `head`: the position of the newest event in the store, nil for an empty one.
func (s *Store) Head(ctx context.Context) (*int64, error) {
	var newest *StoredEvent
	err := s.read(ctx, "/", readOptions{Recursive: true, Order: "antichronological"}, func(event StoredEvent) bool {
		newest = &event
		return false
	})
	if err != nil {
		return nil, Classify(err)
	}
	if newest == nil {
		return nil, nil
	}
	position, err := Position(newest.ID)
	if err != nil {
		return nil, err
	}
	return &position, nil
}

// HashAt is M1 `hash_at`: the hash of the event with this id, nil when there is none.
func (s *Store) HashAt(ctx context.Context, id string) (*string, error) {
	only := &bound{ID: id, Type: "inclusive"}
	var hash *string
	err := s.read(ctx, "/", readOptions{Recursive: true, LowerBound: only, UpperBound: only}, func(event StoredEvent) bool {
		hash = &event.Hash
		return false
	})
	if err != nil {
		return nil, Classify(err)
	}
	return hash, nil
}
