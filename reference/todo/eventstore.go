//go:build !postgres

package main

import "todo/esdm"

// storeSettings are the settings of the event store, EventSourcingDB.
type storeSettings struct {
	url   string
	token string
}

func storeSettingsFromEnv() storeSettings {
	return storeSettings{url: env("ESDB_URL", "http://localhost:3000"), token: env("ESDB_API_TOKEN", "")}
}

func openEventStore(s settings) (*esdm.Store, error) {
	return esdm.NewStore(s.eventStore.url, s.eventStore.token, s.source)
}

// verify is the hash chain of `ops verify`; EventSourcingDB keeps none here.
var verify func() (*esdm.Object, error)
