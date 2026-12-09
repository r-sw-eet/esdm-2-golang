// Package model loads a folder of ESDM YAML files into a resolved model that the emitter and the gates read.
package model

import (
	"strings"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// Findings are what the checks of a model found, each `<code>: <document>: <text>`.
type Findings struct {
	Errors   []string
	Warnings []string
}

// Extend appends the findings of another check.
func (f *Findings) Extend(other Findings) {
	f.Errors = append(f.Errors, other.Errors...)
	f.Warnings = append(f.Warnings, other.Warnings...)
}

// Lifecycle is the role of a command or event for its aggregate.
type Lifecycle int

const (
	Create Lifecycle = iota
	Mutate
	Delete
)

// String is the name as the annotation spells it.
func (l Lifecycle) String() string {
	return [...]string{"create", "mutate", "delete"}[l]
}

// CreateVerbs are the first words of a name that make a command a create; "list a company" creates a listing.
var CreateVerbs = []string{"add", "create", "register", "open", "start", "new", "init", "submit", "draft", "place", "raise", "issue", "request", "list"}

// DeleteVerbs are the first words of a name that make a command a delete.
var DeleteVerbs = []string{"delete", "remove", "archive", "close", "cancel", "discard", "withdraw"}

// LifecycleAnnotation declares the lifecycle of a command or an event.
const LifecycleAnnotation = "esdm-extensions.io/lifecycle"

// LifecycleFromName is the annotation when there is one, else the first word of the name decides.
func LifecycleFromName(name string, annotation *string) (Lifecycle, error) {
	if annotation != nil {
		switch *annotation {
		case "create":
			return Create, nil
		case "mutate":
			return Mutate, nil
		case "delete":
			return Delete, nil
		}
		return 0, &InvalidLifecycleError{Name: name, Lifecycle: *annotation}
	}
	verb := name
	if i := strings.IndexAny(name, "-_"); i >= 0 {
		verb = name[:i]
	}
	switch {
	case contains(CreateVerbs, verb):
		return Create, nil
	case contains(DeleteVerbs, verb):
		return Delete, nil
	}
	return Mutate, nil
}

func contains(list []string, item string) bool {
	for _, x := range list {
		if x == item {
			return true
		}
	}
	return false
}

// Field is one JSON Schema property: of a state, a command or an event, a row or a parameter.
type Field struct {
	Name string
	// JSONType is the `type` as a text, "mixed" without one.
	JSONType   string
	Required   bool
	Default    any
	HasDefault bool
	IsIdentity bool
	// Nested are the properties of an object.
	Nested []Field
	// Element is the `items` of an array, named "item".
	Element   *Field
	Format    string
	HasFormat bool
	// Schema is the definition as the document has it.
	Schema *pure.Object
}

func buildField(name string, definition any, required bool) Field {
	def := Record(definition)
	field := Field{Name: name, JSONType: StringOr(def.At("type"), "mixed"), Required: required, Schema: def}
	if field.JSONType == "object" {
		field.Nested = SchemaFromRaw(def).Fields
	}
	if field.JSONType == "array" && def.Has("items") {
		element := buildField("item", def.At("items"), true)
		field.Element = &element
	}
	field.Default, field.HasDefault = def.Get("default")
	field.Format, field.HasFormat = StringOrNone(def.At("format"))
	return field
}

// Property is the nested field of this name.
func (f *Field) Property(name string) *Field {
	for i := range f.Nested {
		if f.Nested[i].Name == name {
			return &f.Nested[i]
		}
	}
	return nil
}

// IsCollection tells an array.
func (f *Field) IsCollection() bool { return f.JSONType == "array" }

// Schema is a JSON Schema object with its fields in declared order.
type Schema struct {
	Fields []Field
	Raw    *pure.Object
}

// SchemaFromRaw reads `{type, properties, required}`.
func SchemaFromRaw(raw *pure.Object) Schema {
	properties := Record(raw.At("properties"))
	var required []any
	if r, ok := raw.At("required").([]any); ok {
		required = r
	}
	schema := Schema{Raw: raw}
	for _, name := range properties.Keys() {
		isRequired := false
		for _, r := range required {
			isRequired = isRequired || r == name
		}
		schema.Fields = append(schema.Fields, buildField(name, properties.At(name), isRequired))
	}
	return schema
}

// Field is the field of this name, nil without one.
func (s *Schema) Field(name string) *Field {
	for i := range s.Fields {
		if s.Fields[i].Name == name {
			return &s.Fields[i]
		}
	}
	return nil
}

// Has tells whether the schema has the field.
func (s *Schema) Has(name string) bool { return s.Field(name) != nil }

func (s Schema) withIdentity(identity string) Schema {
	out := Schema{Raw: s.Raw, Fields: make([]Field, len(s.Fields))}
	for i, f := range s.Fields {
		f.IsIdentity = f.Name == identity
		out.Fields[i] = f
	}
	return out
}

// Event is a domain event of one aggregate.
type Event struct {
	Name           string
	Domain         string
	BoundedContext string
	Aggregate      string
	Data           Schema
	Lifecycle      Lifecycle
	// Type is the wire type: the `cloudevents.type` annotation, else `<domain>.<aggregate>.<event>`.
	Type string
}

// Command is a command of one aggregate, or of the free unit of a context.
type Command struct {
	Name           string
	Domain         string
	BoundedContext string
	Aggregate      string
	Data           Schema
	Publishes      []string
	Lifecycle      Lifecycle
	// Boundary is the boundary the command is bound to (0007 section 8), "" for one of an aggregate.
	Boundary           string
	AllowedWhileBroken []string
}

// PrimaryEvent is the first event the command publishes.
func (c *Command) PrimaryEvent() (string, bool) {
	if len(c.Publishes) == 0 {
		return "", false
	}
	return c.Publishes[0], true
}

// State is one state of a state machine.
type State struct {
	Name  string
	Final bool
}

// Transition is evolve: an event moves the machine to a state.
type Transition struct {
	Event, To string
}

// Admit is decide: a command is allowed from these states, under a FEEL guard when When is set.
type Admit struct {
	Command string
	From    []string
	When    string
	HasWhen bool
}

// StateMachine is the lifecycle of an aggregate (0001).
type StateMachine struct {
	Name           string
	BoundedContext string
	Aggregate      string
	Initial        string
	States         []State
	Transitions    []Transition
	Admits         []Admit
	Neutral        []string
}

// TransitionTarget is the state an event leads to; false for a neutral one.
func (m *StateMachine) TransitionTarget(event string) (string, bool) {
	for _, t := range m.Transitions {
		if t.Event == event {
			return t.To, true
		}
	}
	return "", false
}

// AdmitFor is the admit of a command, nil without one.
func (m *StateMachine) AdmitFor(command string) *Admit {
	for i := range m.Admits {
		if m.Admits[i].Command == command {
			return &m.Admits[i]
		}
	}
	return nil
}

// AdmittedIn are the states a command is allowed in: its `from`, or every state that is not final.
func (m *StateMachine) AdmittedIn(command string) []string {
	if admit := m.AdmitFor(command); admit != nil && len(admit.From) > 0 {
		return admit.From
	}
	var out []string
	for _, s := range m.States {
		if !s.Final {
			out = append(out, s.Name)
		}
	}
	return out
}

// StateNames are the names of the states in order.
func (m *StateMachine) StateNames() []string {
	out := make([]string, len(m.States))
	for i, s := range m.States {
		out[i] = s.Name
	}
	return out
}

// Aggregate is an event-sourced aggregate with its events, commands and state machine.
type Aggregate struct {
	Name           string
	Domain         string
	BoundedContext string
	// IdentityField is `identifiedBy.field`, "id" without one.
	IdentityField string
	State         Schema
	Events        []Event
	Commands      []Command
	StateMachine  *StateMachine
	Invariants    []NamedRule
	// Free is the unit of the free-standing events and bound commands of a context (0007 section 8): it has the
	// name of the context, no state and no state machine.
	Free bool
}

// NonIdentityState are the state fields without the identity.
func (a *Aggregate) NonIdentityState() []*Field {
	var out []*Field
	for i := range a.State.Fields {
		if a.State.Fields[i].Name != a.IdentityField {
			out = append(out, &a.State.Fields[i])
		}
	}
	return out
}

// Event is the event of this name, nil without one.
func (a *Aggregate) Event(name string) *Event {
	for i := range a.Events {
		if a.Events[i].Name == name {
			return &a.Events[i]
		}
	}
	return nil
}

// Command is the command of this name, nil without one.
func (a *Aggregate) Command(name string) *Command {
	for i := range a.Commands {
		if a.Commands[i].Name == name {
			return &a.Commands[i]
		}
	}
	return nil
}

// CreateEvent is the first event that creates, else the first event.
func (a *Aggregate) CreateEvent() *Event {
	for i := range a.Events {
		if a.Events[i].Lifecycle == Create {
			return &a.Events[i]
		}
	}
	if len(a.Events) > 0 {
		return &a.Events[0]
	}
	return nil
}

// Projection is an entry of a read model's `projections`.
type Projection struct {
	BoundedContext string
	// Aggregate is the aggregate, or the context for a free-standing event.
	Aggregate string
	Event     string
	Rule      string
	HasRule   bool
}

// ReadModel is a projection target of one context.
type ReadModel struct {
	Name           string
	Domain         string
	BoundedContext string
	Paradigm       string
	Columns        Schema
	Projections    []Projection
	Annotations    *pure.Object
}

// Key is the column that addresses a row: the first one.
func (r *ReadModel) Key() string {
	if len(r.Columns.Fields) == 0 {
		return "id"
	}
	return r.Columns.Fields[0].Name
}

// ProjectsEvent tells whether a projection names the event.
func (r *ReadModel) ProjectsEvent(event string) bool {
	for _, p := range r.Projections {
		if p.Event == event {
			return true
		}
	}
	return false
}

// Annotation is a text annotation of the read model.
func (r *ReadModel) Annotation(key string) (string, bool) {
	s, ok := r.Annotations.At(key).(string)
	return s, ok
}

// IsSearchIndex is `paradigm: search-index` (0009).
func (r *ReadModel) IsSearchIndex() bool { return r.Paradigm == "search-index" }

// NamedRule is a named FEEL or prose rule: a constraint, an invariant, an end condition.
type NamedRule struct {
	Name string
	Rule string
	// Feel is set by the config, the document or the prefix of the text; the others are prose.
	Feel bool
}

// Query is a query over one read model.
type Query struct {
	Name           string
	Domain         string
	BoundedContext string
	ReadModel      string
	Parameters     Schema
	Annotations    *pure.Object
	Paradigm       string
	Constraints    []NamedRule
	// IsList is `result.type: array` (0008 section 1).
	IsList bool
	Result *pure.Object
	Feel   bool
}

// Annotation is a text annotation of the query.
func (q *Query) Annotation(key string) (string, bool) {
	s, ok := q.Annotations.At(key).(string)
	return s, ok
}

// IsFeel tells a query that takes parameters, pages and answers `{ items, total }` (0008).
func (q *Query) IsFeel() bool {
	if q.Feel {
		return true
	}
	for _, c := range q.Constraints {
		if c.Feel {
			return true
		}
	}
	return false
}

// LangAnnotation declares the rule texts of a document FEEL (0002).
const LangAnnotation = "esdm-extensions.io/lang"

// EventRef is an event a document points at.
type EventRef struct {
	BoundedContext, Aggregate, Event string
}

// CommandRef is a command a document points at, of an aggregate or bound to a boundary.
type CommandRef struct {
	BoundedContext, Aggregate, Command string
	Boundary                           string
}

// BoundaryKey is an `identifiedBy` entry of a boundary.
type BoundaryKey struct {
	Name string
	// Source is command-payload, static or generated.
	Source       string
	Field        string
	HasField     bool
	Value        any
	HasValue     bool
	Generator    string
	HasGenerator bool
}

// Consult is an event type with the FEEL selector of one instance (0007).
type Consult struct {
	Event    EventRef
	Criteria string
}

// Boundary is a dynamic consistency boundary (0007).
type Boundary struct {
	Name           string
	BoundedContext string
	Feel           bool
	Keys           []BoundaryKey
	Consults       []Consult
	Invariants     []NamedRule
}

// Trigger starts a reaction of a process manager: an event, or a timer when Timer is set.
type Trigger struct {
	Event EventRef
	Timer string
}

// IsTimer tells a timer trigger.
func (t Trigger) IsTimer() bool { return t.Timer != "" }

// Timer of a process manager: after a calendar delay, or at a state property.
type Timer struct {
	Name      string
	After     int64
	AfterUnit string
	HasAfter  bool
	At        string
	HasAt     bool
}

// Reaction of a process manager.
type Reaction struct {
	When         Trigger
	Rule         string
	SetTimers    []string
	CancelTimers []string
	Emits        []CommandRef
}

// ProcessManager is a process manager (0006).
type ProcessManager struct {
	Name              string
	Feel              bool
	DeliveryGuarantee string
	IdempotencyOwner  string
	CorrelationField  string
	CorrelationSource string
	State             Schema
	StartsWhen        []EventRef
	EndsWhen          []NamedRule
	Timers            []Timer
	Reactions         []Reaction
}

// ExternalSystem is a catalog external-system (0010 section 1).
type ExternalSystem struct {
	Name string
	// Direction is inbound, outbound or bidirectional.
	Direction    string
	Category     string
	Capabilities []string
}

// AllowsOutbound tells a system the app may call.
func (s *ExternalSystem) AllowsOutbound() bool {
	return s.Direction == "outbound" || s.Direction == "bidirectional"
}

// AllowsInbound tells a system that may call the app.
func (s *ExternalSystem) AllowsInbound() bool {
	return s.Direction == "inbound" || s.Direction == "bidirectional"
}

// SideEffect of an event handler.
type SideEffect struct {
	Kind           string
	ExternalSystem string
	Rule           string
}

// EventHandler takes events in and has side effects.
type EventHandler struct {
	Name              string
	DeliveryGuarantee string
	Handles           []EventRef
	SideEffects       []SideEffect
	Constraints       []NamedRule
}

// BoundedContext holds its aggregates, read models and queries.
type BoundedContext struct {
	Name       string
	Domain     string
	Aggregates []Aggregate
	ReadModels []ReadModel
	Queries    []Query
}

// ReadModel is the read model of this name, nil without one.
func (c *BoundedContext) ReadModel(name string) *ReadModel {
	for i := range c.ReadModels {
		if c.ReadModels[i].Name == name {
			return &c.ReadModels[i]
		}
	}
	return nil
}

// Aggregate is the aggregate of this name, nil without one.
func (c *BoundedContext) Aggregate(name string) *Aggregate {
	for i := range c.Aggregates {
		if c.Aggregates[i].Name == name {
			return &c.Aggregates[i]
		}
	}
	return nil
}

// Policy sends every command of Emits for every event of Handles (0005).
type Policy struct {
	Name    string
	Domain  string
	Handles []EventRef
	Emits   []CommandRef
	// Mapping is the raw mapping of the config or the annotation; empty is the default convention.
	Mapping     string
	Constraints []NamedRule
}

// EventExample is an event with concrete data, of a scenario's given or then.
type EventExample struct {
	Event string
	Data  *pure.Object
}

// Scenario is a Given-When-Then scenario.
type Scenario struct {
	Name        string
	Given       []EventExample
	CommandName string
	CommandData *pure.Object
	ThenEvents  []EventExample
	// RejectionReason is the invariant a rejection names, or the reason of an older model, "rejected" without both.
	RejectionReason string
	IsRejection     bool
}

// Feature is a GWT feature of one aggregate.
type Feature struct {
	Name           string
	Domain         string
	BoundedContext string
	Aggregate      string
	Scenarios      []Scenario
}

// Model is the whole resolved model.
type Model struct {
	Domain          string
	BoundedContexts []BoundedContext
	Features        []Feature
	Policies        []Policy
	Boundaries      []Boundary
	ProcessManagers []ProcessManager
	ExternalSystems []ExternalSystem
	EventHandlers   []EventHandler
	// Findings are what the factory found while it resolved the documents.
	Findings Findings
}

// BoundedContext is the context of this name, nil without one.
func (m *Model) BoundedContext(name string) *BoundedContext {
	for i := range m.BoundedContexts {
		if m.BoundedContexts[i].Name == name {
			return &m.BoundedContexts[i]
		}
	}
	return nil
}

// Aggregate is the aggregate of a context, nil without one.
func (m *Model) Aggregate(context, name string) *Aggregate {
	if c := m.BoundedContext(context); c != nil {
		return c.Aggregate(name)
	}
	return nil
}

// Event is the event a reference names, nil without one.
func (m *Model) Event(r EventRef) *Event {
	if a := m.Aggregate(r.BoundedContext, r.Aggregate); a != nil {
		return a.Event(r.Event)
	}
	return nil
}

// Command is the command a reference names, nil without one.
func (m *Model) Command(r CommandRef) *Command {
	a := m.Aggregate(r.BoundedContext, r.Aggregate)
	if a == nil {
		return nil
	}
	for i := range a.Commands {
		if a.Commands[i].Name == r.Command && a.Commands[i].Boundary == r.Boundary {
			return &a.Commands[i]
		}
	}
	return nil
}

// Aggregates are every aggregate, in the order of the contexts.
func (m *Model) Aggregates() []*Aggregate {
	var out []*Aggregate
	for i := range m.BoundedContexts {
		for j := range m.BoundedContexts[i].Aggregates {
			out = append(out, &m.BoundedContexts[i].Aggregates[j])
		}
	}
	return out
}
