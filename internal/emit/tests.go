package emit

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/r-sw-eet/esdm-2-golang/internal/model"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// scenarioTest is one Given-When-Then scenario the emitter turns into a test.
type scenarioTest struct {
	scenario *model.Scenario
	command  *commandPlan
	id       string
	// kind is the refusal a rejection expects, field and value the detail of the DomainError that names its cause.
	kind, field, value string
}

// wire is an event of a scenario as it is stored, its fields under their wire keys in the order of the schema.
func (p *aggregatePlan) wire(example model.EventExample) (string, string) {
	e := p.aggregate.Event(example.Event)
	if e == nil {
		return "", ""
	}
	return e.Type, compact(pure.NewObject("type", e.Type, "payload", wirePayload(&e.Data, example.Data)))
}

func wirePayload(schema *model.Schema, data *pure.Object) *pure.Object {
	out := pure.NewObject()
	for _, f := range schema.Fields {
		if value, ok := data.Get(f.Name); ok {
			out.Set(key(f.Name), value)
		}
	}
	return out
}

// scenarioID is the instance a scenario works on: the command's, else the one of the events after it, else before it.
func (p *aggregatePlan) scenarioID(s *model.Scenario) string {
	identity := p.aggregate.IdentityField
	candidates := []*pure.Object{s.CommandData}
	for _, e := range s.ThenEvents {
		candidates = append(candidates, e.Data)
	}
	for _, e := range s.Given {
		candidates = append(candidates, e.Data)
	}
	for _, data := range candidates {
		switch v := data.At(identity).(type) {
		case nil:
		case string:
			return v
		default:
			return compact(v)
		}
	}
	return ""
}

func (p *aggregatePlan) scenarios() []scenarioTest {
	app, a := p.ctx.app, p.aggregate
	var out []scenarioTest
	for _, feature := range app.model.Features {
		if feature.BoundedContext != a.BoundedContext || feature.Aggregate != a.Name {
			continue
		}
		for i := range feature.Scenarios {
			s := &feature.Scenarios[i]
			i := slices.IndexFunc(p.commands, func(cp *commandPlan) bool { return cp.command.Name == s.CommandName })
			if i < 0 {
				continue
			}
			test := scenarioTest{scenario: s, command: p.commands[i], id: p.scenarioID(s)}
			if s.IsRejection {
				test.kind, test.field, test.value = p.refusal(s)
			}
			out = append(out, test)
		}
	}
	return out
}

// partial tells whether a scenario declares only some fields of an event it expects: then only those are compared.
func (p *aggregatePlan) partial(tests []scenarioTest) bool {
	for _, t := range tests {
		for _, then := range t.scenario.ThenEvents {
			e := p.aggregate.Event(then.Event)
			if e == nil {
				continue
			}
			for _, f := range e.Data.Fields {
				if !then.Data.Has(f.Name) {
					return true
				}
			}
		}
	}
	return false
}

