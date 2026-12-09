package model

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

const (
	mappingAnnotation = "esdm-extensions.io/mapping"
	typeAnnotation    = "cloudevents.type"
	allowedAnnotation = "esdm-extensions.io/allowed-while-broken"
	namespace         = "esdm-extensions.io/"
)

// Kinds that carry no behaviour an app could have.
var descriptive = []string{"subdomain", "context-mapping", "entity", "value-object", "domain-service", "actor", "story"}

var compiled = []string{
	"domain", "bounded-context", "aggregate", "event", "command", "state-machine", "read-model", "query", "feature", "policy",
	"dynamic-consistency-boundary", "process-manager", "external-system", "event-handler",
}

// Rules that no generator compiles (0002), by kind.
var notCompiled = []struct {
	kind string
	keys []string
}{
	{"command", []string{"constraints"}},
	{"value-object", []string{"invariants", "constraints"}},
	{"entity", []string{"invariants", "constraints"}},
	{"domain-service", []string{"rules"}},
	{"process-manager", []string{"invariants", "constraints"}},
}

// annotatedKinds are the kinds an annotation of the namespace is read on; empty is every kind, false is none.
func annotatedKinds(name string) ([]string, bool) {
	switch name {
	case "lang", "mapping":
		return nil, true
	case "lifecycle":
		return []string{"command", "event"}, true
	case "allowed-while-broken":
		return []string{"command"}, true
	case "facets":
		return []string{"query"}, true
	case "search-fields", "geo-point", "search-prefix", "search-typos", "search-second-spelling", "search-synonyms", "search-stemming", "search-prefixes":
		return []string{"read-model"}, true
	}
	return nil, false
}

// Options are what the generator config adds to the documents.
type Options struct {
	// Lang is `options.rules.lang` (0002), nil when not given.
	Lang any
	// Reactions is `options.reactions` (0005): the mapping of a policy by its name.
	Reactions *pure.Object
}

type reader struct{ projectFeel bool }

// declared tells a document that is FEEL as a whole, by the config of the project or by its annotation.
func (r reader) declared(document *pure.Object) bool {
	lang, ok := annotation(document, LangAnnotation)
	return r.projectFeel || ok && lang == "feel"
}

func (r reader) rules(document *pure.Object, key, field string) []NamedRule {
	declared := r.declared(document)
	var out []NamedRule
	for _, raw := range List(document.At(key)) {
		item := Record(raw)
		rule := StringOr(item.At(field), "")
		out = append(out, NamedRule{Name: StringOr(item.At("name"), ""), Rule: withoutPrefix(rule), Feel: declared || hasPrefix(rule)})
	}
	return out
}

// isCompiled is for process managers and boundaries, compiled as a whole: half a rule set is none, so a mix is an error.
func (r reader) isCompiled(document *pure.Object, places [][2]string, findings *Findings) bool {
	if r.declared(document) {
		return true
	}
	marked, unmarked := false, false
	for _, place := range places {
		for _, raw := range List(document.At(place[0])) {
			if hasPrefix(StringOr(Record(raw).At(place[1]), "")) {
				marked = true
			} else {
				unmarked = true
			}
		}
	}
	if !marked {
		return false
	}
	if unmarked {
		findings.Errors = append(findings.Errors, fmt.Sprintf(`0002 E6: %s: some rules have the prefix "feel: " and some have not`, title(document)))
	}
	return true
}

// title is `<kind> "<name>"`, as findings name a document.
func title(document *pure.Object) string {
	return fmt.Sprintf(`%s "%s"`, StringOr(document.At("kind"), ""), jsString(document.Get("name")))
}

type kinds map[string][]*pure.Object

