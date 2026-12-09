package esdm

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

const (
	// positionField is the position of the event that last wrote a row: a write lands only on a row that is older, so an
	// event handled again never sets a row back.
	positionField = "_position"
	// MaxRows is more rows than any store holds, and still a number MongoDB takes as a count.
	MaxRows = 1 << 50
	// DeletedKeep is how long a delete is remembered at least, and DeletedSweep how often the worker looks for older
	// ones.
	DeletedKeep  = 24 * time.Hour
	DeletedSweep = time.Hour
	// distinctTooLarge is MongoDB's answer to a distinct whose values hold more than one document.
	distinctTooLarge = 17217
	// textsStep is how many rows one step of texts reads.
	textsStep = 10_000
	// Marks is per collection the definition its derived fields follow, and how far an upgrade is.
	Marks = "derived_fields"
)

// ReadModel is a read model as the app keeps it.
type ReadModel struct {
	Collection   string
	Subscription string
	// Columns are the columns an answer shows, the key first.
	Columns []string
	// Indexed are the fields a query filters by.
	Indexed []string
	// Deletes tells a read model an event removes rows from, so the positions of the deletes are kept.
	Deletes bool
	// Definition is what the fields a query sorts or searches by follow; rows with the mark of another one are
	// upgraded. Empty for a read model without such fields.
	Definition string
	// Upgrade gives every row the derived fields of this release; nil for a read model without them.
	Upgrade func(context.Context, *mongo.Database) error
}

// Rows is the collection of the rows.
func (m *ReadModel) Rows(db *mongo.Database) *mongo.Collection {
	return db.Collection(m.Collection)
}

// Deleted is the ids of removed rows, each with the position of its delete and when that was handled.
func (m *ReadModel) Deleted(db *mongo.Database) *mongo.Collection {
	return db.Collection(m.Collection + "_deleted")
}

// RowPosition is the position a row write carries: the event's place in the log.
func RowPosition(event StoredEvent) int64 {
	position, err := Position(event.ID)
	if err != nil {
		return -1
	}
	return position
}

// older is the row key, when it was last written by an event before position.
func older(key any, position int64) bson.D {
	return bson.D{{Key: "_id", Value: key}, {Key: "$or", Value: bson.A{
		bson.D{{Key: positionField, Value: bson.D{{Key: "$exists", Value: false}}}},
		bson.D{{Key: positionField, Value: bson.D{{Key: "$lt", Value: position}}}}}}}
}

// Upsert is M13 `upsert`: the whole row, unless a newer event wrote or removed it already.
func Upsert(ctx context.Context, db *mongo.Database, model *ReadModel, key any, row *Object, position int64) error {
	if removed, err := removedLater(ctx, db, model, key, position); removed || err != nil {
		return err
	}
	doc := append(Doc(row), bson.E{Key: "_id", Value: key}, bson.E{Key: positionField, Value: position})
	call, cancel := Answered(ctx)
	_, err := model.Rows(db).ReplaceOne(call, older(key, position), doc, options.Replace().SetUpsert(true))
	cancel()
	// The row exists with a newer position: the insert the upsert tried collides with it.
	if err != nil && !DuplicateKey(err) {
		return err
	}
	// Again, since another worker may have removed it while it was written.
	_, err = removedLater(ctx, db, model, key, position)
	return err
}

// removedLater tells whether a later event removed the row. A worker may have written it after that delete and ended, so
// it goes here.
func removedLater(ctx context.Context, db *mongo.Database, model *ReadModel, key any, position int64) (bool, error) {
	if !model.Deletes {
		return false, nil
	}
	doc, err := one(ctx, model.Deleted(db), bson.D{{Key: "_id", Value: key}}, nil)
	if err != nil {
		return false, err
	}
	removed, ok := Integer(Field(doc, "position"))
	if doc == nil || !ok || removed < position {
		return false, nil
	}
	call, cancel := Answered(ctx)
	defer cancel()
	_, err = model.Rows(db).DeleteOne(call, older(key, removed))
	return err == nil, err
}