// tests is the aggregate's test file: every scenario that tests its decider, and a check that the fold skips a field
// that does not fit.
func (p *aggregatePlan) tests() (string, bool) {
	c, a := p.ctx, p.aggregate
	tests := p.scenarios()
	if len(tests) == 0 {
		return "", false
	}
	given, assertEvent, idName := "given", "assertEvent", "id"
	if len(c.aggregates) > 1 {
		given = c.claim("given" + p.name)
		assertEvent = c.claim("assertEvent" + p.name)
		idName = c.claim("id" + p.name)
	}
	shared := tests[0].id
	for _, t := range tests {
		if t.id != shared {
			shared = ""
		}
	}
	if shared == "" {
		idName = ""
	}
	text := func(json, id string) string {
		quoted := compact(id)
		if idName == "" || id == "" || !strings.Contains(json, quoted) {
			return rawString(json)
		}
		parts := strings.Split(json, quoted)
		expr := rawString(parts[0] + `"`)
		for i, part := range parts[1:] {
			piece := `"` + part
			if i < len(parts)-2 {
				piece += `"`
			}
			expr += " + " + idName + " + " + rawString(piece)
		}
		return expr
	}
	// A given event that several scenarios share is a constant, one of a single scenario a variable of its test.
	uses := map[string]int{}
	var order []string
	for _, t := range tests {
		seen := map[string]bool{}
		for _, g := range t.scenario.Given {
			if _, wire := p.wire(g); wire != "" && !seen[wire] {
				seen[wire] = true
				if uses[wire] == 0 {
					order = append(order, wire)
				}
				uses[wire]++
			}
		}
	}
	short := func(event string) string {
		return local(strings.TrimPrefix(event, a.Name+"-"), "t", "events", "err", "refusal", "state", given, assertEvent, idName)
	}
	constants := map[string]string{}
	var b lines
	if idName != "" {
		b.add("const %s = %q", idName, shared)
		b.blank()
	}
	b.add("func %s(t *testing.T, events ...string) []%s {", given, p.event)
	b.add("\tvar folded []%s", p.event)
	b.add("\tfor _, text := range events {")
	b.add("\t\tparsed, err := esdm.ParseJSON([]byte(text))")
	b.add("\t\tif err != nil {")
	b.add("\t\t\tt.Fatal(err)")
	b.add("\t\t}")
	b.add("\t\to := parsed.(*esdm.Object)")
	b.add("\t\tevent, ok := %s(o.At(\"type\").(string), o.At(\"payload\"))", p.decode)
	b.add("\t\tif !ok {")
	b.add("\t\t\tt.Fatalf(\"a given event that does not fit its schema: %%s\", text)")
	b.add("\t\t}")
	b.add("\t\tfolded = append(folded, event)")
	b.add("\t}")
	b.add("\treturn folded")
	b.add("}")
	b.blank()
	b.add("// %s checks the wire type and the fields a scenario declares.", assertEvent)
	b.add("func %s(t *testing.T, events []%s, ty, payload string) {", assertEvent, p.event)
	b.add("\tt.Helper()")
	b.add("\tif len(events) != 1 {")
	b.add("\t\tt.Fatalf(\"%%d events\", len(events))")
	b.add("\t}")
	b.add("\twritten := events[0].Wire()")
	b.add("\twant, _ := esdm.ParseJSON([]byte(payload))")
	if p.partial(tests) {
		b.add("\tsame := written.Type == ty")
		b.add("\tgot, declared := written.Payload.(*esdm.Object), want.(*esdm.Object)")
		b.add("\tfor _, field := range declared.Keys() {")
		b.add("\t\tsame = same && esdm.Same(got.At(field), declared.At(field))")
		b.add("\t}")
		b.add("\tif !same {")
	} else {
		b.add("\tif written.Type != ty || !esdm.Same(written.Payload, want) {")
	}
	b.add("\t\tt.Fatalf(\"got %%s %%s\", written.Type, esdm.Text(written.Payload))")
	b.add("\t}")
	b.add("}")
	b.blank()
	for _, wire := range order {
		if uses[wire] < 2 {
			continue
		}
		parsed, _ := pure.ParseJSON([]byte(wire))
		ty, _ := parsed.(*pure.Object).At("type").(string)
		name := c.claim(short(eventName(a, ty)) + "Event")
		constants[wire] = name
		b.add("const %s = %s", name, text(wire, shared))
		b.blank()
	}
	for _, t := range tests {
		p.test(&b, t, constants, text, short, given, assertEvent, idName)
	}
	p.fitTest(&b, given, idName, shared)
	body := strings.TrimRight(b.String(), "\n") + "\n"
	return "package " + c.pkg + "\n\n" + imports(c.app.module, body) + body, true
}

func eventName(a *model.Aggregate, ty string) string {
	for _, e := range a.Events {
		if e.Type == ty {
			return e.Name
		}
	}
	return ty
}