// byKind groups the documents by kind and judges what can be said of each alone.
func byKind(documents []*pure.Object, r reader, findings *Findings) kinds {
	out := kinds{}
	seen := map[string]bool{}
	for _, document := range documents {
		kind := StringOr(document.At("kind"), "")
		scope := Record(document.At("scope"))
		at := title(document)
		identity := JSONText([]any{kind, scope.At("boundedContext"), scope.At("aggregate"), document.At("name")})
		// Two domains have an error of their own.
		if seen[identity] && kind != "" && kind != "domain" {
			findings.Errors = append(findings.Errors, fmt.Sprintf("core: %s: the model has this document twice", at))
			continue
		}
		seen[identity] = true
		if lang, ok := annotation(document, LangAnnotation); ok && lang != "feel" {
			findings.Errors = append(findings.Errors, fmt.Sprintf(`0002 E5: %s: "%s" is not a known language, only "feel" is`, at, lang))
		}
		for _, name := range annotations(document).Keys() {
			short, ok := strings.CutPrefix(name, namespace)
			if !ok {
				continue
			}
			on, known := annotatedKinds(short)
			if !known || len(on) > 0 && !contains(on, kind) {
				findings.Warnings = append(findings.Warnings, fmt.Sprintf(`0002 W3: %s: the annotation "%s" means nothing here`, at, name))
			}
		}
		if !contains(compiled, kind) {
			if strings.Contains(StringOr(document.At("apiVersion"), ""), "/state-machine/") {
				findings.Errors = append(findings.Errors, fmt.Sprintf("0001 E10: %s: the kind is not state-machine", at))
			} else if !contains(descriptive, kind) {
				findings.Warnings = append(findings.Warnings, fmt.Sprintf("0002 W2: %s: the kind is not known, the document is not compiled", at))
			}
		}
		for _, entry := range notCompiled {
			if entry.kind != kind {
				continue
			}
			for _, key := range entry.keys {
				for _, rule := range r.rules(document, key, "rule") {
					if rule.Feel {
						findings.Warnings = append(findings.Warnings, fmt.Sprintf(`0002 W2: %s: %s "%s" is FEEL and is not compiled`, at, key, rule.Name))
					}
				}
			}
		}
		out[kind] = append(out[kind], document)
	}
	return out
}

func singleDomain(documents []*pure.Object) (string, error) {
	switch len(documents) {
	case 0:
		return "", NoDomainError{}
	case 1:
		return jsString(documents[0].Get("name")), nil
	}
	names := make([]string, len(documents))
	for i, d := range documents {
		names[i] = jsString(d.Get("name"))
	}
	return "", &SeveralDomainsError{Names: names}
}

type at struct{ c, a int }

// units are the aggregates by `context/aggregate`, with the free units of the contexts (0007 section 8).
type units struct {
	domain   string
	contexts []BoundedContext
	byName   map[string]int
	index    []struct {
		key string
		at  at
	}
}

func (u *units) declare(name string) {
	fresh := BoundedContext{Name: name, Domain: u.domain}
	if i, ok := u.byName[name]; ok {
		u.contexts[i] = fresh
		return
	}
	u.byName[name] = len(u.contexts)
	u.contexts = append(u.contexts, fresh)
}

func (u *units) context(name string) int {
	if i, ok := u.byName[name]; ok {
		return i
	}
	u.byName[name] = len(u.contexts)
	u.contexts = append(u.contexts, BoundedContext{Name: name, Domain: u.domain})
	return len(u.contexts) - 1
}

func (u *units) find(context, name string) (at, bool) {
	key := context + "/" + name
	for _, entry := range u.index {
		if entry.key == key {
			return entry.at, true
		}
	}
	return at{}, false
}

func (u *units) at(p at) *Aggregate { return &u.contexts[p.c].Aggregates[p.a] }

func (u *units) all() []*Aggregate {
	out := make([]*Aggregate, len(u.index))
	for i, entry := range u.index {
		out[i] = u.at(entry.at)
	}
	return out
}

func (u *units) add(context string, aggregate Aggregate) at {
	c := u.context(context)
	key := context + "/" + aggregate.Name
	u.contexts[c].Aggregates = append(u.contexts[c].Aggregates, aggregate)
	p := at{c, len(u.contexts[c].Aggregates) - 1}
	u.index = append(u.index, struct {
		key string
		at  at
	}{key, p})
	return p
}

// free is the unit of the free-standing events and bound commands of a context.
func (u *units) free(context, where string, findings *Findings) (at, bool) {
	for _, a := range u.all() {
		if !a.Free && a.Name == context {
			findings.Errors = append(findings.Errors, fmt.Sprintf(
				`0007 E10: %s: the context "%s" has the name of an aggregate of "%s", so the streams would meet`, where, context, a.BoundedContext))
			return at{}, false
		}
	}
	if found, ok := u.find(context, context); ok {
		return found, true
	}
	return u.add(context, Aggregate{Name: context, Domain: u.domain, BoundedContext: context, IdentityField: "id", State: Schema{Raw: pure.NewObject()}, Free: true}), true
}

