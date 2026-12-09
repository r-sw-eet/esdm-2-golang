package esdm

import (
	"context"
	"fmt"
	"testing"
)

type unreadable struct{}

func (unreadable) Error() string { panic("no text") }

func TestStrayCancelIsTransient(t *testing.T) {
	for _, err := range []error{context.Canceled, fmt.Errorf("read the feed: %w", context.Canceled)} {
		if failure := Classify(err); !failure.IsTransient() {
			t.Errorf("%v: %+v", err, failure)
		}
	}
}

func TestUnreadableChainHasTheFixedText(t *testing.T) {
	if text := Chain(fmt.Errorf("outer: %w", unreadable{})); text != "unreadable error" {
		t.Errorf("got %q", text)
	}
	if failure := Classify(unreadable{}); failure.IsTransient() || failure.Message != "unreadable error" {
		t.Errorf("got %+v", failure)
	}
}
