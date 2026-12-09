//go:build postgres

package main

import (
	"context"

	"todo/esdm"
)

// storeSettings are the settings of the event store, PostgreSQL.
type storeSettings struct {
	databaseURL string
}

func storeSettingsFromEnv() storeSettings {
	return storeSettings{databaseURL: env("DATABASE_URL", "postgres://app@localhost:5432/app")}
}

func openEventStore(s settings) (*esdm.Store, error) {
	return esdm.NewStore(s.eventStore.databaseURL, s.source)
}

// verify is what `ops verify` prints; it needs no read store.
var verify = func() (*esdm.Object, error) {
	s := settingsFromEnv()
	store, err := openEventStore(s)
	if err != nil {
		return nil, esdm.MisconfiguredFailure(err.Error())
	}
	defer store.Close()
	return store.Verify(context.Background())
}