// of is where an event or a command belongs.
func (u *units) of(document *pure.Object, command bool, findings *Findings) (at, bool) {
	scope := Record(document.At("scope"))
	context, where := scopeContext(document), title(document)
	name, ok := StringOrNone(scope.At("aggregate"))
	if !ok {
		if !command || scope.At("dynamicConsistencyBoundary") != nil {
			return u.free(context, where, findings)
		}
		findings.Errors = append(findings.Errors, fmt.Sprintf("0007 E7: %s: the scope names neither an aggregate nor a boundary", where))
		return at{}, false
	}
	found, ok := u.find(context, name)
	if !ok || u.at(found).Free {
		findings.Errors = append(findings.Errors, fmt.Sprintf(`core: %s: the aggregate "%s" does not exist in "%s"`, where, name, context))
		return at{}, false
	}
	return found, true
}

// CreateModel resolves raw documents into a model: it groups them by kind, builds the typed nodes and wires every
// reference. A wrong reference is a finding and the rest is resolved, so one error hides no other.
func CreateModel(documents []*pure.Object, options Options) (*Model, error) {
	var findings Findings
	lang := options.Lang
	r := reader{projectFeel: lang == "feel"}
	if lang != nil && !r.projectFeel {
		findings.Errors = append(findings.Errors, fmt.Sprintf(`0002 E5: options.rules.lang: "%s" is not a known language, only "feel" is`, jsString(lang, true)))
	}
	byKinds := byKind(documents, r, &findings)
	kind := func(name string) []*pure.Object { return byKinds[name] }
	domain, err := singleDomain(kind("domain"))
	if err != nil {
		return nil, err
	}

	u := &units{domain: domain, byName: map[string]int{}}
	for _, document := range kind("bounded-context") {
		u.declare(jsString(document.Get("name")))
	}

	rejected := rejectedBy(kind("feature"))
	for _, document := range kind("aggregate") {
		contextName := scopeContext(document)
		identity := StringOr(Record(document.At("identifiedBy")).At("field"), "id")
		name := jsString(document.Get("name"))
		for _, namesake := range u.all() {
			if namesake.Name == name {
				findings.Errors = append(findings.Errors, fmt.Sprintf(
					`core: aggregate "%s": the contexts "%s" and "%s" both have it, and event types and subjects name no context, so the streams would meet`,
					name, namesake.BoundedContext, contextName))
				break
			}
		}
		// One in prose that a scenario proves is enforced elsewhere, such as by the state machine.
		var invariants []NamedRule
		for _, rule := range r.rules(document, "invariants", "rule") {
			if rule.Feel || !rejected[[2]string{name, rule.Name}] {
				invariants = append(invariants, rule)
			}
		}
		u.add(contextName, Aggregate{
			Name: name, Domain: domain, BoundedContext: contextName, IdentityField: identity,
			State: SchemaFromRaw(Record(document.At("state"))).withIdentity(identity), Invariants: invariants,
		})
	}

	// Commands first: they tell which events are create or delete.
	rawCommands := kind("command")
	published, err := publishers(rawCommands)
	if err != nil {
		return nil, err
	}
	for _, document := range kind("event") {
		p, ok := u.of(document, false, &findings)
		if !ok {
			continue
		}
		unit := u.at(p)
		name := jsString(document.Get("name"))
		by := published[unit.BoundedContext+"/"+unit.Name+"/"+name]
		var lifecycle Lifecycle
		if annotated, ok := annotation(document, LifecycleAnnotation); ok {
			if lifecycle, err = LifecycleFromName(name, &annotated); err != nil {
				return nil, err
			}
		} else if unit.Free {
			lifecycle = Create
		} else {
			lifecycle = Mutate
			if len(by) > 0 {
				lifecycle = by[0].lifecycle
			}
			for _, other := range by {
				if other.lifecycle != lifecycle {
					findings.Errors = append(findings.Errors, fmt.Sprintf(
						`core: event "%s": "%s" publishes it as %s, "%s" as %s; the annotation "%s" on the event decides`,
						name, by[0].command, lifecycle, other.command, other.lifecycle, LifecycleAnnotation))
					break
				}
			}
		}
		data := SchemaFromRaw(Record(document.At("data")))
		if !unit.Free {
			data = data.withIdentity(unit.IdentityField)
		}
		ty, ok := annotation(document, typeAnnotation)
		if !ok {
			ty = domain + "." + unit.Name + "." + name
		}
		unit.Events = append(unit.Events, Event{
			Name: name, Domain: domain, BoundedContext: unit.BoundedContext, Aggregate: unit.Name, Data: data, Lifecycle: lifecycle, Type: ty,
		})
	}
	eventTypes(u, &findings)

	for _, document := range rawCommands {
		p, ok := u.of(document, true, &findings)
		if !ok {
			continue
		}
		c, err := command(document, u.at(p), domain, &findings)
		if err != nil {
			return nil, err
		}
		for _, a := range u.all() {
			if a.BoundedContext == c.BoundedContext && a.Command(c.Name) != nil {
				findings.Errors = append(findings.Errors, fmt.Sprintf(`core: command "%s": "%s" has a second command of this name`, c.Name, c.BoundedContext))
				break
			}
		}
		unit := u.at(p)
		unit.Commands = append(unit.Commands, c)
	}

	for _, document := range kind("state-machine") {
		attachStateMachine(document, u, &findings)
	}

	free := map[string]bool{}
	for _, c := range u.contexts {
		for _, a := range c.Aggregates {
			if a.Free {
				free[c.Name] = true
			}
		}
	}

	for _, document := range kind("read-model") {
		contextName := scopeContext(document)
		name := jsString(document.Get("name"))
		for i := range u.contexts {
			if u.contexts[i].Name != contextName && u.contexts[i].ReadModel(name) != nil {
				findings.Errors = append(findings.Errors, fmt.Sprintf(`core: read model "%s": the contexts "%s" and "%s" both have it`, name, u.contexts[i].Name, contextName))
				break
			}
		}
		var projections []Projection
		for _, raw := range List(document.At("projections")) {
			item := Record(raw)
			producer := StringOr(item.At("boundedContext"), contextName)
			rule, hasRule := StringOrNone(item.At("rule"))
			projections = append(projections, Projection{
				Aggregate: StringOr(item.At("aggregate"), producer), BoundedContext: producer, Event: StringOr(item.At("event"), ""), Rule: rule, HasRule: hasRule,
			})
		}
		paradigm, _ := StringOrNone(document.At("paradigm"))
		c := u.context(contextName)
		u.contexts[c].ReadModels = append(u.contexts[c].ReadModels, ReadModel{
			Name: name, Domain: domain, BoundedContext: contextName, Paradigm: paradigm,
			Columns: SchemaFromRaw(Record(document.At("schema"))), Projections: projections, Annotations: annotations(document),
		})
	}

	for _, document := range kind("query") {
		contextName := scopeContext(document)
		result := Record(document.At("result"))
		paradigm, _ := StringOrNone(document.At("paradigm"))
		c := u.context(contextName)
		u.contexts[c].Queries = append(u.contexts[c].Queries, Query{
			Name: jsString(document.Get("name")), Domain: domain, BoundedContext: contextName, ReadModel: StringOr(document.At("readModel"), ""),
			Parameters: SchemaFromRaw(Record(document.At("parameters"))), Annotations: annotations(document), Paradigm: paradigm,
			Constraints: r.rules(document, "constraints", "rule"), IsList: result.At("type") == "array", Result: result, Feel: r.declared(document),
		})
	}

	rf := refs{free: free}
	misplacedMappings(byKinds, documents, options, &findings)
	for _, document := range kind("feature") {
		if !Record(document.At("scope")).Has("aggregate") {
			findings.Warnings = append(findings.Warnings, fmt.Sprintf("core: %s: only a feature of an aggregate becomes a test, the document is not compiled", title(document)))
		}
	}
	boundaryDocuments := kind("dynamic-consistency-boundary")
	for i, document := range boundaryDocuments {
		name, context := jsString(document.Get("name")), scopeContext(document)
		for _, other := range boundaryDocuments[:i] {
			if jsString(other.Get("name")) == name && scopeContext(other) != context {
				findings.Errors = append(findings.Errors, fmt.Sprintf(`core: boundary "%s": the contexts "%s" and "%s" both have it`, name, scopeContext(other), context))
				break
			}
		}
	}

	model := &Model{Domain: domain, Features: parseFeatures(kind("feature"), domain)}
	for _, d := range kind("policy") {
		model.Policies = append(model.Policies, policy(d, domain, r, rf, options))
	}
	for _, d := range boundaryDocuments {
		model.Boundaries = append(model.Boundaries, boundary(d, r, rf, &findings))
	}
	for _, d := range kind("process-manager") {
		model.ProcessManagers = append(model.ProcessManagers, processManager(d, r, rf, &findings))
	}
	for _, d := range kind("external-system") {
		model.ExternalSystems = append(model.ExternalSystems, externalSystem(d))
	}
	for _, d := range kind("event-handler") {
		model.EventHandlers = append(model.EventHandlers, eventHandler(d, r, rf))
	}
	model.BoundedContexts = u.contexts
	model.Findings = findings
	return model, nil
}

