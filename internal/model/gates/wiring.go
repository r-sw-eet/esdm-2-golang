package gates

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/r-sw-eet/esdm-2-golang/internal/feel"
	"github.com/r-sw-eet/esdm-2-golang/internal/model"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// Wiring are the wiring files of the external systems (0010): system name to document, per side.
type Wiring struct {
	Outbound map[string]*pure.Object
	Inbound  map[string]*pure.Object
	Findings model.Findings
}

// WiringDir is `external-systems/` next to the model or one level up; "" without one.
func WiringDir(modelDir string) string {
	for _, dir := range []string{filepath.Join(modelDir, "external-systems"), filepath.Join(modelDir, "..", "external-systems")} {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			return dir
		}
	}
	return ""
}

// LoadWiring reads `outbound/<system>.yaml` and `inbound/<system>.yaml`; every other YAML file is a finding.
func LoadWiring(dir string) (*Wiring, error) {
	wiring := &Wiring{Outbound: map[string]*pure.Object{}, Inbound: map[string]*pure.Object{}}
	if dir != "" {
		if err := walk(dir, "", wiring); err != nil {
			return nil, err
		}
	}
	return wiring, nil
}

func walk(dir, above string, wiring *Wiring) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("%s: %w", dir, err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, entry := range entries {
		file := entry.Name()
		path := filepath.Join(dir, file)
		relative := file
		if above != "" {
			relative = above + "/" + file
		}
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			if err := walk(path, relative, wiring); err != nil {
				return err
			}
			continue
		}
		stem, ok := strings.CutSuffix(file, ".yaml")
		if !ok {
			if stem, ok = strings.CutSuffix(file, ".yml"); !ok {
				continue
			}
		}
		var side map[string]*pure.Object
		switch above {
		case "outbound":
			side = wiring.Outbound
		case "inbound":
			side = wiring.Inbound
		default:
			wiring.Findings.Errors = append(wiring.Findings.Errors, fmt.Sprintf("0010 E5: wiring %s sits outside outbound/ or inbound/", relative))
			continue
		}
		if strings.Contains(stem, ".") {
			wiring.Findings.Warnings = append(wiring.Findings.Warnings, fmt.Sprintf("0010 W6: wiring %s: not named <system>.yaml, the file is not read", relative))
			continue
		}
		source, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		documents, err := model.ParseMappings(string(source), "external-systems/"+relative)
		if err != nil {
			return err
		}
		document := pure.NewObject()
		if len(documents) > 0 {
			document = documents[0]
		}
		system, ok := document.At("system").(string)
		if !ok {
			system = stem
		}
		if _, taken := side[system]; taken {
			wiring.Findings.Errors = append(wiring.Findings.Errors, fmt.Sprintf("0010 E5: a second %s file for %s", above, system))
			continue
		}
		side[system] = document
	}
	return nil
}

var valueKeys = []string{"type", "from", "value"}

var methods = []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE"}

func fitsType(value any, ty string) bool {
	switch ty {
	case "string":
		_, ok := value.(string)
		return ok
	case "integer":
		n, ok := model.Float(value)
		return ok && isWhole(n)
	case "number":
		_, ok := model.Float(value)
		return ok
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "array":
		_, ok := value.([]any)
		return ok
	case "object":
		_, ok := value.(*pure.Object)
		return ok
	}
	return false
}

// holes are what stands between braces in a path.
func holes(path string) []string {
	var out []string
	rest := path
	for {
		_, after, found := strings.Cut(rest, "{")
		if !found {
			break
		}
		end := strings.IndexAny(after, "{}")
		if end < 0 {
			break
		}
		if after[end] == '}' {
			out = append(out, after[:end])
			rest = after[end+1:]
		} else {
			rest = after[end:]
		}
	}
	return unique(out)
}

func digits(t string) bool {
	return t != "" && !strings.ContainsFunc(t, func(c rune) bool { return c < '0' || c > '9' })
}

// isBackoff is `2s`, `500ms`, `1m` or a number of seconds.
func isBackoff(text string) bool {
	text = strings.TrimSpace(text)
	number := text
	for _, unit := range []string{"ms", "s", "m"} {
		if cut, ok := strings.CutSuffix(text, unit); ok {
			number = cut
			break
		}
	}
	number = strings.TrimRight(number, " \t\r\n")
	if a, b, ok := strings.Cut(number, "."); ok {
		return digits(a) && digits(b)
	}
	return digits(number)
}