// Stated are the columns an event changes: a field that is absent says nothing, a null that is there clears.
func Stated(payload *Object, fields ...string) *Object {
	out := NewObject()
	for _, name := range fields {
		if value, ok := payload.Get(name); ok {
			out.Set(name, value)
		}
	}
	return out
}

// Update is some columns of an existing row, under the same rule as Upsert.
func Update(ctx context.Context, db *mongo.Database, model *ReadModel, key any, set *Object, position int64) error {
	fields := append(Doc(set), bson.E{Key: positionField, Value: position})
	call, cancel := Answered(ctx)
	defer cancel()
	_, err := model.Rows(db).UpdateOne(call, older(key, position), bson.D{{Key: "$set", Value: fields}})
	return err
}

// Delete is M13 `delete`: removes the row, unless a newer event wrote it, and keeps the position of the delete.
func Delete(ctx context.Context, db *mongo.Database, model *ReadModel, key any, position int64) error {
	memory := bson.D{{Key: "$max", Value: bson.D{{Key: "position", Value: position}}}, {Key: "$set", Value: bson.D{{Key: "at", Value: Now()}}}}
	call, cancel := Answered(ctx)
	_, err := model.Deleted(db).UpdateOne(call, bson.D{{Key: "_id", Value: key}}, memory, options.UpdateOne().SetUpsert(true))
	cancel()
	if err != nil {
		return err
	}
	call, cancel = Answered(ctx)
	defer cancel()
	_, err = model.Rows(db).DeleteOne(call, older(key, position))
	return err
}

// ForgetDeletes drops the deletes no redelivery can ask for any more: old ones, below the stored cursor.
func ForgetDeletes(ctx context.Context, db *mongo.Database, model *ReadModel) error {
	position, err := LoadCursor(ctx, db, model.Subscription)
	if err != nil || position == nil {
		return err
	}
	at := ISO(time.Now().Add(-DeletedKeep))
	call, cancel := Answered(ctx)
	defer cancel()
	_, err = model.Deleted(db).DeleteMany(call, bson.D{{Key: "at", Value: bson.D{{Key: "$lt", Value: at}}}, {Key: "position", Value: bson.D{{Key: "$lt", Value: *position}}}})
	return err
}

// Forgetting runs in the worker, at its start and once an hour, until it stops.
func Forgetting(db *mongo.Database, models []*ReadModel, stopping *Ended) {
	every := time.NewTicker(DeletedSweep)
	defer every.Stop()
	for first := true; ; first = false {
		if !first {
			select {
			case <-every.C:
			case <-stopping.Done():
				return
			}
		}
		for _, model := range models {
			if !model.Deletes {
				continue
			}
			if err := ForgetDeletes(context.Background(), db, model); err != nil {
				slog.Warn("old deletes not removed, the next round tries again", "collection", model.Collection, "error", Classify(err).Message)
			}
		}
	}
}

// FindRow is M13 `find`: one row by its key.
func FindRow(ctx context.Context, db *mongo.Database, model *ReadModel, key string) (*Object, error) {
	doc, err := one(ctx, model.Rows(db), bson.D{{Key: "_id", Value: key}}, nil)
	if err != nil || doc == nil {
		return nil, err
	}
	return FromBSON(doc).(*Object), nil
}

// count is a number of rows as MongoDB takes it.
func count(rows int64) int64 {
	return min(max(rows, 0), MaxRows)
}