type publisher struct {
	command   string
	lifecycle Lifecycle
}

// publishers are the commands that publish an event, by `context/aggregate/event`, with the lifecycle each gives it.
func publishers(commands []*pure.Object) (map[string][]publisher, error) {
	out := map[string][]publisher{}
	for _, document := range commands {
		lifecycle, err := commandLifecycle(document)
		if err != nil {
			return nil, err
		}
		names := texts(document.At("publishes"))
		for i, name := range names {
			// Of several events the first creates and the last deletes; the others change what is there.
			own := lifecycle
			if lifecycle == Create && i > 0 || lifecycle == Delete && i+1 < len(names) {
				own = Mutate
			}
			key := scopeContext(document) + "/" + scopeAggregate(document) + "/" + name
			out[key] = append(out[key], publisher{jsString(document.Get("name")), own})
		}
	}
	return out, nil
}

// eventTypes: two events of one type would be one in the store.
func eventTypes(u *units, findings *Findings) {
	var typed []*Event
	for _, a := range u.all() {
	next:
		for i := range a.Events {
			event := &a.Events[i]
			for _, other := range typed {
				if other.Type != event.Type {
					continue
				}
				// The same event of an aggregate that stands in two contexts has the error of the aggregate.
				if other.Aggregate != event.Aggregate || other.Name != event.Name {
					findings.Errors = append(findings.Errors, fmt.Sprintf(`core: event "%s": "%s" has the type "%s" too`, event.Name, other.Name, event.Type))
				}
				continue next
			}
			typed = append(typed, event)
		}
	}
}