func isEnvName(text string) bool {
	if text == "" || text[0] < 'A' || text[0] > 'Z' {
		return false
	}
	return !strings.ContainsFunc(text, func(c rune) bool { return !(c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') })
}

// looksSecret is a key or a token that somebody put where its variable should be named.
func looksSecret(text string) bool {
	lower := strings.ToLower(text)
	for _, prefix := range []string{"sk", "pk", "rk", "xkey", "key", "tok"} {
		if rest, ok := strings.CutPrefix(lower, prefix); ok && (strings.HasPrefix(rest, "-") || strings.HasPrefix(rest, "_")) {
			return true
		}
	}
	body := strings.TrimRight(text, "=")
	alphabet := !strings.ContainsFunc(body, func(c rune) bool {
		return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '+' || c == '/')
	})
	return len(text)-len(body) <= 2 && len(body) >= 32 && alphabet
}

// plainOf is a value as a text, the word itself for a text, "" when it is missing.
func plainOf(value any, present bool) string {
	if !present {
		return ""
	}
	return plainText(value)
}

func given(of *pure.Object, key string) (any, bool) {
	v := of.At(key)
	return v, v != nil
}

type wiringJudge struct {
	model  *model.Model
	wiring *Wiring
	found  model.Findings
}

func (j *wiringJudge) fail(code, at, message string) {
	j.found.Errors = append(j.found.Errors, fmt.Sprintf("0010 %s: %s: %s", code, at, message))
}

func (j *wiringJudge) warn(code, at, message string) {
	j.found.Warnings = append(j.found.Warnings, fmt.Sprintf("0010 %s: %s: %s", code, at, message))
}

func (j *wiringJudge) keys(at string, of *pure.Object, known []string) {
	for _, key := range of.Keys() {
		if !slices.Contains(known, key) {
			j.fail("E10", at, fmt.Sprintf(`unknown key "%s"`, key))
		}
	}
}

func (j *wiringJudge) env(at string, name any, present bool) {
	if !present {
		j.fail("E7", at, "env is missing")
		return
	}
	text := plainOf(name, true)
	if len(text) > 40 || looksSecret(text) || !isEnvName(text) {
		start := []rune(text)
		if len(start) > 6 {
			start = start[:6]
		}
		j.fail("E3", at, fmt.Sprintf("env holds %s..., which looks like a value, not an env var name", string(start)))
	}
}

func (j *wiringJudge) catalog(name string) *model.ExternalSystem {
	for i := range j.model.ExternalSystems {
		if j.model.ExternalSystems[i].Name == name {
			return &j.model.ExternalSystems[i]
		}
	}
	return nil
}

// system is the catalog entry of a file, when the catalog has it.
func (j *wiringJudge) system(side, name string) *model.ExternalSystem {
	at := fmt.Sprintf("%s/%s.yaml", side, name)
	system := j.catalog(name)
	if system == nil {
		j.fail("E1", at, fmt.Sprintf(`"%s" is not an external-system of the catalog`, name))
		return nil
	}
	if system.Direction != side && system.Direction != "bidirectional" {
		j.fail("E1", at, fmt.Sprintf(`"%s" is %s, so it has no %s side`, name, system.Direction, side))
	}
	return system
}

func (j *wiringJudge) values(at string, raw *pure.Object, names *feel.Names) {
	for _, name := range raw.Keys() {
		at := at + "." + name
		spec := model.Record(raw.At(name))
		j.keys(at, spec, valueKeys)
		ty := "string"
		if t, ok := given(spec, "type"); ok {
			ty = plainOf(t, true)
		}
		if !slices.Contains([]string{"string", "integer", "number", "boolean", "array", "object"}, ty) {
			j.fail("E7", at, fmt.Sprintf(`the type "%s" is not known`, ty))
		}
		from, hasFrom := spec.Get("from")
		value, hasValue := spec.Get("value")
		switch {
		case !hasFrom && hasValue:
			if value != nil && !fitsType(value, ty) {
				j.fail("E8", at, fmt.Sprintf(`the value %s is not of the type "%s"`, model.JSONText(value), ty))
			}
		case hasFrom && !hasValue:
			_, wrong := feel.Read(plainOf(from, true), names, feel.WantValue)
			for _, e := range wrong {
				j.fail("E8", at, e.Message)
			}
		default:
			j.fail("E8", at, "it needs either from or value")
		}
	}
}

func (j *wiringJudge) outbound(name string, document *pure.Object, uses map[[2]string][]*feel.Names) {
	at := fmt.Sprintf("outbound/%s.yaml", name)
	system := j.system("outbound", name)
	if system == nil {
		return
	}
	j.keys(at, document, []string{"system", "description", "base-url", "auth", "calls"})
	if auth, ok := given(document, "auth"); ok && auth != "none" {
		at := at + " auth"
		auth := model.Record(auth)
		j.keys(at, auth, []string{"kind", "env", "header"})
		kind := plainOf(given(auth, "kind"))
		if !slices.Contains([]string{"bearer", "basic", "header"}, kind) {
			j.fail("E7", at, fmt.Sprintf(`the kind "%s" is not bearer, basic or header`, kind))
		}
		if _, ok := given(auth, "header"); kind == "header" && !ok {
			j.fail("E7", at, "the kind header needs the name of the header")
		}
		j.env(at, auth.At("env"), auth.At("env") != nil)
	}
	base := plainOf(given(document, "base-url"))
	inner, wrapped := strings.CutPrefix(base, "${")
	inner, closed := strings.CutSuffix(inner, "}")
	fromEnv := wrapped && closed && isEnvName(inner)
	if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") && !fromEnv {
		j.fail("E7", at, fmt.Sprintf(`the base-url "%s" is neither an absolute URL nor ${ENV_NAME}`, base))
	}
	calls := model.Record(document.At("calls"))
	for _, capability := range calls.Keys() {
		at := at + " " + capability
		if !slices.Contains(system.Capabilities, capability) {
			j.fail("E2", at, fmt.Sprintf(`"%s" is no capability of "%s"`, capability, name))
		}
		names := feel.NewNames()
		if scopes, ok := uses[[2]string{name, capability}]; ok {
			names.Set("event", feel.ObjectType(feel.CommonNames(scopes)))
		} else {
			j.warn("W5", at, "no event handler makes this call")
			names.Set("event", feel.AnyType)
			names.Set("command", feel.AnyType)
		}
		j.call(at, model.Record(calls.At(capability)), names)
	}
}

func (j *wiringJudge) call(at string, call *pure.Object, names *feel.Names) {
	j.keys(at, call, []string{"description", "method", "path", "params", "body", "retry", "response"})
	method := "POST"
	if m, ok := given(call, "method"); ok {
		method = strings.ToUpper(plainOf(m, true))
	}
	if !slices.Contains(methods, method) {
		j.fail("E7", at, fmt.Sprintf(`the method "%s" is not known`, method))
	}
	path := "/"
	if p, ok := given(call, "path"); ok {
		path = plainOf(p, true)
	}
	if !strings.HasPrefix(path, "/") {
		j.fail("E7", at, fmt.Sprintf(`the path "%s" does not begin with a slash`, path))
	}
	params := model.Record(call.At("params"))
	j.values(at+" params", params, names)
	found := holes(path)
	for _, hole := range found {
		if !params.Has(hole) {
			j.fail("E8", at, fmt.Sprintf(`the path has the hole "{%s}" without an entry in params`, hole))
		}
	}
	for _, param := range params.Keys() {
		if !slices.Contains(found, param) {
			j.fail("E8", at, fmt.Sprintf(`params has "%s", the path has no such hole`, param))
		}
	}
	body := model.Record(call.At("body"))
	j.values(at+" body", body, names)
	if body.Len() > 0 && (method == "GET" || method == "HEAD") {
		j.fail("E7", at, method+" has no body")
	}
	if _, ok := given(call, "retry"); !ok {
		j.warn("W2", at, "no retry, one attempt only")
	}
	retry := model.Record(call.At("retry"))
	atRetry := at + " retry"
	j.keys(atRetry, retry, []string{"times", "backoff"})
	if times, ok := given(retry, "times"); ok {
		if n, isNumber := model.Float(times); !isNumber || !isWhole(n) || n < 1 {
			j.fail("E7", atRetry, fmt.Sprintf(`times is "%s", not a whole number from 1`, plainOf(times, true)))
		}
	}
	if backoff, ok := given(retry, "backoff"); ok && !isBackoff(plainOf(backoff, true)) {
		j.fail("E7", atRetry, fmt.Sprintf(`the backoff "%s" is not like 500ms, 2s or 1m`, plainOf(backoff, true)))
	}
	response := model.Record(call.At("response"))
	j.keys(at+" response", response, []string{"log"})
	if log, ok := given(response, "log"); ok {
		if _, isBool := log.(bool); !isBool {
			j.fail("E7", at+" response", fmt.Sprintf(`log is "%s", not true or false`, plainOf(log, true)))
		}
	}
}

func (j *wiringJudge) inbound(name string, document *pure.Object) {
	system := j.system("inbound", name)
	if system == nil {
		return
	}
	j.keys(fmt.Sprintf("inbound/%s.yaml", name), document, []string{"system", "description", "routes"})
	routes := model.Record(document.At("routes"))
	for _, route := range routes.Keys() {
		j.route(system, fmt.Sprintf("inbound/%s.yaml %s", name, route), model.Record(routes.At(route)))
	}
}

func (j *wiringJudge) route(system *model.ExternalSystem, at string, route *pure.Object) {
	name := system.Name
	j.keys(at, route, []string{"description", "capability", "path", "token", "payload", "command", "answer"})
	capability := plainOf(given(route, "capability"))
	if !slices.Contains(system.Capabilities, capability) {
		j.fail("E2", at, fmt.Sprintf(`"%s" is no capability of "%s"`, capability, name))
	}
	token := model.Record(route.At("token"))
	j.keys(at+" token", token, []string{"kind", "env", "header"})
	kind := plainOf(given(token, "kind"))
	if kind != "hmac" && kind != "bearer" {
		j.fail("E7", at, fmt.Sprintf(`the token kind "%s" is not hmac or bearer`, kind))
	}
	j.env(at+" token", token.At("env"), token.At("env") != nil)
	if _, ok := given(token, "header"); kind == "hmac" && !ok {
		j.fail("E7", at, "an hmac token needs the name of its header")
	}
	path := plainOf(given(route, "path"))
	if !strings.HasPrefix(path, "/hooks/"+name+"/") {
		j.fail("E7", at, fmt.Sprintf(`the path "%s" does not sit under /hooks/%s/`, path, name))
	}
	answer := model.Record(route.At("answer"))
	j.keys(at+" answer", answer, []string{"status", "idempotent"})
	if status, ok := given(answer, "status"); ok {
		if n, isNumber := model.Float(status); !isNumber || !isWhole(n) || n < 200 || n > 299 {
			j.fail("E7", at, fmt.Sprintf(`the answer status "%s" is not from 200 to 299`, plainOf(status, true)))
		}
	}
	idempotent, hasIdempotent := given(answer, "idempotent")
	if _, isBool := idempotent.(bool); hasIdempotent && !isBool {
		j.fail("E7", at, fmt.Sprintf(`idempotent is "%s", not true or false`, plainOf(idempotent, true)))
	}
	if idempotent != true {
		j.warn("W3", at, "it answers idempotent: false, so a repeated call sends the command again")
	}
	j.command(at, route)
}

func (j *wiringJudge) command(at string, route *pure.Object) {
	target := model.Record(route.At("command"))
	j.keys(at+" command", target, []string{"boundedContext", "aggregate", "dynamicConsistencyBoundary", "name"})
	context, name := plainOf(given(target, "boundedContext")), plainOf(given(target, "name"))
	if c := j.model.BoundedContext(context); c != nil && slices.ContainsFunc(c.Queries, func(q model.Query) bool { return q.Name == name }) {
		j.fail("E6", at, fmt.Sprintf(`"%s" is a query, not a command`, name))
		return
	}
	aggregate := context
	if a, ok := given(target, "aggregate"); ok {
		aggregate = plainOf(a, true)
	}
	boundary := plainOf(given(target, "dynamicConsistencyBoundary"))
	command := j.model.Command(model.CommandRef{BoundedContext: context, Aggregate: aggregate, Command: name, Boundary: boundary})
	if command == nil {
		j.fail("E4", at, fmt.Sprintf(`"%s" is no command of the model`, name))
		return
	}
	node, err := feel.Parse(plainOf(given(route, "payload")))
	if err != nil {
		j.fail("E4", at, "payload: "+parseMessage(err))
		return
	}
	payload, ok := node.(*feel.Context)
	if !ok {
		j.fail("E4", at, "payload: not a FEEL context literal")
		return
	}
	// The body of a foreign system has no schema, so every name of it is open.
	types, open := NamesOf(&command.Data), feel.NewNames()
	open.Set("*", feel.AnyType)
	for _, entry := range payload.Entries {
		if !command.Data.Has(entry.Key) {
			j.fail("E4", at, fmt.Sprintf(`the payload has "%s", which "%s" does not declare`, entry.Key, command.Name))
		}
		if feel.HasContext(entry.Value) {
			j.fail("E4", at, fmt.Sprintf("payload %s: a context literal is no value inside an expression", entry.Key))
			continue
		}
		for _, e := range feel.Check(entry.Value, open, wantedOf(types, entry.Key)) {
			j.fail("E4", at, fmt.Sprintf("payload %s: %s", entry.Key, e.Message))
		}
	}
	for i := range command.Data.Fields {
		f := &command.Data.Fields[i]
		named := slices.ContainsFunc(payload.Entries, func(e feel.Entry) bool { return e.Key == f.Name })
		if f.Required && !f.HasDefault && !named {
			j.fail("E4", at, fmt.Sprintf(`the payload misses "%s", which "%s" requires`, f.Name, command.Name))
		}
	}
}

// handler records the call of every external-call side effect of a handler, with the names of the events it handles.
func (j *wiringJudge) handler(handler *model.EventHandler, uses map[[2]string][]*feel.Names) {
	at := fmt.Sprintf(`event handler "%s"`, handler.Name)
	var scopes []*feel.Names
	for _, r := range handler.Handles {
		if event := j.model.Event(r); event != nil {
			scopes = append(scopes, NamesOf(&event.Data))
		} else {
			j.fail("E9", at, fmt.Sprintf(`the event "%s" does not exist`, r.Event))
		}
	}
	for _, effect := range handler.SideEffects {
		if effect.Kind != "external-call" {
			j.warn("W4", at, fmt.Sprintf(`the side effect "%s" of type other is not compiled`, effect.Rule))
			continue
		}
		catalog := j.catalog(effect.ExternalSystem)
		if catalog == nil {
			j.fail("E9", at, fmt.Sprintf(`"%s" is not an external-system of the catalog`, effect.ExternalSystem))
			continue
		}
		if call, ok := EffectCall(j.wiring, catalog, effect.Rule); ok {
			key := [2]string{effect.ExternalSystem, call}
			uses[key] = append(uses[key], feel.CommonNames(scopes))
		} else {
			j.fail("E9", at, fmt.Sprintf(`its rule does not tell which call of "%s" it makes`, effect.ExternalSystem))
		}
	}
	found, _ := rules(at, "constraint", handler.Constraints, scopes)
	j.found.Extend(found)
}

// EffectCall is what an external-call side effect runs: the only call of the system, else the one its rule names.
func EffectCall(wiring *Wiring, system *model.ExternalSystem, rule string) (string, bool) {
	calls := model.Record(wiring.Outbound[system.Name].At("calls")).Keys()
	if len(calls) == 0 {
		calls = system.Capabilities
	}
	if len(calls) == 1 {
		return calls[0], true
	}
	var named []string
	for _, c := range calls {
		if strings.Contains(rule, c) || strings.Contains(rule, strings.ReplaceAll(c, "-", " ")) {
			named = append(named, c)
		}
	}
	if len(named) == 1 {
		return named[0], true
	}
	return "", false
}

func sortedKeys(m map[string]*pure.Object) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func wiringFindings(m *model.Model, wiring *Wiring) model.Findings {
	j := &wiringJudge{model: m, wiring: wiring}
	j.found.Extend(wiring.Findings)
	uses := map[[2]string][]*feel.Names{}
	for i := range m.EventHandlers {
		j.handler(&m.EventHandlers[i], uses)
	}
	for _, name := range sortedKeys(wiring.Outbound) {
		j.outbound(name, wiring.Outbound[name], uses)
	}
	for _, name := range sortedKeys(wiring.Inbound) {
		j.inbound(name, wiring.Inbound[name])
	}
	for _, system := range m.ExternalSystems {
		calls := model.Record(wiring.Outbound[system.Name].At("calls"))
		routes := model.Record(wiring.Inbound[system.Name].At("routes"))
		wired := func(c string) bool {
			if calls.Has(c) {
				return true
			}
			for _, key := range routes.Keys() {
				if r, ok := routes.At(key).(*pure.Object); ok && r.At("capability") == c {
					return true
				}
			}
			return false
		}
		for _, capability := range system.Capabilities {
			if !wired(capability) {
				j.warn("W1", fmt.Sprintf(`external system "%s"`, system.Name), fmt.Sprintf(`"%s" has no call and no route, so it is a stub`, capability))
			}
		}
	}
	return j.found
}
