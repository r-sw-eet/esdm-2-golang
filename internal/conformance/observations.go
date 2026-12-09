package conformance

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/r-sw-eet/esdm-2-golang/internal/model"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// Observations are the records of one run: the steps, then the checkpoints.
type Observations struct {
	Steps, Checkpoints []Record
}

// Records are the steps and the checkpoints in one list.
func (o *Observations) Records() []Record {
	return append(slices.Clone(o.Steps), o.Checkpoints...)
}

// Normalized is step 6 over raw observations, once every capture is known. ordered names the queries whose `items`
// keep their order, since they declare a sort.
func (o *Observations) Normalized(captures *Captures, ordered []string) Observations {
	apply := func(records []Record) []Record {
		out := make([]Record, len(records))
		for i, r := range records {
			// Every read of the event tap is an events checkpoint, whatever its name, as in the other runners.
			events := r.Kind == Checkpoint && (r.Endpoint == "GET _dev/events" || r.Name == "events")
			r.Body = NormalizeBody(events, r.Body, captures, slices.Contains(ordered, QueryName(r.Endpoint)))
			out[i] = r
		}
		return out
	}
	return Observations{Steps: apply(o.Steps), Checkpoints: apply(o.Checkpoints)}
}

func (r *Record) object() *pure.Object {
	return pure.NewObject(string(r.Kind), r.Name, "endpoint", r.Endpoint, "status", r.Status, "body", r.Body)
}

// Pretty is the layout of the golden files: four spaces, unescaped text, a final newline.
func (o *Observations) Pretty() string {
	section := func(records []Record) []any {
		out := []any{}
		for i := range records {
			out = append(out, records[i].object())
		}
		return out
	}
	var b bytes.Buffer
	encoder := json.NewEncoder(&b)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "    ")
	if err := encoder.Encode(pure.NewObject("steps", section(o.Steps), "checkpoints", section(o.Checkpoints))); err != nil {
		return pure.Text(o)
	}
	return b.String()
}

// LoadObservations reads a golden file.
func LoadObservations(path string) (Observations, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Observations{}, err
	}
	doc, err := pure.ParseJSON(raw)
	if err != nil {
		return Observations{}, fmt.Errorf("parsing %s: %w", path, err)
	}
	root, _ := doc.(*pure.Object)
	read := func(section string, kind Kind) ([]Record, error) {
		list, _ := root.At(section).([]any)
		var out []Record
		for _, raw := range list {
			r, _ := raw.(*pure.Object)
			name, ok1 := r.At(string(kind)).(string)
			endpoint, ok2 := r.At("endpoint").(string)
			if !ok1 || !ok2 {
				return nil, fmt.Errorf("%s: a %s record has no %s or endpoint", path, section, kind)
			}
			out = append(out, Record{Kind: kind, Name: name, Endpoint: endpoint, Status: r.At("status"), Body: r.At("body")})
		}
		return out, nil
	}
	steps, err := read("steps", Step)
	if err != nil {
		return Observations{}, err
	}
	checkpoints, err := read("checkpoints", Checkpoint)
	return Observations{Steps: steps, Checkpoints: checkpoints}, err
}

// LoadYAML is the first document of a YAML file, in the shapes of pure.ParseJSON.
func LoadYAML(path string) (any, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	docs, err := model.ParseDocuments(string(raw))
	if err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	if len(docs) == 0 {
		return nil, nil
	}
	return docs[0], nil
}

// LoadRegistry reads `registry.yaml`; an entry without endpoint or field matches every one.
func LoadRegistry(path string) (*Registry, error) {
	doc, err := LoadYAML(path)
	if err != nil {
		return nil, err
	}
	root, _ := doc.(*pure.Object)
	list, _ := root.At("divergences").([]any)
	registry := &Registry{}
	for _, raw := range list {
		e, _ := raw.(*pure.Object)
		text := func(key, fallback string) string {
			if s, ok := e.At(key).(string); ok {
				return s
			}
			return fallback
		}
		entry := Entry{Endpoint: text("endpoint", "*"), Field: text("field", "*"), Reason: text("reason", "")}
		if targets, ok := e.At("targets").([]any); ok {
			entry.Targets = []string{}
			for _, t := range targets {
				if s, ok := t.(string); ok {
					entry.Targets = append(entry.Targets, s)
				}
			}
		}
		registry.Entries = append(registry.Entries, entry)
	}
	return registry, nil
}

// Report is a comparison with the misses of the scenario's own expectations.
type Report struct {
	Comparison
	Misses int
}

// Passed is a run without an unmasked divergence and without a missed expectation.
func (r *Report) Passed() bool { return r.Comparison.Passed() && r.Misses == 0 }

// Render is one block per record, then one line per field, golden above got; masked ones first.
func (r *Report) Render() string {
	var b strings.Builder
	for _, masked := range []bool{true, false} {
		label := "DIVERGENCE"
		if masked {
			label = "registered"
		}
		last := ""
		for _, d := range r.Divergences {
			if d.Masked != masked {
				continue
			}
			if d.Record != last {
				fmt.Fprintf(&b, "  %s  %s\n", label, d.Record)
				last = d.Record
			}
			fmt.Fprintf(&b, "      %s\n          golden: %s\n          got:    %s\n", d.Field, d.Golden, d.Got)
			if d.Reason != "" {
				fmt.Fprintf(&b, "          reason: %s\n", strings.Join(strings.Fields(d.Reason), " "))
			}
		}
	}
	return b.String()
}

// Summary is the last line of a run.
func (r *Report) Summary(app, target string) string {
	registered, failures, records := 0, 0, map[string]bool{}
	for _, d := range r.Divergences {
		if d.Masked {
			registered++
		} else {
			failures++
			records[d.Record] = true
		}
	}
	if r.Passed() {
		return fmt.Sprintf("[OK] %s [%s]: %d records match the golden answers (%d registered divergences)", app, target, r.Records, registered)
	}
	return fmt.Sprintf("[FAIL] %s [%s]: %d missed expectations, %d unregistered divergences in %d of %d records (%d registered)",
		app, target, r.Misses, failures, len(records), r.Records, registered)
}
