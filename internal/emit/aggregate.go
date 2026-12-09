package emit

import (
	"fmt"
	"strings"

	"github.com/r-sw-eet/esdm-2-golang/internal/model"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// stateFields are the state's own fields: without the identity, and without `status` where a state machine keeps it.
func stateFields(a *model.Aggregate) []*model.Field {
	var out []*model.Field
	for _, f := range a.NonIdentityState() {
		if a.StateMachine != nil && f.Name == "status" {
			continue
		}
		out = append(out, f)
	}
	return out
}

func stateField(a *model.Aggregate, name string) *model.Field {
	for _, f := range stateFields(a) {
		if f.Name == name {
			return f
		}
	}
	return nil
}

// isOptionalInput is a command field that may be left out and has no default.
func isOptionalInput(f *model.Field) bool { return !f.Required && !f.HasDefault }

// inputType is the Go type of a command field: the identity stays the JSON value the caller sent.
func (p *aggregatePlan) inputType(f *model.Field) string {
	switch {
	case f.Name == p.aggregate.IdentityField:
		return "any"
	case isOptionalInput(f):
		return "*" + goType(f)
	}
	return goType(f)
}

// source is the aggregate's file: its events, state and fold, commands, deciders and routes.
func (p *aggregatePlan) source() string {
	c := p.ctx
	var b lines
	p.events_(&b)
	p.state_(&b)
	for _, cp := range p.commands {
		p.command(&b, cp)
	}
	if len(p.commands) > 0 {
		p.handlers(&b)
	}
	if p == c.commandHome {
		c.routes(&b)
	}
	body := strings.TrimRight(b.String(), "\n") + "\n"
	var head lines
	if p == c.aggregates[0] {
		head.add("// Package %s is the bounded context %s: %s.", c.pkg, c.context.Name, c.doc())
	}
	head.add("package %s", c.pkg)
	head.blank()
	var more []string
	if strings.Contains(body, "feel.") {
		more = append(more, c.app.module+"/feel")
	}
	if strings.Contains(body, "dcb.") {
		more = append(more, c.app.module+"/dcb")
	}
	return head.String() + imports(c.app.module, body, more...) + body
}

// contextFieldTypes are the Go types of every event field of the context, in a fixed order.
func (c *contextPlan) contextFieldTypes() []string {
	used := map[string]bool{}
	for _, p := range c.aggregates {
		for _, e := range p.aggregate.Events {
			for i := range e.Data.Fields {
				used[goType(&e.Data.Fields[i])] = true
			}
		}
	}
	var out []string
	for _, t := range []string{"string", "bool", "json.Number", "any"} {
		if used[t] {
			out = append(out, t)
		}
	}
	return out
}

func (p *aggregatePlan) events_(b *lines) {
	c, a := p.ctx, p.aggregate
	b.add("// %s is an event of the aggregate %s.", p.event, a.Name)
	b.add("type %s interface {", p.event)
	b.add("\tesdm.Event")
	b.add("\tis%s()", p.event)
	b.add("}")
	b.blank()
	for _, e := range a.Events {
		name := p.events[e.Name]
		b.add("// %s is %s.", name, e.Type)
		if len(e.Data.Fields) == 0 {
			b.add("type %s struct{}", name)
		} else {
			b.add("type %s struct {", name)
			for i := range e.Data.Fields {
				f := &e.Data.Fields[i]
				b.add("\t%s *%s", exported(f.Name), goType(f))
			}
			b.add("}")
		}
		b.blank()
	}
	for _, e := range a.Events {
		b.add("func (%s) is%s() {}", p.events[e.Name], p.event)
	}
	if len(a.Events) > 0 {
		b.blank()
	}
	if p == c.eventHome {
		b.add("// payload holds the fields that are there, in the order of the model.")
		b.add("func payload(pairs ...any) *esdm.Object {")
		b.add("\to := esdm.NewObject()")
		b.add("\tfor i := 0; i+1 < len(pairs); i += 2 {")
		b.add("\t\tswitch v := pairs[i+1].(type) {")
		for _, t := range c.contextFieldTypes() {
			b.add("\t\tcase *%s:", t)
			b.add("\t\t\tif v != nil {")
			b.add("\t\t\t\to.Set(pairs[i].(string), *v)")
			b.add("\t\t\t}")
		}
		b.add("\t\t}")
		b.add("\t}")
		b.add("\treturn o")
		b.add("}")
		b.blank()
	}
	for _, e := range a.Events {
		name := p.events[e.Name]
		var pairs []string
		for i := range e.Data.Fields {
			f := &e.Data.Fields[i]
			pairs = append(pairs, fmt.Sprintf("%q, e.%s", key(f.Name), exported(f.Name)))
		}
		receiver := "e " + name
		if len(pairs) == 0 {
			receiver = name
		}
		b.add("// Wire is the stored form of the event.")
		b.add("func (%s) Wire() esdm.Written {", receiver)
		b.add("\treturn esdm.Written{Type: %q, Payload: payload(%s)}", e.Type, strings.Join(pairs, ", "))
		b.add("}")
		b.blank()
	}
	if p == c.eventHome {
		b.add("// EventSchemas is the JSON schema of every event type the aggregate emits.")
		b.add("var EventSchemas = map[string]string{")
		for _, other := range c.aggregates {
			for _, e := range other.aggregate.Events {
				b.add("\t%q: %s,", e.Type, rawString(compact(e.Data.Raw)))
			}
		}
		b.add("}")
		b.blank()
		b.add("// stated is an optional field that is there; what does not fit its type is not stated.")
		b.add("func stated[T any](o *esdm.Object, name string) *T {")
		b.add("\tvalue, there := o.Get(name)")
		b.add("\tif typed, ok := value.(T); ok {")
		b.add("\t\treturn &typed")
		b.add("\t}")
		b.add("\t// A field without a type admits null, and a null that is there clears it.")
		b.add("\tif open, ok := any(new(T)).(*any); ok && there && value == nil {")
		b.add("\t\treturn any(open).(*T)")
		b.add("\t}")
		b.add("\treturn nil")
		b.add("}")
		b.blank()
	}
	fields := false
	for _, e := range a.Events {
		fields = fields || len(e.Data.Fields) > 0
	}
	b.add("// %s reads a stored event of the aggregate; an unknown type or a payload that is no object is skipped.", p.decode)
	b.add("func %s(ty string, data any) (%s, bool) {", p.decode, p.event)
	if fields {
		b.add("\to, ok := data.(*esdm.Object)")
		b.add("\tif !ok {")
	} else {
		b.add("\tif _, ok := data.(*esdm.Object); !ok {")
	}
	b.add("\t\treturn nil, false")
	b.add("\t}")
	if len(a.Events) > 0 {
		b.add("\tswitch ty {")
		for _, e := range a.Events {
			var values []string
			for i := range e.Data.Fields {
				f := &e.Data.Fields[i]
				values = append(values, fmt.Sprintf("%s: stated[%s](o, %q)", exported(f.Name), goType(f), key(f.Name)))
			}
			b.add("\tcase %q:", e.Type)
			b.add("\t\treturn %s{%s}, true", p.events[e.Name], strings.Join(values, ", "))
		}
		b.add("\t}")
	}
	b.add("\treturn nil, false")
	b.add("}")
	b.blank()
}

func (p *aggregatePlan) state_(b *lines) {
	a := p.aggregate
	machine := a.StateMachine
	identity := exported(a.IdentityField)
	if machine != nil {
		b.add("// %s is the write model; Status is the 0001 state machine position, \"\" before the first event.", p.state)
	} else {
		b.add("// %s is the write model, folded from the aggregate's events.", p.state)
	}
	b.add("type %s struct {", p.state)
	b.add("\t%s string", identity)
	for _, f := range stateFields(a) {
		b.add("\t%s *%s", exported(f.Name), goType(f))
	}
	if machine != nil {
		b.add("\tStatus string")
	}
	b.add("}")
	b.blank()
	var cases lines
	used := false
	for _, e := range a.Events {
		assigns := p.evolve(&e)
		cases.add("\tcase %s:", p.events[e.Name])
		for _, line := range assigns {
			used = used || strings.Contains(line, "e.")
			cases.add("\t\t%s", line)
		}
	}
	b.add("// Evolve is M3 `evolve`: one event applied to the state.")
	b.add("func (s *%s) Evolve(event %s) {", p.state, p.event)
	if used {
		b.add("\tswitch e := event.(type) {")
	} else {
		b.add("\tswitch event.(type) {")
	}
	b.WriteString(cases.String())
	b.add("\t}")
	b.add("}")
	b.blank()
	b.add("// %s is M3 `fold`: the state of an instance after its events.", p.fold)
	b.add("func %s(id string, events []%s) %s {", p.fold, p.event, p.state)
	b.add("\tstate := %s{%s: id}", p.state, identity)
	b.add("\tfor _, event := range events {")
	b.add("\t\tstate.Evolve(event)")
	b.add("\t}")
	b.add("\treturn state")
	b.add("}")
	b.blank()
	if machine != nil {
		b.add("// Admit is M3 `admit`: the command is allowed in the state the subject is in, else ILLEGAL_TRANSITION.")
		b.add("func (s %s) Admit(command string, from ...string) error {", p.state)
		b.add("\tfor _, allowed := range from {")
		b.add("\t\tif s.Status == allowed {")
		b.add("\t\t\treturn nil")
		b.add("\t\t}")
		b.add("\t}")
		b.add("\treturn esdm.IllegalTransitionOf(command, s.Status)")
	} else {
		b.add("// Admit is M3 `admit`: without a state machine every command is allowed.")
		b.add("func (%s) Admit(string, ...string) error {", p.state)
		b.add("\treturn nil")
	}
	b.add("}")
	b.blank()
	p.keep(b)
	b.add("// %s is M3 `subject`: the subject of one instance; a policy names its lane with it.", p.subject)
	b.add("func %s(id string) string {", p.subject)
	b.add("\treturn %q + id", "/"+a.Name+"/")
	b.add("}")
	b.blank()
}

// evolve is what one event sets on the state, as the family's reducer does.
func (p *aggregatePlan) evolve(e *model.Event) []string {
	a := p.aggregate
	var out []string
	switch e.Lifecycle {
	case model.Create:
		for _, field := range stateFields(a) {
			name := exported(field.Name)
			source := e.Data.Field(field.Name)
			switch {
			case source != nil && goType(source) == goType(field):
				out = append(out, fmt.Sprintf("s.%s = e.%s", name, name))
				if def := firstDefault(source, field); def != nil {
					out = append(out, fmt.Sprintf("if s.%s == nil {", name), fmt.Sprintf("\ts.%s = new(%s)", name, typedLiteral(field, def.Default)), "}")
				}
			case source == nil && field.HasDefault:
				out = append(out, fmt.Sprintf("s.%s = new(%s)", name, typedLiteral(field, field.Default)))
			}
		}
	case model.Mutate:
		for i := range e.Data.Fields {
			source := &e.Data.Fields[i]
			if source.Name == a.IdentityField {
				continue
			}
			if field := stateField(a, source.Name); field != nil && goType(field) == goType(source) {
				name := exported(field.Name)
				out = append(out, fmt.Sprintf("if e.%s != nil {", name), fmt.Sprintf("\ts.%s = e.%s", name, name), "}")
			}
		}
	}
	if machine := a.StateMachine; machine != nil {
		target, ok := machine.TransitionTarget(e.Name)
		if !ok && e.Lifecycle == model.Create {
			target, ok = machine.Initial, true
		}
		if ok {
			out = append(out, fmt.Sprintf("s.Status = %q", target))
		}
	}
	return out
}

func firstDefault(fields ...*model.Field) *model.Field {
	for _, f := range fields {
		if f.HasDefault {
			return f
		}
	}
	return nil
}

func (p *aggregatePlan) command(b *lines, cp *commandPlan) {
	a, command := p.aggregate, cp.command
	b.add("// %s is the command %s.", cp.name, command.Name)
	if len(command.Data.Fields) == 0 {
		b.add("type %s struct{}", cp.name)
	} else {
		b.add("type %s struct {", cp.name)
		for i := range command.Data.Fields {
			f := &command.Data.Fields[i]
			b.add("\t%s %s", exported(f.Name), p.inputType(f))
		}
		b.add("}")
	}
	b.blank()
	var pre lines
	var guard []string
	if command.Lifecycle != model.Create && a.StateMachine != nil {
		var from []string
		for _, state := range a.StateMachine.AdmittedIn(command.Name) {
			from = append(from, fmt.Sprintf("%q", state))
		}
		guard = []string{
			fmt.Sprintf("if err := state.Admit(%q, %s); err != nil {", command.Name, strings.Join(from, ", ")),
			"\treturn nil, err",
			"}",
		}
		guard = append(guard, p.guard(command)...)
	}
	taken := []string{"state", "command", "err", "events"}
	var events []string
	for _, name := range command.Publishes {
		e := a.Event(name)
		if e == nil {
			continue
		}
		var values []string
		for i := range e.Data.Fields {
			f := &e.Data.Fields[i]
			if value, ok := p.eventValue(command, f, &pre, &taken); ok {
				values = append(values, fmt.Sprintf("%s: %s", exported(f.Name), value))
			}
		}
		events = append(events, fmt.Sprintf("%s{%s}", p.events[e.Name], strings.Join(values, ", ")))
	}
	kept := p.kept(command)
	code := strings.Join(guard, "\n") + pre.String() + strings.Join(events, "") + kept
	stateParam, commandParam := "_", "_"
	if strings.Contains(code, "state.") {
		stateParam = "state"
	}
	if strings.Contains(code, "command.") {
		commandParam = "command"
	}
	b.add("// %s is M3 `decide_%s`.", cp.decide, model.Snake(command.Name))
	b.add("func %s(%s %s, %s %s) ([]%s, error) {", cp.decide, stateParam, p.state, commandParam, cp.name, p.event)
	for _, line := range guard {
		b.add("\t%s", line)
	}
	b.WriteString(pre.String())
	if kept == "" {
		b.add("\treturn []%s{%s}, nil", p.event, strings.Join(events, ", "))
	} else {
		b.add("\tevents := []%s{%s}", p.event, strings.Join(events, ", "))
		b.add("\tif err := %s; err != nil {", kept)
		b.add("\t\treturn nil, err")
		b.add("\t}")
		b.add("\treturn events, nil")
	}
	b.add("}")
	b.blank()
}

// eventValue is what gives an event field its value: the command, else the state of a change, else the default of
// the event. A field nothing gives is left out.
func (p *aggregatePlan) eventValue(command *model.Command, f *model.Field, pre *lines, taken *[]string) (string, bool) {
	a := p.aggregate
	ty := goType(f)
	if f.Name == a.IdentityField && !a.Free {
		switch ty {
		case "string":
			return "new(state." + exported(a.IdentityField) + ")", true
		case "any":
			return "new(any(state." + exported(a.IdentityField) + "))", true
		}
		return "", false
	}
	if input := command.Data.Field(f.Name); input != nil {
		name := "command." + exported(input.Name)
		switch {
		case isOptionalInput(input) && goType(input) == ty && f.HasDefault:
			v := local(f.Name, *taken...)
			*taken = append(*taken, v)
			pre.add("\t%s := %s", v, typedLiteral(f, f.Default))
			pre.add("\tif %s != nil {", name)
			pre.add("\t\t%s = *%s", v, name)
			pre.add("\t}")
			return "new(" + v + ")", true
		case isOptionalInput(input) && goType(input) == ty:
			return name, true
		case isOptionalInput(input):
			return "", false
		case goType(input) == ty:
			return "new(" + name + ")", true
		case ty == "any":
			return "new(any(" + name + "))", true
		}
		return "", false
	}
	if value, ok := p.boundaryKeyValue(command, f); ok {
		return value, true
	}
	if command.Lifecycle != model.Create {
		if a.StateMachine != nil && f.Name == "status" && ty == "string" && (a.State.Has("status") || !f.HasDefault) {
			return "new(state.Status)", true
		}
		if source := stateField(a, f.Name); source != nil && goType(source) == ty {
			name := "state." + exported(source.Name)
			if !f.Required && !f.HasDefault {
				return name, true
			}
			v := local(f.Name, *taken...)
			*taken = append(*taken, v)
			if def := typedLiteral(f, jsonDefault(f)); def == "nil" {
				pre.add("\tvar %s any", v)
			} else {
				pre.add("\t%s := %s", v, def)
			}
			pre.add("\tif %s != nil {", name)
			pre.add("\t\t%s = *%s", v, name)
			pre.add("\t}")
			return "new(" + v + ")", true
		}
	}
	if f.HasDefault {
		return "new(" + typedLiteral(f, f.Default) + ")", true
	}
	return "", false
}

// commandSchema is a command's JSON schema as its router checks it: names in their wire form, the identity of any type.
func (p *aggregatePlan) commandSchema(command *model.Command) string {
	properties := pure.NewObject()
	required := []any{}
	for i := range command.Data.Fields {
		f := &command.Data.Fields[i]
		schema := pure.Clone(f.Schema).(*pure.Object)
		if f.Name == p.aggregate.IdentityField {
			schema.Delete("type")
		}
		properties.Set(key(f.Name), schema)
		if f.Required && !f.HasDefault {
			required = append(required, key(f.Name))
		}
	}
	return compact(pure.NewObject("type", "object", "properties", properties, "required", required))
}

func (p *aggregatePlan) handlers(b *lines) {
	c, a := p.ctx, p.aggregate
	identityKey := key(a.IdentityField)
	if p == c.commandHome {
		b.add("func schema(text string) any {")
		b.add("\tparsed, err := esdm.ParseJSON([]byte(text))")
		b.add("\tif err != nil {")
		b.add("\t\tpanic(\"a schema of the model: \" + err.Error())")
		b.add("\t}")
		b.add("\treturn parsed")
		b.add("}")
		b.blank()
	}
	b.add("var (")
	for _, cp := range p.commands {
		b.add("\t%s = schema(%s)", cp.schema, rawString(p.commandSchema(cp.command)))
	}
	b.add(")")
	b.blank()
	if p == c.commandHome {
		b.add("func text(o *esdm.Object, name string) string {")
		b.add("\tvalue, _ := o.At(name).(string)")
		b.add("\treturn value")
		b.add("}")
		b.blank()
	}
	b.add("func %s(id string) any {", p.answered)
	b.add("\treturn esdm.NewObject(%q, id)", identityKey)
	b.add("}")
	b.blank()
	mutates := false
	for _, cp := range p.commands {
		mutates = mutates || cp.command.Lifecycle != model.Create
	}
	if mutates {
		b.add("// %s runs a mutate on the subject of id; an id no subject can hold names none, so no store is asked for it.", p.mutate)
		b.add("func %s(ctx context.Context, store *esdm.Store, id, name, correlationID string, causation *string, decide func(%s, []%s) ([]%s, error)) (any, *esdm.APIError) {",
			p.mutate, p.state, p.event, p.event)
		b.add("\tif id == \"\" {")
		b.add("\t\treturn nil, esdm.IllegalTransitionOf(name, \"\").API()")
		b.add("\t}")
		b.add("\tdecided := func(events []%s) ([]%s, error) { return decide(%s(id, events), events) }", p.event, p.event, p.fold)
		b.add("\tif refused := esdm.Mutate(ctx, store, %s(id), name, correlationID, causation, %s, decided); refused != nil {", p.subject, p.decode)
		b.add("\t\treturn nil, refused")
		b.add("\t}")
		b.add("\treturn %s(id), nil", p.answered)
		b.add("}")
		b.blank()
	}
	for _, cp := range p.commands {
		p.execute(b, cp)
	}
	if p == c.commandHome {
		b.add("type execute func(ctx context.Context, store *esdm.Store, data *esdm.Object, correlationID string, causation *string) (any, *esdm.APIError)")
		b.blank()
		b.add("// accepted routes a command as a caller or a webhook sends it.")
		b.add("func accepted(run execute, message string, schema any, identity string, creates bool) func(context.Context, *esdm.Store, any, string, *string) (any, *esdm.APIError) {")
		b.add("\treturn func(ctx context.Context, store *esdm.Store, data any, correlationID string, causation *string) (any, *esdm.APIError) {")
		b.add("\t\treturn esdm.Routed(ctx, \"commandRouter\", message, correlationID, func(ctx context.Context) (any, *esdm.APIError) {")
		b.add("\t\t\tcommand, refused := esdm.Accept(data, schema, identity, creates)")
		b.add("\t\t\tif refused != nil {")
		b.add("\t\t\t\treturn nil, refused")
		b.add("\t\t\t}")
		b.add("\t\t\treturn run(ctx, store, command, correlationID, causation)")
		b.add("\t\t})")
		b.add("\t}")
		b.add("}")
		b.blank()
		b.add("// reacted routes a command as a policy or a process manager sends it; its causation makes a replay a no-op.")
		b.add("func reacted(run execute, message string, schema any) func(context.Context, *esdm.Store, any, string, *string) (any, *esdm.APIError) {")
		b.add("\treturn func(ctx context.Context, store *esdm.Store, data any, correlationID string, causation *string) (any, *esdm.APIError) {")
		b.add("\t\treturn esdm.Routed(ctx, \"commandRouter\", message, correlationID, func(ctx context.Context) (any, *esdm.APIError) {")
		b.add("\t\t\tcommand, refused := esdm.Decode(data, schema)")
		b.add("\t\t\tif refused != nil {")
		b.add("\t\t\t\treturn nil, refused")
		b.add("\t\t\t}")
		b.add("\t\t\treturn run(ctx, store, command, correlationID, causation)")
		b.add("\t\t})")
		b.add("\t}")
		b.add("}")
		b.blank()
	}
	b.add("// The commands as a caller sends them (M3 `accept_<command>`) and as a reaction sends them (M3 `run_<command>`).")
	b.add("var (")
	for _, cp := range p.commands {
		identity := ""
		if cp.command.Data.Has(a.IdentityField) {
			identity = identityKey
		}
		message := cp.command.Domain + "." + cp.command.Aggregate + "." + cp.command.Name
		b.add("\t%s = accepted(%s, %q, %s, %q, %t)", cp.accept, cp.execute, message, cp.schema, identity, cp.command.Lifecycle == model.Create)
		b.add("\t%s = reacted(%s, %q, %s)", cp.run, cp.execute, message, cp.schema)
	}
	b.add(")")
	b.blank()
}

func (p *aggregatePlan) execute(b *lines, cp *commandPlan) {
	a, command := p.aggregate, cp.command
	taken := []string{"ctx", "store", "data", "correlationID", "causation", "command", "id", "decide", "refused", "safe", "guard"}
	var pre lines
	var values []string
	for i := range command.Data.Fields {
		f := &command.Data.Fields[i]
		k := key(f.Name)
		var value string
		switch ty := goType(f); {
		case f.Name == a.IdentityField:
			value = fmt.Sprintf("data.At(%q)", k)
		case isOptionalInput(f):
			value = fmt.Sprintf("stated[%s](data, %q)", ty, k)
		case ty == "string":
			value = fmt.Sprintf("text(data, %q)", k)
		case ty == "any":
			value = fmt.Sprintf("data.At(%q)", k)
		default:
			value = local(f.Name, taken...)
			taken = append(taken, value)
			pre.add("\t%s, _ := data.At(%q).(%s)", value, k, ty)
		}
		values = append(values, fmt.Sprintf("%s: %s", exported(f.Name), value))
	}
	b.add("func %s(ctx context.Context, store *esdm.Store, data *esdm.Object, correlationID string, causation *string) (any, *esdm.APIError) {", cp.execute)
	b.WriteString(pre.String())
	b.add("\tcommand := %s{%s}", cp.name, strings.Join(values, ", "))
	identity := exported(a.IdentityField)
	if command.Lifecycle == model.Create {
		b.add("\tid := esdm.MintedId(causation)")
		if command.Data.Has(a.IdentityField) {
			b.add("\tif command.%s != nil {", identity)
			b.add("\t\tsafe, refused := esdm.AssertSafeId(command.%s)", identity)
			b.add("\t\tif refused != nil {")
			b.add("\t\t\treturn nil, refused")
			b.add("\t\t}")
			b.add("\t\tid = safe")
			b.add("\t}")
		}
		b.add("\tdecide := func() ([]%s, error) { return %s(%s(id, nil), command) }", p.event, cp.decide, p.fold)
		if c := p.ctx.app; c.isChecked(a, command) {
			b.add("\tguard := dcb.Guarded(store, %q, %s)", command.Name, c.boundaryRules(command))
			b.add("\tif refused := esdm.CreateChecked(ctx, store, %s(id), %q, correlationID, causation, guard, decide); refused != nil {", p.subject, command.Name)
		} else {
			b.add("\tif refused := esdm.Create(ctx, store, %s(id), correlationID, causation, decide); refused != nil {", p.subject)
		}
		b.add("\t\treturn nil, refused")
		b.add("\t}")
		b.add("\treturn %s(id), nil", p.answered)
	} else if c := p.ctx.app; c.isChecked(a, command) {
		id := "nil"
		if command.Data.Has(a.IdentityField) {
			id = "command." + identity
		}
		b.add("\tid := esdm.SubjectId(%s)", id)
		b.add("\tif id == \"\" {")
		b.add("\t\treturn nil, esdm.IllegalTransitionOf(%q, \"\").API()", command.Name)
		b.add("\t}")
		b.add("\tdecide := func(events []%s) ([]%s, error) { return %s(%s(id, events), command) }", p.event, p.event, cp.decide, p.fold)
		b.add("\tguard := dcb.Guarded(store, %q, %s)", command.Name, c.boundaryRules(command))
		b.add("\tif refused := esdm.MutateChecked(ctx, store, %s(id), %q, correlationID, causation, %s, guard, decide); refused != nil {", p.subject, command.Name, p.decode)
		b.add("\t\treturn nil, refused")
		b.add("\t}")
		b.add("\treturn %s(id), nil", p.answered)
	} else {
		id := "nil"
		if command.Data.Has(a.IdentityField) {
			id = "command." + identity
		}
		b.add("\tdecide := func(state %s, _ []%s) ([]%s, error) { return %s(state, command) }", p.state, p.event, p.event, cp.decide)
		b.add("\treturn %s(ctx, store, esdm.SubjectId(%s), %q, correlationID, causation, decide)", p.mutate, id, command.Name)
	}
	b.add("}")
	b.blank()
}

func (c *contextPlan) routes(b *lines) {
	b.add("// Routes are the routes of the context; its queries come with the read side.")
	b.add("func Routes(mux *http.ServeMux, store *esdm.Store) {")
	b.add("\tpost := func(path string, accept func(context.Context, *esdm.Store, any, string, *string) (any, *esdm.APIError)) {")
	b.add("\t\tmux.Handle(\"POST \"+path, esdm.Command(func(r *http.Request, body any) (any, *esdm.APIError) {")
	b.add("\t\t\treturn accept(r.Context(), store, body, esdm.CorrelationId(r), nil)")
	b.add("\t\t}))")
	b.add("\t}")
	for _, p := range c.aggregates {
		for _, cp := range p.commands {
			b.add("\tpost(%q, %s)", "/"+c.context.Name+"/"+cp.command.Name, cp.accept)
		}
	}
	b.add("}")
}
