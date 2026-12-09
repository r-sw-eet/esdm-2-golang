package pure

import (
	"crypto/rand"
	"crypto/sha1"
	"encoding/binary"
	"fmt"
	"strconv"
	"time"
)

// namespaceURL is the URL namespace of RFC 9562, 6ba7b811-9dad-11d1-80b4-00c04fd430c8.
var namespaceURL = [16]byte{0x6b, 0xa7, 0xb8, 0x11, 0x9d, 0xad, 0x11, 0xd1, 0x80, 0xb4, 0x00, 0xc0, 0x4f, 0xd4, 0x30, 0xc8}

func uuidText(u [16]byte) string {
	return fmt.Sprintf("%x-%x-%x-%x-%x", u[0:4], u[4:6], u[6:8], u[8:10], u[10:16])
}

// uuidV5 is the name-based UUID of a text in the URL namespace.
func uuidV5(name string) string {
	hash := sha1.New()
	hash.Write(namespaceURL[:])
	hash.Write([]byte(name))
	var u [16]byte
	copy(u[:], hash.Sum(nil))
	u[6] = u[6]&0x0f | 0x50
	u[8] = u[8]&0x3f | 0x80
	return uuidText(u)
}

func uuidV7() string {
	var u [16]byte
	_, _ = rand.Read(u[:])
	binary.BigEndian.PutUint64(u[0:8], uint64(time.Now().UnixMilli())<<16|binary.BigEndian.Uint64(u[0:8])&0xffff)
	u[6] = u[6]&0x0f | 0x70
	u[8] = u[8]&0x3f | 0x80
	return uuidText(u)
}

// MintedID is the id a create gives its subject: the same on every replay of a reaction (nil: a request from outside).
func MintedID(causation *string) string {
	if causation == nil {
		return uuidV7()
	}
	return uuidV5(*causation)
}

// CausationID is what a reaction to the index-th effect of an event records as its cause.
func CausationID(subscription, eventID string, index int) string {
	return subscription + ":" + eventID + ":" + strconv.Itoa(index)
}

// OutboxID is the id of one outbox command of a process manager.
func OutboxID(process, key, trigger string, index int) string {
	return process + ":" + key + ":" + trigger + ":" + strconv.Itoa(index)
}

// ArmingID is the id of one arming of a timer, the same on every replay. The trigger is an event's position or the
// arming id of the firing that armed it.
func ArmingID(process, key, timer, trigger string) string {
	return uuidV5(process + ":" + key + ":" + timer + ":" + trigger)
}

func isSafe(id string) bool {
	if id == "" {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// AssertSafeID checks the id a caller gives a create, as the JSON value it sent: one subject segment both stores take.
func AssertSafeID(id any) (string, *APIError) {
	text, ok := id.(string)
	if !ok || !isSafe(text) {
		return "", InvalidID()
	}
	return text, nil
}

// SubjectID is the id a mutate reads its subject by: an unsafe one is empty, and the empty subject has no events.
func SubjectID(id any) string {
	text, _ := AssertSafeID(id)
	return text
}