func (p *aggregatePlan) test(b *lines, t scenarioTest, constants map[string]string, text func(string, string) string,
	short func(string) string, given, assertEvent, idName string) {
	c, s := p.ctx, t.scenario
	cp := t.command
	if s.IsRejection && s.RejectionReason != "" && s.RejectionReason != "rejected" {
		b.add("// %s", strings.ReplaceAll(s.RejectionReason, "\n", " "))
	}
	b.add("func %s(t *testing.T) {", c.claim("Test"+exported(s.Name), "Test"+exported(s.Name)+"Scenario"))
	var names []string
	taken := map[string]bool{}
	for _, g := range s.Given {
		_, wire := p.wire(g)
		if wire == "" {
			continue
		}
		if name, ok := constants[wire]; ok {
			names = append(names, name)
			continue
		}
		name := short(g.Event)
		for taken[name] {
			name += "Again"
		}
		taken[name] = true
		b.add("\t%s := %s", name, text(wire, t.id))
		names = append(names, name)
	}
	id := strconv.Quote(t.id)
	if idName != "" {
		id = idName
	}
	state := fmt.Sprintf("%s(%s, nil)", p.fold, id)
	if len(names) > 0 {
		state = fmt.Sprintf("%s(%s, %s(t, %s))", p.fold, id, given, strings.Join(names, ", "))
	}
	command := fmt.Sprintf("%s{%s}", cp.name, strings.Join(p.commandValues(cp.command, s.CommandData, t.id, idName), ", "))
	call := fmt.Sprintf("%s(%s, %s)", cp.decide, state, command)
	if s.IsRejection {
		b.add("\t_, err := %s", call)
		b.add("\tvar refusal *esdm.DomainError")
		switch {
		case t.kind == "":
			b.add("\tif !errors.As(err, &refusal) {")
		case t.field == "":
			b.add("\tif !errors.As(err, &refusal) || refusal.Kind != %q {", t.kind)
		default:
			b.add("\tif !errors.As(err, &refusal) || refusal.Kind != %q || refusal.%s != %q {", t.kind, t.field, t.value)
		}
		b.add("\t\tt.Fatalf(\"got %%v\", err)")
		b.add("\t}")
		b.add("}")
		b.blank()
		return
	}
	b.add("\tevents, err := %s", call)
	b.add("\tif err != nil {")
	b.add("\t\tt.Fatal(err)")
	b.add("\t}")
	if len(s.ThenEvents) != 1 {
		b.add("\tif len(events) != %d {", len(s.ThenEvents))
		b.add("\t\tt.Fatalf(\"%%d events\", len(events))")
		b.add("\t}")
	}
	for i, then := range s.ThenEvents {
		e := p.aggregate.Event(then.Event)
		ty, payload := "", "{}"
		if e != nil {
			ty, payload = e.Type, compact(wirePayload(&e.Data, then.Data))
		}
		events := "events"
		if len(s.ThenEvents) != 1 {
			events = fmt.Sprintf("events[%d:%d]", i, i+1)
		}
		b.add("\t%s(t, %s, %q, %s)", assertEvent, events, ty, text(payload, t.id))
	}
	b.add("}")
	b.blank()
}

// commandValues are the fields a scenario gives its command, as Go values; a field it leaves out has its zero value.
func (p *aggregatePlan) commandValues(command *model.Command, data *pure.Object, id, idName string) []string {
	var out []string
	for i := range command.Data.Fields {
		f := &command.Data.Fields[i]
		value, ok := data.Get(f.Name)
		if !ok || value == nil {
			continue
		}
		var text string
		switch {
		case f.Name == p.aggregate.IdentityField && idName != "" && value == any(id):
			text = idName
		case f.Name == p.aggregate.IdentityField:
			text = literal(value)
		case isOptionalInput(f):
			text = "new(" + typedLiteral(f, value) + ")"
		default:
			text = typedLiteral(f, value)
		}
		out = append(out, fmt.Sprintf("%s: %s", exported(f.Name), text))
	}
	return out
}

// fitTest checks that the fold leaves out a field of the create event whose value does not fit its type.
func (p *aggregatePlan) fitTest(b *lines, given, idName, id string) {
	a := p.aggregate
	e := a.CreateEvent()
	if e == nil || e.Lifecycle != model.Create || idName == "" {
		return
	}
	var field *model.Field
	for _, f := range stateFields(a) {
		if source := e.Data.Field(f.Name); source != nil && goType(f) == "string" && goType(source) == "string" && firstDefault(source, f) == nil {
			field = f
			break
		}
	}
	if field == nil {
		return
	}
	payload := pure.NewObject()
	for _, f := range e.Data.Fields {
		switch f.Name {
		case a.IdentityField:
			payload.Set(key(f.Name), id)
		case field.Name:
			payload.Set(key(f.Name), pure.Number(5))
		}
	}
	wire := compact(pure.NewObject("type", e.Type, "payload", payload))
	expr := rawString(wire)
	if quoted := compact(id); strings.Contains(wire, quoted) {
		parts := strings.SplitN(wire, quoted, 2)
		expr = rawString(parts[0]+`"`) + " + " + idName + " + " + rawString(`"`+parts[1])
	}
	condition := fmt.Sprintf("state.%s != nil", exported(field.Name))
	if machine := a.StateMachine; machine != nil {
		status, ok := machine.TransitionTarget(e.Name)
		if !ok {
			status = machine.Initial
		}
		condition += fmt.Sprintf(" || state.Status != %q", status)
	}
	b.add("func %s(t *testing.T) {", p.ctx.claim("TestAFieldThatDoesNotFitIsNotStated", "TestAFieldOf"+p.name+"ThatDoesNotFitIsNotStated"))
	b.add("\tevents := %s(t, %s)", given, expr)
	b.add("\tif state := %s(%s, events); %s {", p.fold, idName, condition)
	b.add("\t\tt.Fatalf(\"got %%+v\", state)")
	b.add("\t}")
	b.add("}")
}
