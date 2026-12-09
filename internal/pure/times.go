package pure

import (
	"time"
)

const (
	// InitialDelay is the pause after the first failed try.
	InitialDelay = 500 * time.Millisecond
	// MaxDelay caps the pause, as a transient failure is retried for ever.
	MaxDelay = 30 * time.Second
)

// Delay is the pause after the attempt-th failed try, doubling from InitialDelay up to MaxDelay.
func Delay(attempt int) time.Duration {
	shift := min(max(attempt-1, 0), 16)
	return min(InitialDelay*time.Duration(1<<shift), MaxDelay)
}

// After is the due time of a timer armed at from with a delay; a month that lacks the day gives its last day.
func After(from time.Time, value int64, unit string) time.Time {
	switch unit {
	case "seconds":
		return from.Add(time.Duration(value) * time.Second)
	case "minutes":
		return from.Add(time.Duration(value) * time.Minute)
	case "hours":
		return from.Add(time.Duration(value) * time.Hour)
	case "days":
		return from.Add(time.Duration(value) * 24 * time.Hour)
	case "weeks":
		return from.Add(time.Duration(value) * 7 * 24 * time.Hour)
	case "months":
		return addMonths(from, value)
	case "years":
		return addMonths(from, value*12)
	}
	return from
}

func addMonths(from time.Time, months int64) time.Time {
	if months < 0 {
		return from
	}
	utc := from.UTC()
	index := int64(utc.Year())*12 + int64(utc.Month()-1) + months
	year, month := int(index/12), int(index%12)+1
	d := min(utc.Day(), daysIn(year, month))
	return time.Date(year, time.Month(month), d, utc.Hour(), utc.Minute(), utc.Second(), utc.Nanosecond(), time.UTC)
}

// At is a due time as a state stored it; a day is its midnight in UTC, and anything that is no time arms nothing.
func At(value any) (time.Time, bool) {
	text, ok := value.(string)
	if !ok {
		return time.Time{}, false
	}
	utc := text + "T00:00:00.000Z"
	if !IsDay(text) {
		if utc, ok = InUTC(text); !ok {
			return time.Time{}, false
		}
	}
	t, err := time.Parse(time.RFC3339Nano, utc)
	return t, err == nil
}

// StoreTime reads the time of an event as a store writes it.
func StoreTime(text string) (time.Time, error) {
	return time.Parse(time.RFC3339Nano, text)
}