func command(document *pure.Object, unit *Aggregate, domain string, findings *Findings) (Command, error) {
	name := jsString(document.Get("name"))
	publishes := texts(document.At("publishes"))
	for _, event := range publishes {
		if unit.Event(event) != nil {
			continue
		}
		if unit.Free {
			findings.Errors = append(findings.Errors, fmt.Sprintf(`0007 E7: command "%s": "%s" is not a free-standing event of "%s"`, name, event, unit.Name))
		} else {
			findings.Errors = append(findings.Errors, fmt.Sprintf(`core: command "%s": "%s" is not an event of the aggregate "%s"`, name, event, unit.Name))
		}
	}
	if len(publishes) == 0 {
		findings.Errors = append(findings.Errors, fmt.Sprintf(`core: command "%s": it publishes no event, so it would do nothing`, name))
	}
	lifecycle := Create
	if !unit.Free {
		var err error
		if lifecycle, err = commandLifecycle(document); err != nil {
			return Command{}, err
		}
	}
	data := SchemaFromRaw(Record(document.At("data")))
	if lifecycle != Create && !data.Has(unit.IdentityField) {
		findings.Errors = append(findings.Errors, fmt.Sprintf(`core: command "%s": its lifecycle is %s and it has no "%s", so it names no %s`,
			name, lifecycle, unit.IdentityField, unit.Name))
	}
	c := Command{Name: name, Domain: domain, BoundedContext: unit.BoundedContext, Aggregate: unit.Name, Data: data, Publishes: publishes, Lifecycle: lifecycle}
	if unit.Free {
		c.Boundary, _ = StringOrNone(Record(document.At("scope")).At("dynamicConsistencyBoundary"))
	}
	if allowed, ok := annotation(document, allowedAnnotation); ok {
		for _, n := range strings.Split(allowed, ",") {
			c.AllowedWhileBroken = append(c.AllowedWhileBroken, strings.TrimSpace(n))
		}
	}
	return c, nil
}

// misplacedMappings: a mapping belongs to a policy of the model (0005).
func misplacedMappings(byKinds kinds, documents []*pure.Object, options Options, findings *Findings) {
	for _, name := range options.Reactions.Keys() {
		known := false
		for _, d := range byKinds["policy"] {
			known = known || jsString(d.Get("name")) == name
		}
		if !known {
			findings.Errors = append(findings.Errors, fmt.Sprintf(`0005 E7: options.reactions: "%s" is not a policy of the model`, name))
		} else if _, isText := options.Reactions.At(name).(string); !isText {
			findings.Errors = append(findings.Errors, fmt.Sprintf(`0005 E4: policy "%s": the mapping in options.reactions is not a text`, name))
		}
	}
	for _, document := range documents {
		if document.At("kind") == "policy" {
			continue
		}
		if _, ok := annotation(document, mappingAnnotation); ok {
			findings.Errors = append(findings.Errors, fmt.Sprintf("0005 E6: %s: a mapping belongs to a policy only", title(document)))
		}
	}
}

