package gates

import (
	"fmt"
	"slices"

	"github.com/r-sw-eet/esdm-2-golang/internal/feel"
	"github.com/r-sw-eet/esdm-2-golang/internal/model"
)

// Conventional is the event field that the default convention gives a command field.
func Conventional(aggregate *model.Aggregate, event *model.Event, name string) *model.Field {
	if !aggregate.Free && name == model.Camel(aggregate.Name)+"Id" {
		return event.Data.Field(aggregate.IdentityField)
	}
	return event.Data.Field(name)
}

func needsValue(f *model.Field) bool { return f.Required && !f.HasDefault }

type handled struct {
	aggregate *model.Aggregate
	event     *model.Event
}

// policies: what a policy handles and sends exists, and something fills every field that a command needs (0005).
func policies(policy *model.Policy, m *model.Model) model.Findings {
	var errors []string
	at := func(code, message string) string {
		return fmt.Sprintf(`0005 %s: policy "%s": %s`, code, policy.Name, message)
	}
	var handles []handled
	for _, r := range policy.Handles {
		a, e := m.Aggregate(r.BoundedContext, r.Aggregate), m.Event(r)
		if a == nil || e == nil {
			errors = append(errors, at("E7", fmt.Sprintf(`the event "%s" of "%s" does not exist`, r.Event, r.BoundedContext)))
			continue
		}
		handles = append(handles, handled{a, e})
	}
	var emits []*model.Command
	for _, r := range policy.Emits {
		c := m.Command(r)
		if c == nil {
			errors = append(errors, at("E7", fmt.Sprintf(`the command "%s" of "%s" does not exist`, r.Command, r.BoundedContext)))
			continue
		}
		emits = append(emits, c)
	}

	var scopes []*feel.Names
	for _, h := range handles {
		scopes = append(scopes, NamesOf(&h.event.Data))
	}
	switch {
	case policy.Mapping == "":
		for _, h := range handles {
			for _, command := range emits {
				for i := range command.Data.Fields {
					field := &command.Data.Fields[i]
					given := Conventional(h.aggregate, h.event, field.Name)
					if given == nil {
						if needsValue(field) {
							errors = append(errors, at("E2", fmt.Sprintf(`nothing fills "%s" of "%s" when "%s" happens`, field.Name, command.Name, h.event.Name)))
						}
						continue
					}
					if other := feel.Mismatch(SchemaType(given.Schema), SchemaType(field.Schema)); other != "" {
						errors = append(errors, at("E3", fmt.Sprintf(`"%s" of "%s" %s, as "%s" of "%s" is`, given.Name, h.event.Name, other, field.Name, command.Name)))
					}
				}
			}
		}
	case len(policy.Emits) > 1:
		errors = append(errors, at("E5", fmt.Sprintf("a mapping fits one command, the policy sends %d", len(policy.Emits))))
	case len(emits) == 1:
		command := emits[0]
		mapping, err := feel.ParseMapping(policy.Mapping)
		if err != nil {
			errors = append(errors, at("E4", err.Error()))
			break
		}
		for _, entry := range mapping.Entries {
			if !command.Data.Has(entry.Key) {
				errors = append(errors, at("E1", fmt.Sprintf(`"%s" is not a field of the command "%s"`, entry.Key, command.Name)))
			}
		}
		target := NamesOf(&command.Data)
		var found []string
		for _, scope := range append(slices.Clone(scopes), feel.CommonNames(scopes)) {
			found = append(found, messages(feel.CheckMapping(mapping, scope, target))...)
		}
		for _, message := range unique(found) {
			errors = append(errors, at("E3", message))
		}
		if len(mapping.Entries) > 0 {
			for i := range command.Data.Fields {
				field := &command.Data.Fields[i]
				if _, named := mapping.Get(field.Name); needsValue(field) && !named {
					errors = append(errors, at("E2", fmt.Sprintf(`the mapping does not fill "%s", which "%s" requires`, field.Name, command.Name)))
				}
			}
		}
	}
	found, _ := rules(fmt.Sprintf(`policy "%s"`, policy.Name), "constraint", policy.Constraints, scopes)
	return model.Findings{Errors: append(errors, found.Errors...), Warnings: found.Warnings}
}
