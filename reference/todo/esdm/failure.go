package esdm

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"reflect"
	"strings"
	"syscall"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/x/mongo/driver/auth"
	"go.mongodb.org/mongo-driver/v2/x/mongo/driver/topology"
)

// DeterministicAttempts is how many real failures of one event or one boot step end it.
const DeterministicAttempts = 3

const (
	// InitialDelay is the pause after the first failed try.
	InitialDelay = 500 * time.Millisecond
	// MaxDelay caps the pause, as a transient failure is retried for ever.
	MaxDelay = 30 * time.Second
)

// UnreadableError is the text of a failure whose own value cannot be read.
const UnreadableError = "unreadable error"

// FailureKind is what a failure means for the event or the command it happened on.
type FailureKind int

const (
	// Transient is a lost race or an unreachable store: retried without limit, never counted.
	Transient FailureKind = iota
	// Refusal is the domain's answer to a command, so the reaction is done.
	Refusal
	// Fatal is anything else: counted, and the third one halts.
	Fatal
)

// Failure is why a step did not finish.
type Failure struct {
	Kind FailureKind
	// Misconfigured marks a store that refused the app's own settings: never transient, and exit 78 at boot.
	Misconfigured bool
	Message       string
}

func (f *Failure) Error() string {
	return f.Message
}

// IsTransient tells a failure that a later try gets past.
func (f *Failure) IsTransient() bool {
	return f.Kind == Transient
}

// TransientFailure is an outage.
func TransientFailure(message string) *Failure {
	return &Failure{Kind: Transient, Message: message}
}

// FatalFailure counts.
func FatalFailure(message string) *Failure {
	return &Failure{Kind: Fatal, Message: message}
}

// MisconfiguredFailure is a setting no later try gets past.
func MisconfiguredFailure(message string) *Failure {
	return &Failure{Kind: Fatal, Misconfigured: true, Message: message}
}

// storeFailure is a failure of a store: an outage is transient, anything else counts.
func storeFailure(outage, misconfigured bool, message string) *Failure {
	if outage && !misconfigured {
		return TransientFailure(message)
	}
	return &Failure{Kind: Fatal, Misconfigured: misconfigured, Message: message}
}

// Delay is the pause after the attempt-th failed try, doubling from InitialDelay up to MaxDelay.
func Delay(attempt int) time.Duration {
	shift := min(max(attempt-1, 0), 16)
	return min(InitialDelay*time.Duration(1<<shift), MaxDelay)
}

// Classify is M5 `classify`: any error the app meets, by its chain of causes, the error itself first. The first link a
// store, a transport or the app knows decides; the text of an error never does.
func Classify(err error) (failure *Failure) {
	defer func() {
		if recover() != nil {
			failure = FatalFailure(UnreadableError)
		}
	}()
	message := Chain(err)
	if message == UnreadableError {
		return FatalFailure(message)
	}
	link := err
	for i := 0; i < MaxCauses && link != nil; i++ {
		if known := knownLink(link); known != nil {
			known.Message = message
			return known
		}
		link = unwrap(link)
	}
	return FatalFailure(message)
}

func knownLink(link error) *Failure {
	switch e := link.(type) {
	case *Failure:
		copied := *e
		return &copied
	case *APIError:
		return apiFailure(e)
	case *DomainError:
		return apiFailure(e.API())
	}
	if known := storeLink(link); known != nil {
		return known
	}
	if isMongo(link) {
		return mongoFailure(link)
	}
	return brokenLine(link)
}

func apiFailure(e *APIError) *Failure {
	kind := Fatal
	if e.IsTransient() {
		kind = Transient
	} else if e.IsRefusal() {
		kind = Refusal
	}
	return &Failure{Kind: kind, Misconfigured: e.Misconfigured, Message: e.HaltText()}
}

// brokenLine is a connection that was refused, broke off or gave no answer in time; a TLS layer that refuses the
// bytes, a certificate or a version counts.
func brokenLine(link error) *Failure {
	var record tls.RecordHeaderError
	var alert tls.AlertError
	var verify *tls.CertificateVerificationError
	var authority x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var invalid x509.CertificateInvalidError
	if errors.As(link, &record) || errors.As(link, &alert) || errors.As(link, &verify) || errors.As(link, &authority) ||
		errors.As(link, &hostname) || errors.As(link, &invalid) {
		return nil
	}
	switch link {
	// No stop of the app cancels a step half way, so a stray cancel is retried, never counted.
	case io.EOF, io.ErrUnexpectedEOF, context.DeadlineExceeded, context.Canceled:
		return TransientFailure(link.Error())
	}
	if errno, ok := link.(syscall.Errno); ok {
		switch errno {
		case syscall.ECONNREFUSED, syscall.ECONNRESET, syscall.ECONNABORTED, syscall.EPIPE, syscall.ENOTCONN, syscall.ETIMEDOUT,
			syscall.EHOSTUNREACH, syscall.ENETUNREACH, syscall.EINTR:
			return TransientFailure(link.Error())
		}
		return nil
	}
	if timeout, ok := link.(net.Error); ok && timeout.Timeout() {
		return TransientFailure(link.Error())
	}
	// After the boot a host that does not resolve is a blip of the name server.
	if _, ok := link.(*net.DNSError); ok {
		return TransientFailure(link.Error())
	}
	return nil
}

// The read store's own answers: a lost connection or a server going down or not yet up.
var (
	mongoRetryLabels    = []string{"RetryableWriteError", "TransientTransactionError", "NetworkError", "ResetPool", "PoolRequstedRetry"}
	mongoTransientCodes = []int{6, 7, 89, 91, 189, 9001, 10107, 11600, 11602, 13435, 13436}
	// Unauthorized and AuthenticationFailed, and an index of the same name or keys with another definition: settings no
	// retry fixes.
	mongoMisconfiguredCodes = []int{13, 18, 68, 85, 86}
)

func isMongo(link error) bool {
	t := reflect.TypeOf(link)
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return strings.HasPrefix(t.PkgPath(), "go.mongodb.org/mongo-driver/")
}

func mongoFailure(err error) *Failure {
	var server mongo.ServerError
	hasCode := func(codes []int) bool {
		if !errors.As(err, &server) {
			return false
		}
		for _, code := range codes {
			if server.HasErrorCode(code) {
				return true
			}
		}
		return false
	}
	var labeled mongo.LabeledError
	labeledWith := func(labels []string) bool {
		if !errors.As(err, &labeled) {
			return false
		}
		for _, label := range labels {
			if labeled.HasErrorLabel(label) {
				return true
			}
		}
		return false
	}
	var selection topology.ServerSelectionError
	var refused *auth.Error
	misconfigured := hasCode(mongoMisconfiguredCodes) || errors.As(err, &refused)
	unreachable := mongo.IsTimeout(err) || mongo.IsNetworkError(err) || errors.As(err, &selection) || hasCode(mongoTransientCodes) ||
		labeledWith(mongoRetryLabels) || errors.Is(err, topology.ErrPoolClosed) || errors.Is(err, mongo.ErrClientDisconnected)
	return storeFailure(unreachable, misconfigured, Chain(err))
}