var machineKeys = []string{"apiVersion", "kind", "name", "description", "metadata", "scope", "initial", "states", "transitions", "admits", "neutral"}

// attachStateMachine resolves a state-machine document (0001); what it cannot attach is an error, never a skipped document.
func attachStateMachine(document *pure.Object, u *units, findings *Findings) {
	name := StringOr(document.At("name"), "")
	context, aggregate := scopeContext(document), scopeAggregate(document)
	fail := func(code, message string) {
		findings.Errors = append(findings.Errors, fmt.Sprintf(`0001 %s: state machine "%s": %s`, code, name, message))
	}
	unknown := func(place string, raw *pure.Object, keys []string) {
		for _, key := range raw.Keys() {
			if !contains(keys, key) {
				fail("E10", fmt.Sprintf(`%s has the unknown key "%s"`, place, key))
			}
		}
	}
	unknown("the document", document, machineKeys)
	unknown("scope", Record(document.At("scope")), []string{"domain", "boundedContext", "aggregate"})
	for _, part := range []struct {
		name string
		keys []string
	}{
		{"states", []string{"name", "final", "description"}},
		{"transitions", []string{"on", "to", "description"}},
		{"admits", []string{"command", "from", "when", "description"}},
	} {
		for i, raw := range List(document.At(part.name)) {
			unknown(fmt.Sprintf("%s[%d]", part.name, i), Record(raw), part.keys)
		}
	}
	for i, raw := range List(document.At("admits")) {
		admit := Record(raw)
		if len(List(admit.At("from"))) == 0 {
			fail("E7", fmt.Sprintf(`admits[%d] "%s" has no "from"`, i, jsString(admit.Get("command"))))
		}
	}
	p, ok := u.find(context, aggregate)
	if !ok || u.at(p).Free {
		fail("E1", fmt.Sprintf(`the aggregate "%s" does not exist in the context "%s"`, aggregate, context))
		return
	}
	target := u.at(p)
	if target.StateMachine != nil {
		fail("E9", fmt.Sprintf(`the aggregate "%s" has the state machine "%s" already`, aggregate, target.StateMachine.Name))
		return
	}
	machine := stateMachine(document)
	target.StateMachine = &machine
}

// refs lead a reference without an aggregate to the free unit of its context, if it has one.
type refs struct{ free map[string]bool }

func (r refs) unit(raw *pure.Object, context string) string {
	fallback := ""
	if r.free[context] {
		fallback = context
	}
	return StringOr(raw.At("aggregate"), fallback)
}

func (r refs) event(raw *pure.Object) EventRef {
	context := StringOr(raw.At("boundedContext"), "default")
	return EventRef{BoundedContext: context, Aggregate: r.unit(raw, context), Event: StringOr(raw.At("event"), "")}
}

func (r refs) command(raw *pure.Object) CommandRef {
	context := StringOr(raw.At("boundedContext"), "default")
	boundary, _ := StringOrNone(raw.At("dynamicConsistencyBoundary"))
	return CommandRef{BoundedContext: context, Aggregate: r.unit(raw, context), Command: StringOr(raw.At("command"), ""), Boundary: boundary}
}

func (r refs) events(raw any) []EventRef {
	var out []EventRef
	for _, e := range List(raw) {
		out = append(out, r.event(Record(e)))
	}
	return out
}

func (r refs) commands(raw any) []CommandRef {
	var out []CommandRef
	for _, c := range List(raw) {
		out = append(out, r.command(Record(c)))
	}
	return out
}

func policy(document *pure.Object, domain string, r reader, rf refs, options Options) Policy {
	name := jsString(document.Get("name"))
	mapping, ok := options.Reactions.At(name).(string)
	if !ok {
		mapping, _ = annotation(document, mappingAnnotation)
	}
	return Policy{
		Name: name, Domain: domain, Handles: rf.events(document.At("handles")), Emits: rf.commands(document.At("emits")),
		Mapping: mapping, Constraints: r.rules(document, "constraints", "rule"),
	}
}

