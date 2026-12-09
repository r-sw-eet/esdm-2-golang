package main

import (
	_ "embed"
	"net/http"
	"strings"
	"time"

	"todo/esdm"
)

// devWindow is how many of the newest events /_dev/events shows.
const devWindow = 50

//go:embed catalog.json
var catalog []byte

//go:embed bpmn.xml
var bpmn []byte

// devRoutes is the 1003 contract for an external domain console; on with exactly DEV_CONSOLE=true, since it shows every
// event.
func devRoutes(mux *http.ServeMux, a *app) {
	mux.HandleFunc("GET /_dev/catalog", DevCatalog)
	mux.HandleFunc("GET /_dev/bpmn", DevBpmn)
	mux.HandleFunc("GET /_dev/events", a.DevEvents)
}

func DevCatalog(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(catalog)
}

func DevBpmn(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/xml")
	_, _ = w.Write(bpmn)
}

// DevEvents is the newest events in the uniform 1003 row shape, newest first; a store without playheads shows null.
func (a *app) DevEvents(w http.ResponseWriter, r *http.Request) {
	events, err := a.store.Recent(r.Context(), devWindow)
	if err != nil {
		esdm.StoreAPIError(err).WriteHTTP(w)
		return
	}
	rows := make([]any, len(events))
	for i, event := range events {
		segments := strings.Split(event.Subject, "/")
		aggregate := ""
		if len(segments) > 1 {
			aggregate = segments[1]
		}
		recorded := event.Time
		if at, err := time.Parse(time.RFC3339Nano, event.Time); err == nil {
			recorded = chronoTime(at)
		}
		var playhead any
		if event.Playhead != nil {
			playhead = *event.Playhead
		}
		rows[i] = esdm.NewObject(
			"id", event.ID,
			"aggregate", aggregate,
			"aggregate_id", segments[len(segments)-1],
			"playhead", playhead,
			"event", event.Type,
			"payload", event.Payload(),
			"recorded_on", recorded,
		)
	}
	esdm.WriteJSON(w, rows)
}
