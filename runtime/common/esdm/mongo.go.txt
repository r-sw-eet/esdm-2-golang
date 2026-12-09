package esdm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"strconv"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// The bounds of the read store's client. The driver has none for one call as a whole, so every call gets MongoRead.
const (
	MongoPool    = 100
	MongoLife    = 30 * time.Second
	MongoConnect = 10 * time.Second
	MongoWait    = 5 * time.Second
	MongoRead    = 10 * time.Second
)

// ReadStore is the read store on MongoDB: the database of the app and the hosts it names, for the log and the boot check.
type ReadStore struct {
	DB    *mongo.Database
	Hosts []string
}

// ReadStoreOptions are the client settings of the read store at a URL, with the bounds above.
func ReadStoreOptions(url string) *options.ClientOptions {
	return options.Client().ApplyURI(url).SetMaxPoolSize(MongoPool).SetMaxConnIdleTime(MongoLife).
		SetConnectTimeout(MongoConnect).SetServerSelectionTimeout(MongoWait)
}

// OpenReadStore is the read store at a URL; nothing is called yet, the boot probe does that.
func OpenReadStore(url, database string) (*ReadStore, error) {
	opts := ReadStoreOptions(url)
	if err := opts.Validate(); err != nil {
		return nil, fmt.Errorf("readStore: %w", err)
	}
	client, err := mongo.Connect(opts)
	if err != nil {
		return nil, fmt.Errorf("readStore: %w", err)
	}
	return &ReadStore{DB: client.Database(database), Hosts: opts.Hosts}, nil
}

// Answered bounds one call of the read store: one without an answer in time, a wait for a full pool included, is an
// outage.
func Answered(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, MongoRead)
}

// Check is an authenticated call of the read store: listing the app's collections needs its credentials, a ping does
// not.
func (r *ReadStore) Check(ctx context.Context) error {
	ctx, cancel := Answered(ctx)
	defer cancel()
	_, err := r.DB.ListCollectionNames(ctx, bson.D{})
	return err
}

// Probe is one try of the boot check of the read store: every host resolves and the store takes the app's credentials.
func (r *ReadStore) Probe(ctx context.Context) *Failure {
	for _, address := range r.Hosts {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			host = address
		}
		if strings.HasSuffix(host, ".sock") {
			continue
		}
		found, err := net.DefaultResolver.LookupHost(ctx, host)
		if err != nil || len(found) == 0 {
			why := "no address"
			if err != nil {
				why = err.Error()
			}
			return MisconfiguredFailure(fmt.Sprintf("%s does not resolve: %s", host, why))
		}
	}
	if err := r.Check(ctx); err != nil {
		return Classify(err)
	}
	return nil
}

// Close ends the connections of the read store, giving up after a second.
func (r *ReadStore) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = r.DB.Client().Disconnect(ctx)
}

// DuplicateKey tells an insert that met a row of the same key.
func DuplicateKey(err error) bool {
	return mongo.IsDuplicateKeyError(err)
}

// NoDocument tells a read that found nothing.
func NoDocument(err error) bool {
	return errors.Is(err, mongo.ErrNoDocuments)
}

// ToBSON is a JSON value as the read store holds it: an object keeps the order of its keys, a whole number is an integer.
func ToBSON(value any) any {
	switch x := value.(type) {
	case *Object:
		doc := bson.D{}
		for _, key := range x.Keys() {
			doc = append(doc, bson.E{Key: key, Value: ToBSON(x.At(key))})
		}
		return doc
	case []any:
		list := bson.A{}
		for _, item := range x {
			list = append(list, ToBSON(item))
		}
		return list
	case json.Number:
		if isWhole(x) {
			if n, err := x.Int64(); err == nil {
				return n
			}
		}
		return float(x)
	}
	return value
}

// Doc is an object as a document of the read store.
func Doc(o *Object) bson.D {
	if o == nil {
		return bson.D{}
	}
	return ToBSON(o).(bson.D)
}

// FromBSON is a value of the read store as JSON, as a relaxed extended JSON reader sees it.
func FromBSON(value any) any {
	switch x := value.(type) {
	case bson.D:
		o := NewObject()
		for _, e := range x {
			o.Set(e.Key, FromBSON(e.Value))
		}
		return o
	case bson.M:
		o := NewObject()
		for key, item := range x {
			o.Set(key, FromBSON(item))
		}
		return o
	case bson.A:
		list := make([]any, len(x))
		for i, item := range x {
			list[i] = FromBSON(item)
		}
		return list
	case []any:
		list := make([]any, len(x))
		for i, item := range x {
			list[i] = FromBSON(item)
		}
		return list
	case int32:
		return Number(int64(x))
	case int64:
		return Number(x)
	case float64:
		return floatNumber(x)
	case bson.DateTime:
		return NewObject("$date", ISO(x.Time()))
	case bson.ObjectID:
		return NewObject("$oid", x.Hex())
	case bson.Null, bson.Undefined:
		return nil
	}
	return value
}

// floatNumber writes a double as a JSON reader of the family does: a whole one keeps its fraction.
func floatNumber(f float64) any {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return nil
	}
	text := strconv.FormatFloat(f, 'g', -1, 64)
	if !strings.ContainsAny(text, ".eE") {
		text += ".0"
	}
	return json.Number(text)
}

// Integer reads a number of a document as any writer may have stored it; a text is the form of an older release.
func Integer(value any) (int64, bool) {
	switch x := value.(type) {
	case int32:
		return int64(x), true
	case int64:
		return x, true
	case float64:
		if x == math.Trunc(x) {
			return int64(x), true
		}
	case string:
		n, err := strconv.ParseInt(x, 10, 64)
		return n, err == nil
	}
	return 0, false
}

// Field is the value of a key of a document, nil when it has none.
func Field(doc bson.D, key string) any {
	for _, e := range doc {
		if e.Key == key {
			return e.Value
		}
	}
	return nil
}

// HasField tells whether a document has a key.
func HasField(doc bson.D, key string) bool {
	for _, e := range doc {
		if e.Key == key {
			return true
		}
	}
	return false
}

// TextField is a text of a document, nil when the key holds none.
func TextField(doc bson.D, key string) *string {
	if text, ok := Field(doc, key).(string); ok {
		return &text
	}
	return nil
}