func stateMachine(document *pure.Object) StateMachine {
	m := StateMachine{
		Name: StringOr(document.At("name"), ""), BoundedContext: scopeContext(document), Aggregate: scopeAggregate(document),
		Initial: StringOr(document.At("initial"), ""), Neutral: texts(document.At("neutral")),
	}
	for _, raw := range List(document.At("states")) {
		item := Record(raw)
		m.States = append(m.States, State{Name: StringOr(item.At("name"), ""), Final: item.At("final") == true})
	}
	for _, raw := range List(document.At("transitions")) {
		item := Record(raw)
		m.Transitions = append(m.Transitions, Transition{Event: StringOr(item.At("on"), ""), To: StringOr(item.At("to"), "")})
	}
	for _, raw := range List(document.At("admits")) {
		item := Record(raw)
		admit := Admit{Command: StringOr(item.At("command"), ""), From: texts(item.At("from"))}
		if when, ok := StringOrNone(item.At("when")); ok {
			admit.When, admit.HasWhen = withoutPrefix(when), true
		}
		m.Admits = append(m.Admits, admit)
	}
	return m
}

// rejection is the invariant a rejection names (ESDM 0.15), or the reason of an older model.
func rejection(then *pure.Object) (string, bool) {
	if !then.Has("rejection") {
		return "", false
	}
	raw := Record(then.At("rejection"))
	named := raw.At("invariant")
	if named == nil {
		named = raw.At("reason")
	}
	return StringOr(named, "rejected"), true
}

// rejectedBy are the invariants that rejections name, each with its aggregate.
func rejectedBy(features []*pure.Object) map[[2]string]bool {
	out := map[[2]string]bool{}
	for _, document := range features {
		aggregate := StringOr(Record(document.At("scope")).At("aggregate"), "")
		for _, raw := range List(document.At("scenarios")) {
			if name, ok := rejection(Record(Record(raw).At("then"))); ok {
				out[[2]string{aggregate, name}] = true
			}
		}
	}
	return out
}

func parseFeatures(documents []*pure.Object, domain string) []Feature {
	var features []Feature
	for _, document := range documents {
		scope := Record(document.At("scope"))
		// Only the aggregate variant is supported.
		if !scope.Has("aggregate") {
			continue
		}
		feature := Feature{
			Name: jsString(document.Get("name")), Domain: domain, BoundedContext: StringOr(scope.At("boundedContext"), "default"),
			Aggregate: jsString(scope.Get("aggregate")),
		}
		for _, raw := range List(document.At("scenarios")) {
			scenario := Record(raw)
			when, then := Record(scenario.At("when")), Record(scenario.At("then"))
			reason, rejected := rejection(then)
			feature.Scenarios = append(feature.Scenarios, Scenario{
				Name: StringOr(scenario.At("name"), ""), Given: parseExamples(scenario.At("given")), CommandName: StringOr(when.At("command"), ""),
				CommandData: Record(when.At("data")), ThenEvents: parseExamples(then.At("events")), RejectionReason: reason, IsRejection: rejected,
			})
		}
		features = append(features, feature)
	}
	return features
}

func parseExamples(raw any) []EventExample {
	var out []EventExample
	for _, entry := range List(raw) {
		example := Record(entry)
		out = append(out, EventExample{Event: StringOr(example.At("event"), ""), Data: Record(example.At("data"))})
	}
	return out
}

func commandLifecycle(document *pure.Object) (Lifecycle, error) {
	name := jsString(document.Get("name"))
	if annotated, ok := annotation(document, LifecycleAnnotation); ok {
		return LifecycleFromName(name, &annotated)
	}
	return LifecycleFromName(name, nil)
}

func scopeContext(document *pure.Object) string {
	return StringOr(Record(document.At("scope")).At("boundedContext"), "default")
}

func scopeAggregate(document *pure.Object) string {
	return StringOr(Record(document.At("scope")).At("aggregate"), "")
}

func annotation(document *pure.Object, key string) (string, bool) {
	return StringOrNone(annotations(document).At(key))
}

func annotations(document *pure.Object) *pure.Object {
	return Record(Record(document.At("metadata")).At("annotations"))
}

// hasPrefix tells one rule of a document not declared FEEL that has the prefix `feel: ` (0002).
func hasPrefix(rule string) bool {
	rest, ok := strings.CutPrefix(strings.TrimLeftFunc(rule, unicode.IsSpace), "feel:")
	if !ok || rest == "" {
		return false
	}
	return unicode.IsSpace([]rune(rest)[0])
}

// withoutPrefix is a rule text without its `feel: ` prefix.
func withoutPrefix(rule string) string {
	if hasPrefix(rule) {
		rest := strings.TrimLeftFunc(rule, unicode.IsSpace)
		for strings.HasPrefix(rest, "feel:") {
			rest = rest[len("feel:"):]
		}
		return strings.TrimSpace(rest)
	}
	return strings.TrimSpace(rule)
}

