package emit

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/r-sw-eet/esdm-2-golang/internal/feel"
	"github.com/r-sw-eet/esdm-2-golang/internal/model"
	"github.com/r-sw-eet/esdm-2-golang/internal/model/gates"
	"github.com/r-sw-eet/esdm-2-golang/internal/model/machine"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// stateScope reads a rule's names from `state`: the fields as they are folded, `status` of the state machine.
func (p *aggregatePlan) stateScope(name string) (string, bool) {
	a := p.aggregate
	switch {
	case name == "status" && a.StateMachine != nil:
		return "feel.Status(state.Status)", true
	case name == a.IdentityField:
		return "state." + exported(name), true
	case stateField(a, name) != nil:
		return "feel.Val(state." + exported(name) + ")", true
	}
	return "", false
}

// predicate is a checked rule over the state as a Go bool expression; the gates have refused every rule that does
// not compile, so a failure here is a fault of the generator.
func (p *aggregatePlan) predicate(node feel.Node, what string) string {
	code, err := feel.GoEmitter.Predicate(node, p.stateScope)
	if err != nil {
		panic(fmt.Sprintf("aggregate %q: %s: %v", p.aggregate.Name, what, err))
	}
	return code
}

// guard is the 0001 `admits[].when` of a command, as lines of its decider; none without a guard.
func (p *aggregatePlan) guard(command *model.Command) []string {
	machine := p.aggregate.StateMachine
	if machine == nil || command.Lifecycle == model.Create {
		return nil
	}
	admit := machine.AdmitFor(command.Name)
	if admit == nil || admit.When == "" {
		return nil
	}
	node, wrong := feel.Read(admit.When, gates.StateNames(p.aggregate), feel.WantPredicate)
	if len(wrong) > 0 {
		panic(fmt.Sprintf("command %q: its guard `%s`: %s", command.Name, admit.When, wrong[0].Message))
	}
	return []string{
		fmt.Sprintf("if !%s {", p.predicate(node, "the guard of "+command.Name)),
		fmt.Sprintf("\treturn nil, esdm.GuardViolationOf(%q, %q)", command.Name, admit.When),
		"}",
	}
}

// invariants are the compiled FEEL invariants of the aggregate (0002), in the order of the model.
func (p *aggregatePlan) invariants() []gates.Compiled {
	_, compiled := gates.Invariants(p.aggregate)
	return compiled
}

// isJudged tells whether the invariants judge a command: one whose events delete the aggregate ends them with it.
func (p *aggregatePlan) isJudged(command *model.Command) bool {
	for _, name := range command.Publishes {
		if e := p.aggregate.Event(name); e != nil && e.Lifecycle == model.Delete {
			return false
		}
	}
	return len(p.invariants()) > 0
}

func (p *aggregatePlan) judgesAny() bool {
	for _, cp := range p.commands {
		if p.isJudged(cp.command) {
			return true
		}
	}
	return false
}

// keep is the invariants of the aggregate and the check of a command's events against them.
func (p *aggregatePlan) keep(b *lines) {
	if !p.judgesAny() {
		return
	}
	list := p.ctx.claim(local(p.aggregate.Name)+"Invariants", local(p.aggregate.Name)+"AggregateInvariants")
	b.add("// %s are the invariants of the model (0002); null is not true.", list)
	b.add("var %s = []feel.Invariant[%s]{", list, p.state)
	for _, invariant := range p.invariants() {
		b.add("\t{Name: %s, Holds: func(state %s) bool { return %s }},", strconv.Quote(invariant.Name), p.state,
			p.predicate(invariant.Node, "invariant "+invariant.Name))
	}
	b.add("}")
	b.blank()
	b.add("// Keep refuses a command whose events break an invariant: the first in the order of the model, and one the")
	b.add("// command is allowed to leave broken only when it held before them.")
	b.add("func (s %s) Keep(command string, events []%s, allowed ...string) error {", p.state, p.event)
	b.add("\tafter := s")
	b.add("\tfor _, event := range events {")
	b.add("\t\tafter.Evolve(event)")
	b.add("\t}")
	b.add("\tif name, broken := feel.Broken(%s, s, after, allowed...); broken {", list)
	b.add("\t\treturn esdm.InvariantViolationOf(command, name)")
	b.add("\t}")
	b.add("\treturn nil")
	b.add("}")
	b.blank()
}

// kept is the call of Keep in the decider of a command; a create has no state before it that could be broken.
func (p *aggregatePlan) kept(command *model.Command) string {
	if !p.isJudged(command) {
		return ""
	}
	args := []string{strconv.Quote(command.Name), "events"}
	if command.Lifecycle != model.Create {
		for _, name := range command.AllowedWhileBroken {
			args = append(args, strconv.Quote(name))
		}
	}
	return fmt.Sprintf("state.Keep(%s)", strings.Join(args, ", "))
}

// refusal is what refuses the command of a rejection scenario, as the model decides it in memory: the kind of the
// DomainError and the field that names its cause. A scenario the model does not refuse expects a refusal of any kind.
func (p *aggregatePlan) refusal(s *model.Scenario) (kind, field, value string) {
	m := machine.New(p.ctx.app.model, p.aggregate)
	var given []machine.Event
	for _, example := range s.Given {
		if e := p.aggregate.Event(example.Event); e != nil {
			given = append(given, machine.Event{Type: e.Type, Data: example.Data})
		}
	}
	state, err := m.Fold(p.scenarioID(s), given)
	if err != nil {
		return "", "", ""
	}
	_, err = m.Decide(state, s.CommandName, s.CommandData)
	var refused *pure.APIError
	if !errors.As(err, &refused) {
		p.ctx.app.note("scenario %q: the model does not refuse its command, so its test asks for any refusal", s.Name)
		return "", "", ""
	}
	kind, _ = refused.Details.At("errorCode").(string)
	switch kind {
	case "ILLEGAL_TRANSITION":
		value = ""
		if state.Status != nil {
			value = *state.Status
		}
		return kind, "State", value
	case "GUARD_VIOLATION":
		return kind, "Guard", p.aggregate.StateMachine.AdmitFor(s.CommandName).When
	case "INVARIANT_VIOLATION":
		value, _ = refused.Details.At("invariant").(string)
		return kind, "Invariant", value
	}
	return kind, "", ""
}

// withoutUnusedFeel leaves out the FEEL runtime of an app whose code does not import it.
func (a *app) withoutUnusedFeel(project *Project) {
	use := strconv.Quote(a.module + "/feel")
	for path, text := range project.Files {
		if !strings.HasPrefix(path, "feel/") && strings.Contains(text, use) {
			return
		}
	}
	for path := range project.Files {
		if strings.HasPrefix(path, "feel/") {
			delete(project.Files, path)
		}
	}
}