// Page is M13 `page`: the rows of one page in sort order, and how many match across all pages, from one read. Two reads
// would let a row projected in between sit in only one of the two.
func Page(ctx context.Context, rows *mongo.Collection, filter, sort *Object, limit, offset int64) ([]*Object, int64, error) {
	items := bson.A{bson.D{{Key: "$skip", Value: count(offset)}}}
	if limit > 0 {
		items = append(items, bson.D{{Key: "$limit", Value: count(limit)}})
	}
	// The order sits before the split, so the store can take it from an index. The rows leave it one by one: a page of
	// large ones is no document the store could answer.
	pipeline := mongo.Pipeline{
		{{Key: "$match", Value: Doc(filter)}},
		{{Key: "$sort", Value: Doc(sort)}},
		{{Key: "$facet", Value: bson.D{{Key: "items", Value: items}, {Key: "total", Value: bson.A{bson.D{{Key: "$count", Value: "n"}}}}}}},
		{{Key: "$unwind", Value: bson.D{{Key: "path", Value: "$items"}, {Key: "preserveNullAndEmptyArrays", Value: true}}}},
	}
	call, cancel := Answered(ctx)
	defer cancel()
	cursor, err := rows.Aggregate(call, pipeline)
	if err != nil {
		return nil, 0, err
	}
	var answer []bson.D
	if err := cursor.All(call, &answer); err != nil {
		return nil, 0, err
	}
	var total int64
	if len(answer) > 0 {
		if totals, ok := Field(answer[0], "total").(bson.A); ok && len(totals) > 0 {
			if first, ok := totals[0].(bson.D); ok {
				total, _ = Integer(Field(first, "n"))
			}
		}
	}
	found := []*Object{}
	for _, doc := range answer {
		if row, ok := Field(doc, "items").(bson.D); ok {
			found = append(found, FromBSON(row).(*Object))
		}
	}
	return found, total, nil
}

// Candidates is M13 `candidates`: the rows a search can match, whole.
func Candidates(ctx context.Context, rows *mongo.Collection, filter *Object) ([]*Object, error) {
	call, cancel := Answered(ctx)
	defer cancel()
	cursor, err := rows.Find(call, Doc(filter))
	if err != nil {
		return nil, err
	}
	var docs []bson.D
	if err := cursor.All(call, &docs); err != nil {
		return nil, err
	}
	out := make([]*Object, 0, len(docs))
	for _, doc := range docs {
		out = append(out, FromBSON(doc).(*Object))
	}
	return out, nil
}

// Distinct is M13 `distinct`: the texts one field takes over all rows, the items of a list each on its own.
func Distinct(ctx context.Context, rows *mongo.Collection, field string) (map[string]bool, error) {
	call, cancel := Answered(ctx)
	defer cancel()
	var values []any
	err := rows.Distinct(call, field, bson.D{}).Decode(&values)
	var server mongo.ServerError
	if err != nil && errors.As(err, &server) && server.HasErrorCode(distinctTooLarge) {
		return Texts(ctx, rows, field)
	}
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, value := range values {
		if text, ok := value.(string); ok {
			out[text] = true
		}
	}
	return out, nil
}

// Texts are the texts in the lists at these paths over all rows, however many there are.
func Texts(ctx context.Context, rows *mongo.Collection, paths ...string) (map[string]bool, error) {
	projection := bson.D{}
	for _, path := range paths {
		projection = append(projection, bson.E{Key: path, Value: 1})
	}
	found := map[string]bool{}
	var after any
	for {
		rest := bson.D{}
		if after != nil {
			rest = bson.D{{Key: "_id", Value: bson.D{{Key: "$gt", Value: after}}}}
		}
		call, cancel := Answered(ctx)
		cursor, err := rows.Find(call, rest, options.Find().SetSort(bson.D{{Key: "_id", Value: 1}}).SetLimit(textsStep).SetProjection(projection))
		if err != nil {
			cancel()
			return nil, err
		}
		var docs []bson.D
		err = cursor.All(call, &docs)
		cancel()
		if err != nil {
			return nil, err
		}
		for _, doc := range docs {
			for _, path := range paths {
				for _, text := range textsAt(FromBSON(doc), strings.Split(path, ".")) {
					found[text] = true
				}
			}
			after = Field(doc, "_id")
		}
		if len(docs) < textsStep {
			return found, nil
		}
	}
}

