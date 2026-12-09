package esdm

import (
	"context"
	"fmt"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// legacyCursors is the collection the cursors lived in before the 1001 names, read once by Ensure.
const legacyCursors = "event_handling_progress"

// Start is where a new subscription starts (1001 section 4): projections replay, reactions do not.
type Start int

const (
	Beginning Start = iota
	End
)

// Last is the newest event a cursor has passed: it tells the store the cursor comes from from any other one.
type Last struct {
	ID   string
	Hash string
}

// Resumed is where a feed starts: its position, the event that proves the store is the same one, and what it passes
// over.
type Resumed struct {
	Position *int64
	Last     *Last
	Skipped  []string
}

func positionOf(doc bson.D) *int64 {
	if n, ok := Integer(Field(doc, "position")); ok {
		return &n
	}
	return nil
}

func one(ctx context.Context, rows *mongo.Collection, filter bson.D, projection bson.D) (bson.D, error) {
	ctx, cancel := Answered(ctx)
	defer cancel()
	found := options.FindOne()
	if projection != nil {
		found.SetProjection(projection)
	}
	var doc bson.D
	err := rows.FindOne(ctx, filter, found).Decode(&doc)
	if NoDocument(err) {
		return nil, nil
	}
	return doc, err
}

// LoadCursor is M7 `load`: the position of the last event the subscription is done with, nil before the first.
func LoadCursor(ctx context.Context, db *mongo.Database, id string) (*int64, error) {
	doc, err := one(ctx, db.Collection(Subscriptions), bson.D{{Key: "_id", Value: id}}, bson.D{{Key: "position", Value: 1}})
	if err != nil || doc == nil {
		return nil, err
	}
	return positionOf(doc), nil
}

// Resume is M7 `resume`.
func Resume(ctx context.Context, db *mongo.Database, id string) (Resumed, error) {
	doc, err := one(ctx, db.Collection(Subscriptions), bson.D{{Key: "_id", Value: id}}, bson.D{{Key: "position", Value: 1}, {Key: "last", Value: 1}, {Key: "skipped", Value: 1}})
	if err != nil {
		return Resumed{}, err
	}
	resumed := Resumed{Position: positionOf(doc)}
	if list, ok := Field(doc, "skipped").(bson.A); ok {
		for _, event := range list {
			if id, ok := event.(string); ok {
				resumed.Skipped = append(resumed.Skipped, id)
			}
		}
	}
	if last, ok := Field(doc, "last").(bson.D); ok {
		id, okID := Field(last, "id").(string)
		hash, okHash := Field(last, "hash").(string)
		if okID && okHash {
			resumed.Last = &Last{ID: id, Hash: hash}
		}
	}
	return resumed, nil
}

// SaveCursor is M7 `save`: moves the cursor forward, its event with it; a late save of an older position does nothing.
// The skipped events it has passed are forgotten.
func SaveCursor(ctx context.Context, db *mongo.Database, id string, position int64, last *Last, passed []string) error {
	set := bson.D{{Key: "position", Value: position}}
	if last != nil {
		set = append(set, bson.E{Key: "last", Value: bson.D{{Key: "id", Value: last.ID}, {Key: "hash", Value: last.Hash}}})
	}
	update := bson.D{{Key: "$set", Value: set}}
	if len(passed) > 0 {
		update = append(update, bson.E{Key: "$pull", Value: bson.D{{Key: "skipped", Value: bson.D{{Key: "$in", Value: passed}}}}})
	}
	// A null in the query matches a missing position too.
	behind := bson.D{{Key: "_id", Value: id}, {Key: "$or", Value: bson.A{
		bson.D{{Key: "position", Value: bson.D{{Key: "$lt", Value: position}}}}, bson.D{{Key: "position", Value: nil}}}}}
	ctx, cancel := Answered(ctx)
	defer cancel()
	_, err := db.Collection(Subscriptions).UpdateOne(ctx, behind, update)
	return err
}

// OtherStore says that the event store is another one, or a backup older than the read store: its new events would
// lie at positions the subscriptions have passed already, and none of them be handled.
func OtherStore(found string) *Failure {
	return MisconfiguredFailure("the event store is not the one this read store has read: " + found)
}

// SameStore tells whether the event store still holds what a cursor has passed.
func SameStore(ctx context.Context, store *Store, position *int64, last *Last) error {
	if position == nil {
		return nil
	}
	head, err := store.Head(ctx)
	if err != nil {
		return err
	}
	if head == nil || *head < *position {
		newest := "none"
		if head != nil {
			newest = fmt.Sprint(*head)
		}
		return OtherStore(fmt.Sprintf("the cursor is at %d, and the newest event is %s", *position, newest))
	}
	if last == nil {
		return nil
	}
	hash, err := store.HashAt(ctx, last.ID)
	if err != nil {
		return err
	}
	if hash == nil || *hash != last.Hash {
		return OtherStore(fmt.Sprintf("event %s is another one", last.ID))
	}
	return nil
}

// CheckStore is M7 `check_store`: at boot, before any feed runs.
func CheckStore(ctx context.Context, db *mongo.Database, store *Store, id string) error {
	stored, err := Resume(ctx, db, id)
	if err != nil {
		return err
	}
	return SameStore(ctx, store, stored.Position, stored.Last)
}

// Ensure is M7 `ensure`: gives a subscription its document once: at the cursor an older release kept for it, else at
// the beginning of the log or at its head. The worker alone runs it, before it reads its feeds.
func Ensure(ctx context.Context, db *mongo.Database, store *Store, id, legacy string, start Start) error {
	rows := db.Collection(Subscriptions)
	row, err := one(ctx, rows, bson.D{{Key: "_id", Value: id}}, nil)
	if err != nil {
		return err
	}
	if row != nil && HasField(row, "position") {
		return CarryOver(ctx, db, row)
	}
	old, err := one(ctx, db.Collection(legacyCursors), bson.D{{Key: "_id", Value: legacy}}, nil)
	if err != nil {
		return err
	}
	var position any
	switch {
	case old != nil:
		if n, ok := Integer(Field(old, "eventId")); ok {
			position = n
		}
	case start == End:
		head, err := store.Head(ctx)
		if err != nil {
			return err
		}
		if head != nil {
			position = *head
		}
	}
	fresh := append(Running(), bson.E{Key: "position", Value: position})
	ctx, cancel := Answered(ctx)
	defer cancel()
	_, err = rows.UpdateOne(ctx, bson.D{{Key: "_id", Value: id}, {Key: "position", Value: bson.D{{Key: "$exists", Value: false}}}},
		bson.D{{Key: "$set", Value: fresh}}, options.UpdateOne().SetUpsert(true))
	// Another worker was first, and its position stays.
	if DuplicateKey(err) {
		return nil
	}
	return err
}

// CarryOver is M7 `carry_over`: the document of an older release in today's shape: a text position beside its number
// `seq`, the failures under `counts` with a letter before the id, and the events `ops skip` passed over as a list.
func CarryOver(ctx context.Context, db *mongo.Database, row bson.D) error {
	_, oldPosition := Field(row, "position").(string)
	if !oldPosition && !HasField(row, "seq") && !HasField(row, "counts") && !HasField(row, "skips") {
		return nil
	}
	var position *int64
	if n, ok := Integer(Field(row, "position")); ok {
		position = &n
	}
	if skips, ok := Field(row, "skips").(bson.A); ok {
		for _, skip := range skips {
			if doc, ok := skip.(bson.D); ok {
				if n, ok := Integer(Field(doc, "seq")); ok && (position == nil || n > *position) {
					position = &n
				}
			}
		}
	}
	var stored any
	if position != nil {
		stored = *position
	}
	set := bson.D{{Key: "position", Value: stored}}
	if counts, ok := Field(row, "counts").(bson.D); ok {
		failures := bson.D{}
		for _, e := range counts {
			key, isRead := strings.CutPrefix(e.Key, "r")
			if isRead {
				key = "read:" + key
			} else {
				key = strings.TrimLeft(e.Key, "e")
			}
			failures = append(failures, bson.E{Key: key, Value: e.Value})
		}
		set = append(set, bson.E{Key: "failures", Value: failures})
	}
	same := bson.D{{Key: "_id", Value: Field(row, "_id")}, {Key: "position", Value: Field(row, "position")}}
	update := bson.D{{Key: "$set", Value: set}, {Key: "$unset", Value: bson.D{{Key: "seq", Value: ""}, {Key: "counts", Value: ""}, {Key: "skips", Value: ""}}}}
	ctx, cancel := Answered(ctx)
	defer cancel()
	_, err := db.Collection(Subscriptions).UpdateOne(ctx, same, update)
	return err
}
