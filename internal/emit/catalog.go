package emit

import (
	"slices"

	"github.com/r-sw-eet/esdm-2-golang/internal/model"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// catalog is the 1003 model catalog the domain console reads from `GET /_dev/catalog`.
func (a *app) catalog() string {
	var contexts []any
	for _, c := range a.contexts {
		base := "/" + c.context.Name
		commands := []any{}
		for _, p := range c.aggregates {
			hints := feelHints(p.aggregate)
			for _, cp := range p.commands {
				command := cp.command
				fields := []any{}
				for _, f := range command.Data.Fields {
					var hint any
					if h, ok := hints[f.Name]; ok {
						hint = h
					}
					fields = append(fields, pure.NewObject("name", key(f.Name), "type", f.JSONType, "feel", hint))
				}
				var guard any
				if machine := p.aggregate.StateMachine; machine != nil {
					if admit := machine.AdmitFor(command.Name); admit != nil && (len(admit.From) > 0 || admit.HasWhen) {
						guard = pure.NewObject("from", texts(admit.From), "when", optional(admit.When, admit.HasWhen))
					}
				}
				commands = append(commands, pure.NewObject("name", command.Name, "lifecycle", command.Lifecycle.String(),
					"path", base+"/"+command.Name, "fields", fields, "guard", guard))
			}
		}
		queries := []any{}
		for _, q := range c.context.Queries {
			kind := "get"
			if q.IsList {
				kind = "list"
			}
			entry := pure.NewObject("name", q.Name, "path", base+"/"+q.Name, "kind", kind,
				"params", parameterDetails(paramsObject(&q)), "readModel", q.ReadModel)
			if search := searchPart(&q, c.context.ReadModel(q.ReadModel)); search != nil {
				entry.Set("search", search)
			}
			queries = append(queries, entry)
		}
		readModels := []any{}
		for _, rm := range c.context.ReadModels {
			columns := []any{}
			for _, column := range rm.Columns.Fields {
				columns = append(columns, pure.NewObject("name", key(column.Name), "type", column.JSONType, "identity", column.Name == rm.Key()))
			}
			var listPath any
			for _, q := range c.context.Queries {
				needs := slices.ContainsFunc(q.Parameters.Fields, func(f model.Field) bool { return f.Required && !f.HasDefault })
				if q.ReadModel == rm.Name && q.IsList && !needs {
					listPath = base + "/" + q.Name
					break
				}
			}
			var stateMachine any
			if rm.Columns.Has("status") {
				for _, projection := range rm.Projections {
					aggregate := c.context.Aggregate(projection.Aggregate)
					if aggregate == nil {
						continue
					}
					if machine := aggregate.StateMachine; machine != nil {
						admits := []any{}
						for _, admit := range machine.Admits {
							var to any
							if command := aggregate.Command(admit.Command); command != nil {
								if primary, ok := command.PrimaryEvent(); ok {
									if target, ok := machine.TransitionTarget(primary); ok {
										to = target
									}
								}
							}
							admits = append(admits, pure.NewObject("command", admit.Command, "from", texts(admit.From),
								"when", optional(admit.When, admit.HasWhen), "to", to))
						}
						states := []any{}
						for _, s := range machine.States {
							states = append(states, pure.NewObject("name", s.Name, "final", s.Final))
						}
						stateMachine = pure.NewObject("statusColumn", "status", "initial", machine.Initial, "states", states, "admits", admits)
					}
					break
				}
			}
			readModels = append(readModels, pure.NewObject("name", rm.Name, "columns", columns, "listPath", listPath, "stateMachine", stateMachine))
		}
		contexts = append(contexts, pure.NewObject("name", c.context.Name, "commands", commands, "queries", queries, "readModels", readModels))
	}
	policies := []any{}
	for _, p := range a.model.Policies {
		policies = append(policies, p.Name)
	}
	if contexts == nil {
		contexts = []any{}
	}
	catalog := pure.NewObject("domain", a.model.Domain, "contexts", contexts, "policies", policies)
	if a.externalActive() {
		catalog.Set("externalSystems", a.externalCatalog())
	}
	return pretty(catalog)
}

// parameterDetails are the parameters of a query with their `type`, `required`, `default`, `maximum` and `enum` (0008).
func parameterDetails(schema *pure.Object) []any {
	required, _ := schema.At("required").([]any)
	properties, _ := schema.At("properties").(*pure.Object)
	out := []any{}
	for _, name := range properties.Keys() {
		def, _ := properties.At(name).(*pure.Object)
		entry := pure.NewObject("name", name, "type", def.At("type"), "required", slices.Contains(required, any(name)))
		for _, detail := range []string{"default", "maximum", "enum"} {
			entry.Set(detail, def.At(detail))
		}
		out = append(out, entry)
	}
	return out
}

func texts(list []string) []any {
	out := []any{}
	for _, s := range list {
		out = append(out, s)
	}
	return out
}

func optional(text string, present bool) any {
	if present {
		return text
	}
	return nil
}
