package conformance

import (
	"slices"
	"strconv"
	"strings"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// Kind tells a step from a checkpoint; a record of one never stands in for the other.
type Kind string

const (
	Step       Kind = "step"
	Checkpoint Kind = "checkpoint"
	// Absent stands for a field or a record that is not there.
	Absent      = "absent"
	recordField = "record"
)

// Record is one observed answer.
type Record struct {
	Kind     Kind
	Name     string
	Endpoint string
	Status   any
	Body     any
}

// Key is `<METHOD> <path>#<step-or-checkpoint-name>`.
func (r *Record) Key() string { return r.Endpoint + "#" + r.Name }

// Entry is an accepted divergence of the registry; no targets means every target.
type Entry struct {
	Endpoint, Field, Reason string
	Targets                 []string
}

// Registry is `registry.yaml`.
type Registry struct{ Entries []Entry }

// Find is the entry that masks a field of a record for a target.
func (r *Registry) Find(key, field, target string) (*Entry, bool) {
	for i := range r.Entries {
		e := &r.Entries[i]
		if (e.Targets == nil || slices.Contains(e.Targets, target)) && Fnmatch(e.Endpoint, key) && Fnmatch(e.Field, field) {
			return e, true
		}
	}
	return nil, false
}

// Divergence is one field that differs, its values as canonical JSON or Absent.
type Divergence struct {
	Record, Field, Golden, Got string
	// Reason is the registry's, when an entry masks it.
	Reason string
	Masked bool
}

// Comparison is step 7: every divergence, those the registry masks among them.
type Comparison struct {
	Records     int
	Divergences []Divergence
}

// Passed is a run without an unmasked divergence.
func (c *Comparison) Passed() bool {
	return !slices.ContainsFunc(c.Divergences, func(d Divergence) bool { return !d.Masked })
}

type field struct{ name, value string }

// Flatten is a record as `status` and the `body...` paths of its leaves; an empty list or object is a leaf.
func Flatten(status, body any) []field {
	out := []field{{"status", Canonical(status)}}
	return flattenInto("body", body, out)
}

func flattenInto(prefix string, value any, out []field) []field {
	switch v := value.(type) {
	case *pure.Object:
		if v.Len() > 0 {
			for _, key := range v.Keys() {
				out = flattenInto(prefix+"."+key, v.At(key), out)
			}
			return out
		}
	case []any:
		if len(v) > 0 {
			for i, item := range v {
				out = flattenInto(prefix+"["+strconv.Itoa(i)+"]", item, out)
			}
			return out
		}
	}
	return append(out, field{prefix, Canonical(value)})
}

func lookup(fields []field, name string) (string, bool) {
	at := slices.IndexFunc(fields, func(f field) bool { return f.name == name })
	if at < 0 {
		return "", false
	}
	return fields[at].value, true
}

// Compare holds a run against the golden records: records match by kind and key, fields by their exact JSON text.
// The divergences are sorted by record and field.
func Compare(got, golden []Record, registry *Registry, target string) Comparison {
	result := Comparison{Records: len(golden)}
	add := func(d Divergence) {
		if entry, ok := registry.Find(d.Record, d.Field, target); ok {
			d.Masked, d.Reason = true, entry.Reason
		}
		result.Divergences = append(result.Divergences, d)
	}
	unmatched := slices.Clone(got)
	for i := range golden {
		want := &golden[i]
		key := want.Key()
		at := slices.IndexFunc(unmatched, func(r Record) bool { return r.Kind == want.Kind && r.Key() == key })
		if at < 0 {
			add(Divergence{Record: key, Field: recordField, Golden: "present", Got: Absent})
			continue
		}
		mine := unmatched[at]
		unmatched = slices.Delete(unmatched, at, at+1)
		wanted, observed := Flatten(want.Status, want.Body), Flatten(mine.Status, mine.Body)
		names := make([]string, 0, len(wanted)+len(observed))
		for _, f := range wanted {
			names = append(names, f.name)
		}
		for _, f := range observed {
			if _, ok := lookup(wanted, f.name); !ok {
				names = append(names, f.name)
			}
		}
		for _, name := range names {
			a, ok := lookup(wanted, name)
			if !ok {
				a = Absent
			}
			b, ok := lookup(observed, name)
			if !ok {
				b = Absent
			}
			if a != b {
				add(Divergence{Record: key, Field: name, Golden: a, Got: b})
			}
		}
	}
	for i := range unmatched {
		add(Divergence{Record: unmatched[i].Key(), Field: recordField, Golden: Absent, Got: "present"})
	}
	slices.SortStableFunc(result.Divergences, func(a, b Divergence) int {
		if c := strings.Compare(a.Record, b.Record); c != 0 {
			return c
		}
		return strings.Compare(a.Field, b.Field)
	})
	return result
}

// Fnmatch is Python's fnmatch, case-sensitive: `*` crosses every character, `?` is one, `[...]` a set, `\` escapes.
func Fnmatch(pattern, text string) bool {
	return matches([]rune(pattern), []rune(text))
}

func matches(p, t []rune) bool {
	if len(p) == 0 {
		return len(t) == 0
	}
	switch p[0] {
	case '*':
		for skip := 0; skip <= len(t); skip++ {
			if matches(p[1:], t[skip:]) {
				return true
			}
		}
		return false
	case '?':
		return len(t) > 0 && matches(p[1:], t[1:])
	case '[':
		if len(t) == 0 {
			return false
		}
		if in, used, ok := bracket(p[1:], t[0]); ok {
			return in && matches(p[1+used:], t[1:])
		}
		// An unterminated `[` is an ordinary character.
		return t[0] == '[' && matches(p[1:], t[1:])
	case '\\':
		if len(p) > 1 {
			return len(t) > 0 && t[0] == p[1] && matches(p[2:], t[1:])
		}
	}
	return len(t) > 0 && t[0] == p[0] && matches(p[1:], t[1:])
}

// bracket reads a set after its `[`: whether c is in it, and how many runes it took with its `]`.
func bracket(p []rune, c rune) (in bool, used int, ok bool) {
	i := 0
	negated := len(p) > 0 && (p[0] == '!' || p[0] == '^')
	if negated {
		i++
	}
	found, first := false, true
	for {
		if i >= len(p) {
			return false, 0, false
		}
		lo := p[i]
		if lo == ']' && !first {
			return found != negated, i + 1, true
		}
		first = false
		if lo == '\\' {
			if i++; i >= len(p) {
				return false, 0, false
			}
			lo = p[i]
		}
		i++
		hi := lo
		if i+1 < len(p) && p[i] == '-' && p[i+1] != ']' {
			hi = p[i+1]
			i += 2
			if hi == '\\' {
				if i >= len(p) {
					return false, 0, false
				}
				hi = p[i]
				i++
			}
		}
		found = found || lo <= c && c <= hi
	}
}

// Capture is step 4: what a step and its answer add to the captures. An id a POST minted goes under the step's own
// name when the step names none, unless it is captured already, so no id of one target reaches a golden file.
func Capture(step *pure.Object, answer any, captures *Captures) {
	named, hasName := step.At("capture").(string)
	if step.Has("post") {
		body, _ := answer.(*pure.Object)
		id, isText := body.At("id").(string)
		name := named
		if !hasName {
			name, _ = step.At("name").(string)
		}
		if isText && name != "" && (hasName || !captures.Holds(id)) {
			captures.Set(name, id)
		}
		return
	}
	if hasName {
		CaptureFromRows(step, named, answer, captures)
	}
}

// CaptureFromRows captures `capture_field` of the first row, by canonical order, whose value is not captured yet.
func CaptureFromRows(step *pure.Object, name string, body any, captures *Captures) {
	field, ok := step.At("capture_field").(string)
	if !ok {
		field = "id"
	}
	// Every list answers `{ items, total }` (0008), older goldens a bare array.
	if o, ok := body.(*pure.Object); ok && o.Has("items") {
		body = o.At("items")
	}
	rows, ok := SortIfList(body).([]any)
	if !ok {
		return
	}
	for _, raw := range rows {
		row, _ := raw.(*pure.Object)
		if value, ok := row.At(field).(string); ok && !captures.Holds(value) {
			captures.Set(name, value)
			return
		}
	}
}