// textsAt are the texts at a path of a value: a text, or the texts of a list.
func textsAt(value any, path []string) []string {
	for _, step := range path {
		o, ok := value.(*Object)
		if !ok {
			return nil
		}
		value = o.At(step)
	}
	switch x := value.(type) {
	case string:
		return []string{x}
	case []any:
		var out []string
		for _, item := range x {
			if text, ok := item.(string); ok {
				out = append(out, text)
			}
		}
		return out
	}
	return nil
}

// EnsureIndexes is M13 `ensure_indexes`: one index for each field a query filters by; an existing one of the same
// definition is kept.
func EnsureIndexes(ctx context.Context, db *mongo.Database, model *ReadModel, words ...string) error {
	var indexes []mongo.IndexModel
	for _, field := range append(append([]string{}, model.Indexed...), words...) {
		indexes = append(indexes, mongo.IndexModel{Keys: bson.D{{Key: field, Value: 1}}})
	}
	if len(indexes) == 0 {
		return nil
	}
	call, cancel := Answered(ctx)
	defer cancel()
	_, err := model.Rows(db).Indexes().CreateMany(call, indexes)
	return err
}

// Upgraded tells whether the worker has given every row the fields this release sorts and searches by; read models
// without derived fields have nothing to upgrade.
func Upgraded(ctx context.Context, db *mongo.Database, models []*ReadModel) (bool, error) {
	var wanted bson.A
	for _, model := range models {
		if model.Definition != "" {
			wanted = append(wanted, bson.D{{Key: "_id", Value: model.Collection}, {Key: "definition", Value: model.Definition}})
		}
	}
	if len(wanted) == 0 {
		return true, nil
	}
	call, cancel := Answered(ctx)
	defer cancel()
	found, err := db.Collection(Marks).CountDocuments(call, bson.D{{Key: "$or", Value: wanted}})
	return err == nil && found == int64(len(wanted)), err
}

// MongoRows is the rows of one read model as a query sees them (query.Rows).
type MongoRows struct {
	Ctx        context.Context
	Collection *mongo.Collection
}

// Page implements Rows.
func (m MongoRows) Page(filter, sort *Object, size, before int64) ([]*Object, int64, error) {
	return Page(m.Ctx, m.Collection, filter, sort, size, before)
}

// Find implements Rows.
func (m MongoRows) Find(filter *Object) ([]*Object, error) {
	return Candidates(m.Ctx, m.Collection, filter)
}

// Vocabulary implements Rows: every word the rows hold, first and second spellings alike.
func (m MongoRows) Vocabulary() (map[string]bool, error) {
	words := bson.D{{Key: "$concatArrays", Value: bson.A{
		bson.D{{Key: "$objectToArray", Value: bson.D{{Key: "$ifNull", Value: bson.A{"$_words", bson.D{}}}}}},
		bson.D{{Key: "$objectToArray", Value: bson.D{{Key: "$ifNull", Value: bson.A{"$_second", bson.D{}}}}}}}}}
	pipeline := mongo.Pipeline{
		{{Key: "$project", Value: bson.D{{Key: "_id", Value: 0}, {Key: "parts", Value: words}}}},
		{{Key: "$unwind", Value: "$parts"}},
		{{Key: "$unwind", Value: "$parts.v"}},
		{{Key: "$match", Value: bson.D{{Key: "parts.v", Value: bson.D{{Key: "$type", Value: "string"}}}}}},
		{{Key: "$group", Value: bson.D{{Key: "_id", Value: "$parts.v"}}}},
	}
	call, cancel := Answered(m.Ctx)
	defer cancel()
	cursor, err := m.Collection.Aggregate(call, pipeline)
	if err != nil {
		return nil, err
	}
	var found []bson.D
	if err := cursor.All(call, &found); err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, doc := range found {
		if word, ok := Field(doc, "_id").(string); ok {
			out[word] = true
		}
	}
	return out, nil
}

// Distinct implements Rows.
func (m MongoRows) Distinct(path string) (map[string]bool, error) {
	return Distinct(m.Ctx, m.Collection, path)
}
