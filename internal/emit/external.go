package emit

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/r-sw-eet/esdm-2-golang/internal/feel"
	"github.com/r-sw-eet/esdm-2-golang/internal/model"
	"github.com/r-sw-eet/esdm-2-golang/internal/model/gates"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
	"github.com/r-sw-eet/esdm-2-golang/runtime"
)

// externalPlan is what the app does with its external systems (0010): the package of its calls, handlers and inbound
// routes, and the event handlers the worker runs.
type externalPlan struct {
	pkg, file string
	handlers  []handlerPlan
	routes    bool
}

// handlerPlan is an event handler with an external call: its subscription and the Go names of its functions.
type handlerPlan struct {
	handler *model.EventHandler
	id      string
	on, key string
}

// wiringSide are the wiring files of one side, by system.
func (a *app) wiringSide(outbound bool) map[string]*pure.Object {
	if a.wiring == nil {
		return nil
	}
	if outbound {
		return a.wiring.Outbound
	}
	return a.wiring.Inbound
}

func (a *app) externalActive() bool {
	return len(a.model.ExternalSystems) > 0 || len(a.wiringSide(true)) > 0 || len(a.wiringSide(false)) > 0
}

func sortedSystems(side map[string]*pure.Object) []string {
	out := make([]string, 0, len(side))
	for name := range side {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func wiringText(o *pure.Object, key string) string {
	text, _ := o.At(key).(string)
	return text
}

func callMethod(call *pure.Object) string {
	if method := strings.ToUpper(wiringText(call, "method")); method != "" {
		return method
	}
	return "POST"
}

// callFunc is the Go name of the function of a capability; the system is in it, so two systems never clash.
func callFunc(system, capability string) string {
	return exported(system) + exported(capability)
}

// baseURL is the variable and the URL a call starts from: `${NAME}` names the variable, any other URL can be
// overridden by <SYSTEM>_BASE_URL.
func baseURL(system string, doc *pure.Object) (string, string) {
	literal := wiringText(doc, "base-url")
	if env, ok := strings.CutPrefix(literal, "${"); ok && strings.HasSuffix(env, "}") {
		return strings.TrimSuffix(env, "}"), ""
	}
	return strings.ToUpper(model.Snake(system)) + "_BASE_URL", literal
}

// wiringEnv are the variables the wiring names, each once and sorted: compose hands them to api and worker.
func (a *app) wiringEnv() []string {
	var names []string
	for system, doc := range a.wiringSide(true) {
		env, _ := baseURL(system, doc)
		names = append(names, env)
		if auth := wiringText(model.Record(doc.At("auth")), "env"); auth != "" {
			names = append(names, auth)
		}
	}
	for _, doc := range a.wiringSide(false) {
		routes := model.Record(doc.At("routes"))
		for _, name := range routes.Keys() {
			if env := wiringText(model.Record(model.Record(routes.At(name)).At("token")), "env"); env != "" {
				names = append(names, env)
			}
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// composeWiring is the lines of the wiring's variables in a service's environment, each a reference with an empty
// default, so no file of the app holds a value.
func (a *app) composeWiring() string {
	var b strings.Builder
	for _, name := range a.wiringEnv() {
		fmt.Fprintf(&b, "      %s: \"${%s:-}\"\n", name, name)
	}
	return b.String()
}

// backoffMillis is a backoff of the wiring (`500ms`, `2s`, `1m`) in milliseconds.
func backoffMillis(text string) int64 {
	text = strings.TrimSpace(text)
	end := strings.IndexFunc(text, func(r rune) bool { return (r < '0' || r > '9') && r != '.' })
	if end < 0 {
		end = len(text)
	}
	value, _ := strconv.ParseFloat(text[:end], 64)
	switch strings.TrimSpace(text[end:]) {
	case "ms":
		return int64(value)
	case "m":
		return int64(value * 60_000)
	}
	return int64(value * 1000)
}

// openNames are the names of a foreign body or of what code of one's own hands in: every name is open.
func openNames() *feel.Names {
	names := feel.NewNames()
	names.Set("*", feel.AnyType)
	return names
}

// feelValue is a FEEL expression of the wiring as Go code of a JSON value.
func feelValue(source string, scope feel.Scope) (string, error) {
	node, wrong := feel.Read(source, openNames(), feel.WantValue)
	if len(wrong) > 0 {
		return "", fmt.Errorf("%s", wrong[0].Message)
	}
	code, err := feel.GoEmitter.Value(node, scope)
	if err != nil {
		return "", err
	}
	return "esdm.FromFeel(" + code + ")", nil
}

// callValues are the fields of a call's `body` or `params` as esdm.NewObject arguments.
func callValues(at string, declared *pure.Object) (string, error) {
	scope := func(name string) (string, bool) {
		if name == "event" || name == "command" {
			return "feel.Val(" + name + ")", true
		}
		return "", false
	}
	var pairs []string
	for _, field := range declared.Keys() {
		spec := model.Record(declared.At(field))
		ty := wiringText(spec, "type")
		if ty == "" {
			ty = "string"
		}
		value := ""
		if constant, ok := spec.Get("value"); ok {
			value = literal(constant)
		} else {
			code, err := feelValue(wiringText(spec, "from"), scope)
			if err != nil {
				return "", fmt.Errorf("%s.%s: %w", at, field, err)
			}
			value = code
		}
		pairs = append(pairs, strconv.Quote(field), fmt.Sprintf("esdm.Cast(%s, %q)", value, ty))
	}
	return strings.Join(pairs, ", "), nil
}

// callSource is the typed function of one call of the outbound wiring.
func callSource(b *lines, system, capability string, doc, call *pure.Object) error {
	at := system + "." + capability
	params, err := callValues(at, model.Record(call.At("params")))
	if err != nil {
		return err
	}
	body, err := callValues(at, model.Record(call.At("body")))
	if err != nil {
		return err
	}
	env, literalURL := baseURL(system, doc)
	auth := model.Record(doc.At("auth"))
	kind := wiringText(auth, "kind")
	if kind == "none" {
		kind = ""
	}
	retry := model.Record(call.At("retry"))
	times, ok := model.Float(retry.At("times"))
	if !ok || times < 1 {
		times = 1
	}
	logged, _ := model.Record(call.At("response")).At("log").(bool)
	method, path := callMethod(call), wiringText(call, "path")
	fields := []string{
		fmt.Sprintf("System: %q", system), fmt.Sprintf("Capability: %q", capability), fmt.Sprintf("Method: %q", method),
		fmt.Sprintf("Path: %q", path), fmt.Sprintf("BaseEnv: %q", env), fmt.Sprintf("BaseURL: %q", literalURL),
	}
	if kind != "" {
		fields = append(fields, fmt.Sprintf("Auth: esdm.Auth{Kind: %q, Env: %q, Header: %q}", kind, wiringText(auth, "env"), wiringText(auth, "header")))
	}
	fields = append(fields, fmt.Sprintf("Times: %d", int(times)))
	if millis := backoffMillis(wiringText(retry, "backoff")); millis > 0 {
		fields = append(fields, fmt.Sprintf("Backoff: %d * time.Millisecond", millis))
	}
	if logged {
		fields = append(fields, "LogResponse: true")
	}
	name := callFunc(system, capability)
	b.add("// %s is %s %s: %s %s.", name, system, capability, method, path)
	b.add("func %s(event, command any, key *string) (int, error) {", name)
	b.add("\tcall := esdm.Call{%s}", strings.Join(fields, ", "))
	values := "nil"
	if params != "" {
		values = "esdm.NewObject(" + params + ")"
	}
	b.add("\treturn esdm.Send(call, %s, esdm.NewObject(%s), key)", values, body)
	b.add("}")
	b.blank()
	return nil
}

// externalHandlers are the event handlers the app runs: every one with at least one external call.
func (a *app) externalHandlers() []handlerPlan {
	var out []handlerPlan
	taken := map[string]bool{}
	for i := range a.model.EventHandlers {
		h := &a.model.EventHandlers[i]
		if !slices.ContainsFunc(h.SideEffects, func(s model.SideEffect) bool { return s.Kind == "external-call" }) {
			continue
		}
		name := exported(h.Name)
		out = append(out, handlerPlan{handler: h, id: "handler_" + reactionSnake(h.Name) + "_1",
			on: claimed(taken, "On"+name), key: claimed(taken, "Key"+name)})
	}
	return out
}

// handlerSource is an event handler (M16 `run_effects` per call) and its lane.
func (a *app) handlerSource(b *lines, h handlerPlan, functions map[string]bool) error {
	handler := h.handler
	var events []*model.Event
	var types []string
	for _, r := range handler.Handles {
		if e := a.model.Event(r); e != nil {
			events = append(events, e)
			types = append(types, strconv.Quote(e.Type))
		}
	}
	if len(types) == 0 {
		return nil
	}
	b.add("// %s is the lane of the event handler `%s`: the subject of its event.", h.key, handler.Name)
	b.add("func %s(event esdm.StoredEvent) *string {", h.key)
	b.add("\tswitch event.Type {")
	b.add("\tcase %s:", strings.Join(types, ", "))
	b.add("\t\tlane := event.Subject")
	b.add("\t\treturn &lane")
	b.add("\t}")
	b.add("\treturn nil")
	b.add("}")
	b.blank()
	b.add("// %s is the event handler `%s`: it runs after the event is stored.", h.on, handler.Name)
	b.add("func %s(event esdm.StoredEvent) error {", h.on)
	b.add("\tswitch event.Type {")
	b.add("\tcase %s:", strings.Join(types, ", "))
	b.add("\tdefault:")
	b.add("\t\treturn nil")
	b.add("\t}")
	b.add("\tp := event.PayloadObject()")
	checks, err := constraints(fmt.Sprintf("event handler %q", handler.Name), handler.Constraints, events)
	if err != nil {
		return err
	}
	if len(checks) > 0 {
		b.add("\tif !esdm.Holds(event, %s) {", strings.Join(checks, ", "))
		b.add("\t\treturn nil")
		b.add("\t}")
	}
	index := 0
	for _, effect := range handler.SideEffects {
		if effect.Kind != "external-call" {
			continue
		}
		system := a.externalSystem(effect.ExternalSystem)
		if system == nil {
			return fmt.Errorf("event handler %s: %q is not an external-system of the catalog", handler.Name, effect.ExternalSystem)
		}
		capability, ok := gates.EffectCall(a.wiring, system, effect.Rule)
		fn := callFunc(system.Name, capability)
		if !ok || !functions[fn] {
			return fmt.Errorf("event handler %s: cannot tell which %s capability its call runs", handler.Name, system.Name)
		}
		b.add("\tkey%d := esdm.CausationId(%q, event.ID, %d)", index, h.id, index)
		b.add("\tif err := esdm.RunEffects(%q, func() (int, error) { return %s(p, nil, &key%d) }); err != nil {", handler.Name, fn, index)
		b.add("\t\treturn err")
		b.add("\t}")
		index++
	}
	b.add("\treturn nil")
	b.add("}")
	b.blank()
	return nil
}

func (a *app) externalSystem(name string) *model.ExternalSystem {
	for i := range a.model.ExternalSystems {
		if a.model.ExternalSystems[i].Name == name {
			return &a.model.ExternalSystems[i]
		}
	}
	return nil
}

// acceptOf is the package and the M3 `accept_<command>` of a command, nil for one the app has no route for.
func (a *app) acceptOf(r model.CommandRef) (string, *commandPlan) {
	for _, c := range a.contexts {
		if c.context.Name != r.BoundedContext {
			continue
		}
		for _, p := range c.aggregates {
			if p.aggregate.Name != r.Aggregate {
				continue
			}
			for _, cp := range p.commands {
				if cp.command.Name == r.Command {
					return c.pkg, cp
				}
			}
		}
	}
	return "", nil
}

// routeSource is one inbound route: the token, then exactly one command through its door.
func (a *app) routeSource(b *lines, system, name string, route *pure.Object) (bool, error) {
	ref := model.Record(route.At("command"))
	r := model.CommandRef{BoundedContext: wiringText(ref, "boundedContext"), Aggregate: wiringText(ref, "aggregate"),
		Command: wiringText(ref, "name")}
	pkg, cp := a.acceptOf(r)
	if cp == nil {
		a.note("inbound route %q of %s: the app has no route for its command %q, so it is not served", name, system, r.Command)
		return false, nil
	}
	node, err := feel.Parse(wiringText(route, "payload"))
	if err != nil {
		return false, fmt.Errorf("inbound route %s of %s: %w", name, system, err)
	}
	payload, ok := node.(*feel.Context)
	if !ok {
		return false, fmt.Errorf("inbound route %s of %s: the payload is no FEEL context", name, system)
	}
	scope := func(field string) (string, bool) { return fmt.Sprintf("feel.Val(b.At(%q))", field), true }
	var pairs []string
	for _, entry := range payload.Entries {
		value := ""
		if id, plain := entry.Value.(*feel.Id); plain {
			value = fmt.Sprintf("esdm.Clone(b.At(%q))", id.Name)
		} else {
			if wrong := feel.Check(entry.Value, openNames(), feel.WantValue); len(wrong) > 0 {
				return false, fmt.Errorf("inbound route %s of %s: %s: %s", name, system, entry.Key, wrong[0].Message)
			}
			code, err := feel.GoEmitter.Value(entry.Value, scope)
			if err != nil {
				return false, fmt.Errorf("inbound route %s of %s: %s: %w", name, system, entry.Key, err)
			}
			value = "esdm.FromFeel(" + code + ")"
		}
		pairs = append(pairs, strconv.Quote(key(entry.Key)), value)
	}
	token := model.Record(route.At("token"))
	kind, header := wiringText(token, "kind"), wiringText(token, "header")
	if kind == "bearer" {
		header = "Authorization"
	}
	answer := model.Record(route.At("answer"))
	status, ok := model.Float(answer.At("status"))
	if !ok {
		status = 200
	}
	idempotent, _ := answer.At("idempotent").(bool)
	path := wiringText(route, "path")
	b.add("\t// %s of %s: the token, then exactly one `%s`.", name, system, cp.command.Name)
	b.add("\tmux.Handle(%q, esdm.Inbound(esdm.Route{Path: %q, Kind: %q, Env: %q, Header: %q, Status: %d, Idempotent: %t}, db,",
		"POST "+path, path, kind, wiringText(token, "env"), header, int(status), idempotent)
	b.add("\t\tfunc(ctx context.Context, body any, correlationID string, causation *string) (any, *esdm.APIError) {")
	b.add("\t\t\tb, _ := body.(*esdm.Object)")
	data := "esdm.NewObject(" + strings.Join(pairs, ", ") + ")"
	command := cp.command
	b.add("\t\t\tdata := %s", "esdm.StatedOnly("+strings.Join(append([]string{data}, optionalFields(&command.Data)...), ", ")+")")
	b.add("\t\t\treturn %s.%s(ctx, store, data, correlationID, causation)", pkg, cp.accept)
	b.add("\t\t}))")
	return true, nil
}

// externals plans and emits the external systems of the app: its runtime, and one package with a typed function per
// call, a stub per unwired capability, the event handlers and the inbound routes.
func (a *app) externals(project *Project) error {
	if !a.externalActive() {
		return nil
	}
	for _, load := range []func() (map[string]string, error){
		func() (map[string]string, error) { return runtime.External(a.module) },
		func() (map[string]string, error) { return runtime.Reaction(a.module, false) },
	} {
		files, err := load()
		if err != nil {
			return err
		}
		for path, text := range files {
			if _, there := project.Files[path]; !there {
				project.add(path, text)
			}
		}
	}
	plan := &externalPlan{pkg: a.freePackage("external")}
	plan.file = plan.pkg + "/external.go"
	a.external = plan
	var b lines
	functions := map[string]bool{}
	outbound := a.wiringSide(true)
	for _, system := range sortedSystems(outbound) {
		doc := outbound[system]
		calls := model.Record(doc.At("calls"))
		for _, capability := range calls.Keys() {
			if err := callSource(&b, system, capability, doc, model.Record(calls.At(capability))); err != nil {
				return err
			}
			functions[callFunc(system, capability)] = true
		}
	}
	inbound := a.wiringSide(false)
	for _, s := range a.model.ExternalSystems {
		routes := model.Record(inbound[s.Name].At("routes"))
		for _, capability := range s.Capabilities {
			routed := slices.ContainsFunc(routes.Keys(), func(r string) bool {
				return wiringText(model.Record(routes.At(r)), "capability") == capability
			})
			fn := callFunc(s.Name, capability)
			if routed || functions[fn] {
				continue
			}
			b.add("// %s is %s %s: no call is wired (0010 W1).", fn, s.Name, capability)
			b.add("func %s(event, command any, key *string) (int, error) {", fn)
			b.add("\treturn esdm.NotWired(%q, %q)", s.Name, capability)
			b.add("}")
			b.blank()
			functions[fn] = true
		}
	}
	plan.handlers = a.externalHandlers()
	for _, h := range plan.handlers {
		if err := a.handlerSource(&b, h, functions); err != nil {
			return err
		}
	}
	var routes lines
	for _, system := range sortedSystems(inbound) {
		declared := model.Record(inbound[system].At("routes"))
		for _, name := range declared.Keys() {
			served, err := a.routeSource(&routes, system, name, model.Record(declared.At(name)))
			if err != nil {
				return err
			}
			plan.routes = plan.routes || served
		}
	}
	if plan.routes {
		b.add("// InboundRoutes are the routes the external systems call (0010 section 3).")
		b.add("func InboundRoutes(mux *http.ServeMux, store *esdm.Store, db *mongo.Database) {")
		b.WriteString(routes.String())
		b.add("}")
	}
	code := b.String()
	var more []string
	if usesPackage(code, "feel") {
		more = append(more, a.module+"/feel")
	}
	var used []string
	for _, c := range a.contexts {
		if usesPackage(code, c.pkg) {
			used = append(used, a.module+"/"+c.pkg)
		}
	}
	slices.Sort(used)
	more = append(more, used...)
	head := imports(a.module, code, more...)
	if strings.Contains(code, "time.Millisecond") {
		head = strings.Replace(head, "import (\n", "import (\n\t\"time\"\n", 1)
	}
	source := fmt.Sprintf("// Package %s holds the external systems of the app (0010): a typed function per call, the event handlers that\n"+
		"// make them after the commit, and the routes the systems call.\npackage %s\n\n%s%s", plan.pkg, plan.pkg, head, code)
	formatted, err := gofmt(plan.file, source)
	if err != nil {
		return err
	}
	project.add(plan.file, formatted)
	return nil
}

// externalMain adds the event handlers and the inbound routes to main.go.
func (a *app) externalMain(view *mainView) {
	plan := a.external
	if plan == nil {
		return
	}
	if len(plan.handlers) > 0 || plan.routes {
		view.Imports = append(view.Imports, a.module+"/"+plan.pkg)
	}
	for _, h := range plan.handlers {
		view.Subscriptions = append(view.Subscriptions, mainSubscription{ID: h.id, Legacy: "handler." + h.handler.Name, Start: "End"})
		view.Handlers = append(view.Handlers, mainPolicy{ID: h.id, Handle: plan.pkg + "." + h.on, Key: plan.pkg + "." + h.key})
	}
	if plan.routes {
		view.Inbound = plan.pkg + ".InboundRoutes"
	}
}

// externalModules are the parts of modules.json the external systems add: the model lists, the functions of M16 and
// the subscriptions of the event handlers.
func (a *app) externalModules(modules *pure.Object) (handlers, systems, subscriptions []any) {
	handlers, systems, subscriptions = []any{}, []any{}, []any{}
	for _, h := range a.model.EventHandlers {
		handlers = append(handlers, h.Name)
	}
	for _, s := range a.model.ExternalSystems {
		systems = append(systems, s.Name)
	}
	plan := a.external
	if plan == nil {
		return
	}
	for _, h := range plan.handlers {
		subscriptions = append(subscriptions, pure.NewObject("id", h.id, "kind", "handler", "item", h.handler.Name, "start", "end"))
	}
	if app, ok := modules.At("app").(*pure.Object); ok {
		app.Set("files", append(app.At("files").([]any), "esdm/external.go"))
		functions := app.At("functions").(*pure.Object)
		for _, f := range [][2]string{{"send", "Send"}, {"run_effects", "RunEffects"}, {"signature_ok", "SignatureOK"},
			{"fingerprint", "Fingerprint"}, {"seen", "Seen"}, {"remember", "Remember"}} {
			functions.Set(f[0], f[1])
		}
	}
	return
}

// externalCatalog is the catalog listing of 0010 section 4: direction and wired state per system.
func (a *app) externalCatalog() []any {
	out := []any{}
	for _, s := range a.model.ExternalSystems {
		calls := model.Record(a.wiringSide(true)[s.Name].At("calls"))
		routes := model.Record(a.wiringSide(false)[s.Name].At("routes"))
		capabilities := []any{}
		for _, c := range s.Capabilities {
			entry := pure.NewObject("name", c, "wired", "stub")
			if call, ok := calls.At(c).(*pure.Object); ok {
				entry = pure.NewObject("name", c, "wired", "call", "method", callMethod(call), "path", wiringText(call, "path"))
			} else {
				for _, r := range routes.Keys() {
					if route := model.Record(routes.At(r)); wiringText(route, "capability") == c {
						entry = pure.NewObject("name", c, "wired", "route", "method", "POST", "path", wiringText(route, "path"))
						break
					}
				}
			}
			capabilities = append(capabilities, entry)
		}
		served := []any{}
		for _, r := range routes.Keys() {
			route := model.Record(routes.At(r))
			served = append(served, pure.NewObject("capability", wiringText(route, "capability"), "path", wiringText(route, "path"),
				"command", model.Record(route.At("command")).At("name")))
		}
		var category any
		if s.Category != "" {
			category = s.Category
		}
		out = append(out, pure.NewObject("name", s.Name, "direction", s.Direction, "category", category,
			"capabilities", capabilities, "routes", served))
	}
	return out
}