func boundary(document *pure.Object, r reader, rf refs, findings *Findings) Boundary {
	b := Boundary{
		Name: jsString(document.Get("name")), BoundedContext: scopeContext(document),
		Feel:       r.isCompiled(document, [][2]string{{"consults", "criteria"}, {"invariants", "rule"}}, findings),
		Invariants: r.rules(document, "invariants", "rule"),
	}
	for _, raw := range List(document.At("identifiedBy")) {
		k := Record(raw)
		key := BoundaryKey{Name: StringOr(k.At("name"), ""), Source: StringOr(k.At("source"), "")}
		key.Field, key.HasField = StringOrNone(k.At("field"))
		key.Value = k.At("value")
		key.HasValue = key.Value != nil
		key.Generator, key.HasGenerator = StringOrNone(k.At("generator"))
		b.Keys = append(b.Keys, key)
	}
	for _, raw := range List(document.At("consults")) {
		c := Record(raw)
		b.Consults = append(b.Consults, Consult{Event: rf.event(c), Criteria: withoutPrefix(StringOr(c.At("criteria"), ""))})
	}
	return b
}

func processManager(document *pure.Object, r reader, rf refs, findings *Findings) ProcessManager {
	correlation, idempotency := Record(document.At("correlatedBy")), Record(document.At("idempotency"))
	pm := ProcessManager{
		Name:              jsString(document.Get("name")),
		Feel:              r.isCompiled(document, [][2]string{{"reactions", "rule"}, {"endsWhen", "condition"}}, findings),
		DeliveryGuarantee: StringOr(document.At("deliveryGuarantee"), "at-least-once"),
		IdempotencyOwner:  StringOr(idempotency.At("owner"), "self"),
		CorrelationField:  StringOr(correlation.At("field"), "id"),
		CorrelationSource: StringOr(correlation.At("source"), "event-field"),
		State:             SchemaFromRaw(Record(document.At("state"))),
		StartsWhen:        rf.events(document.At("startsWhen")),
		EndsWhen:          r.rules(document, "endsWhen", "condition"),
	}
	for _, raw := range List(document.At("timers")) {
		t := Record(raw)
		after := Record(t.At("after"))
		timer := Timer{Name: StringOr(t.At("name"), "")}
		if value, ok := WholeNumber(after.At("value")); ok {
			timer.After, timer.AfterUnit, timer.HasAfter = value, StringOr(after.At("unit"), "seconds"), true
		}
		timer.At, timer.HasAt = StringOrNone(t.At("at"))
		pm.Timers = append(pm.Timers, timer)
	}
	for _, raw := range List(document.At("reactions")) {
		item := Record(raw)
		when := Record(item.At("when"))
		reaction := Reaction{
			Rule: withoutPrefix(StringOr(item.At("rule"), "")), SetTimers: texts(item.At("setTimers")),
			CancelTimers: texts(item.At("cancelTimers")), Emits: rf.commands(item.At("emits")),
		}
		if timer, ok := StringOrNone(when.At("timer")); ok {
			reaction.When = Trigger{Timer: timer}
		} else {
			reaction.When = Trigger{Event: rf.event(when)}
		}
		pm.Reactions = append(pm.Reactions, reaction)
	}
	return pm
}

func externalSystem(document *pure.Object) ExternalSystem {
	category, _ := StringOrNone(document.At("category"))
	return ExternalSystem{
		Name: jsString(document.Get("name")), Direction: StringOr(document.At("direction"), "outbound"),
		Category: category, Capabilities: texts(document.At("capabilities")),
	}
}

func eventHandler(document *pure.Object, r reader, rf refs) EventHandler {
	h := EventHandler{
		Name: jsString(document.Get("name")), DeliveryGuarantee: StringOr(document.At("deliveryGuarantee"), ""),
		Constraints: r.rules(document, "constraints", "rule"), Handles: rf.events(document.At("handles")),
	}
	for _, raw := range List(document.At("sideEffects")) {
		s := Record(raw)
		effect := SideEffect{Kind: StringOr(s.At("type"), "")}
		effect.ExternalSystem, _ = StringOrNone(s.At("externalSystem"))
		effect.Rule, _ = StringOrNone(s.At("rule"))
		h.SideEffects = append(h.SideEffects, effect)
	}
	return h
}
