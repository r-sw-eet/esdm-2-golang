package emit

import (
	"strconv"
	"strings"

	"github.com/r-sw-eet/esdm-2-golang/internal/model"
)

// contextPlan is one bounded context as a Go package: the names of everything in it, given out once.
type contextPlan struct {
	app        *app
	context    *model.BoundedContext
	pkg        string
	aggregates []*aggregatePlan
	readModels []*readModelPlan
	queries    []*queryPlan
	taken      map[string]bool
	// eventHome holds the helpers of the events, commandHome those of the commands and the routes.
	eventHome, commandHome *aggregatePlan
}

// claim is the first of the names nothing in the package has yet, else the last one with a number.
func (c *contextPlan) claim(names ...string) string {
	for _, name := range names {
		if !c.taken[name] {
			c.taken[name] = true
			return name
		}
	}
	last := names[len(names)-1]
	for i := 2; ; i++ {
		name := last + strconv.Itoa(i)
		if !c.taken[name] {
			c.taken[name] = true
			return name
		}
	}
}

// aggregatePlan is one aggregate in its own file.
type aggregatePlan struct {
	ctx       *contextPlan
	aggregate *model.Aggregate
	file      string
	name      string
	// The Go names of the aggregate's types and functions.
	event, state, decode, fold, subject, mutate, answered string
	events                                                map[string]string
	commands                                              []*commandPlan
}

// commandPlan is a command the emitter runs: one whose first event is on its aggregate.
type commandPlan struct {
	command                                    *model.Command
	name, decide, accept, run, execute, schema string
}

type readModelPlan struct {
	readModel           *model.ReadModel
	name, project, rows string
}

type queryPlan struct {
	query           *model.Query
	readModel       *readModelPlan
	name, params    string
	lookup          string
	hasLookup, list bool
}

func (a *app) plan(context *model.BoundedContext, packages map[string]bool) *contextPlan {
	c := &contextPlan{app: a, context: context, taken: map[string]bool{}}
	c.pkg = packageName(context.Name)
	for packages[c.pkg] {
		c.pkg += "x"
	}
	packages[c.pkg] = true
	for _, helper := range []string{"payload", "stated", "schema", "text", "execute", "accepted", "reacted", "given", "assertEvent", "orDefault", "id", "Routes", "ReadRoutes", "EventSchemas"} {
		c.taken[helper] = true
	}
	var kept []*model.Aggregate
	for i := range context.Aggregates {
		kept = append(kept, &context.Aggregates[i])
	}
	multi := len(kept) > 1
	files := map[string]bool{"read.go": true}
	for _, aggregate := range kept {
		name := exported(aggregate.Name)
		p := &aggregatePlan{ctx: c, aggregate: aggregate, name: name, events: map[string]string{}}
		p.file = strings.ToLower(model.Snake(aggregate.Name))
		for files[p.file+".go"] || strings.HasSuffix(p.file, "_test") {
			p.file += "_aggregate"
		}
		files[p.file+".go"] = true
		p.event = c.claim(name+"Event", name+"AggregateEvent")
		p.state = c.claim(name+"State", name+"AggregateState")
		p.decode = c.claim("Decode"+name, "Decode"+name+"Event")
		suffix := ""
		if multi {
			suffix = name
		}
		p.fold = c.claim("Fold"+suffix, "Fold"+name+"State")
		p.subject = c.claim("Subject"+suffix, "Subject"+name+"Instance")
		p.mutate = c.claim("mutate"+suffix, "mutate"+name+"Instance")
		p.answered = c.claim("answered"+suffix, "answered"+name+"Instance")
		for _, event := range aggregate.Events {
			p.events[event.Name] = c.claim(exported(event.Name), name+exported(event.Name))
		}
		c.aggregates = append(c.aggregates, p)
	}
	for _, p := range c.aggregates {
		for i := range p.aggregate.Commands {
			command := &p.aggregate.Commands[i]
			primary, ok := command.PrimaryEvent()
			if !ok || p.aggregate.Event(primary) == nil {
				a.note("command %q: its first event is not one of %q, so it has no route", command.Name, p.aggregate.Name)
				continue
			}
			name := c.claim(exported(command.Name), exported(command.Name)+"Command")
			cp := &commandPlan{command: command, name: name}
			cp.decide = c.claim("Decide"+name, "Decide"+name+"Command")
			cp.accept = c.claim("Accept"+name, "Accept"+name+"Command")
			cp.run = c.claim("Run"+name, "Run"+name+"Command")
			cp.execute = c.claim("execute"+name, "execute"+name+"Command")
			cp.schema = c.claim(local(command.Name)+"Schema", local(command.Name)+"CommandSchema")
			p.commands = append(p.commands, cp)
		}
		if c.eventHome == nil {
			c.eventHome = p
		}
		if c.commandHome == nil && len(p.commands) > 0 {
			c.commandHome = p
		}
	}
	for i := range context.ReadModels {
		rm := &context.ReadModels[i]
		name := c.claim(exported(rm.Name), exported(rm.Name)+"ReadModel")
		c.readModels = append(c.readModels, &readModelPlan{readModel: rm, name: name,
			project: c.claim("Project"+name, "Project"+name+"Rows"), rows: c.claim("Key"+name, "Key"+name+"Rows")})
	}
	for i := range context.Queries {
		q := &context.Queries[i]
		var rm *readModelPlan
		for _, r := range c.readModels {
			if r.readModel.Name == q.ReadModel {
				rm = r
			}
		}
		if rm == nil {
			continue
		}
		qp := &queryPlan{query: q, readModel: rm, list: q.IsList}
		qp.name = c.claim("Query"+exported(q.Name), "Query"+exported(q.Name)+"Rows")
		qp.params = c.claim(local(q.Name)+"Params", local(q.Name)+"QueryParams")
		c.queries = append(c.queries, qp)
	}
	return c
}

// files are the Go files of the context, by their path in the app.
func (c *contextPlan) files() (map[string]string, error) {
	out := map[string]string{}
	for _, p := range c.aggregates {
		out[c.pkg+"/"+p.file+".go"] = p.source()
		if test, ok := p.tests(); ok {
			out[c.pkg+"/"+p.file+"_test.go"] = test
		}
	}
	if len(c.readModels) > 0 || len(c.queries) > 0 {
		out[c.pkg+"/read.go"] = c.readSource()
	}
	return out, nil
}

// doc is the package comment, on the first file of the package.
func (c *contextPlan) doc() string {
	switch len(c.aggregates) {
	case 0:
		return "its read models and queries"
	case 1:
		return "the aggregate " + c.aggregates[0].aggregate.Name + " and its commands"
	}
	var names []string
	for _, p := range c.aggregates {
		names = append(names, p.aggregate.Name)
	}
	return "the aggregates " + strings.Join(names, ", ") + " and their commands"
}
