package emit

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/r-sw-eet/esdm-2-golang/internal/model"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// collection is the MongoDB collection of a read model's rows.
func collection(rm *model.ReadModel) string { return "rm_" + model.Snake(rm.Name) }

// subscriptionID is the 1001 id of a read model's subscription.
func subscriptionID(rm *model.ReadModel) string { return strings.ReplaceAll(rm.Name, "-", "_") + "_1" }

// projectedEvents are the events a read model takes: its projections, else every event of the context.
func (c *contextPlan) projectedEvents(rm *model.ReadModel) []*model.Event {
	m := c.app.model
	var out []*model.Event
	if len(rm.Projections) == 0 {
		for i := range c.context.Aggregates {
			for j := range c.context.Aggregates[i].Events {
				out = append(out, &c.context.Aggregates[i].Events[j])
			}
		}
		return out
	}
	for _, p := range rm.Projections {
		if e := m.Event(model.EventRef{BoundedContext: p.BoundedContext, Aggregate: p.Aggregate, Event: p.Event}); e != nil {
			out = append(out, e)
		}
	}
	return out
}

// inserts tells the anchor, the first create or else the first event, which inserts its row; so does every free create.
func (c *contextPlan) inserts(events []*model.Event, e *model.Event) bool {
	var anchor *model.Event
	for _, candidate := range events {
		if candidate.Lifecycle == model.Create {
			anchor = candidate
			break
		}
	}
	if anchor == nil && len(events) > 0 {
		anchor = events[0]
	}
	free := false
	if a := c.app.model.Aggregate(e.BoundedContext, e.Aggregate); a != nil {
		free = a.Free
	}
	return anchor == e || e.Lifecycle == model.Create && free
}

// deletes tells whether an event removes rows of the read model.
func (c *contextPlan) deletes(rm *model.ReadModel) bool {
	events := c.projectedEvents(rm)
	for _, e := range events {
		if e.Lifecycle == model.Delete && !c.inserts(events, e) {
			return true
		}
	}
	return false
}

// rowKey is the payload field that names the row an event writes: the row key, else the event's identity.
func (c *contextPlan) rowKey(rm *model.ReadModel, e *model.Event) (row, identity string) {
	pk := rm.Key()
	identity = pk
	if a := c.app.model.Aggregate(e.BoundedContext, e.Aggregate); a != nil {
		identity = a.IdentityField
	}
	if e.Data.Has(pk) {
		return pk, identity
	}
	return identity, identity
}

// arm is what one event does to a read model: insert, update or delete its row.
func (c *contextPlan) arm(rp *readModelPlan, derived string, e *model.Event, inserts bool, position string) []string {
	rm := rp.readModel
	row, identity := c.rowKey(rm, e)
	keyExpr := fmt.Sprintf("p.At(%q)", key(row))
	target := fmt.Sprintf("ctx, db, %s, esdm.ToBSON(%s)", rp.name, keyExpr)
	write := "esdm."
	if derived != "" {
		target = fmt.Sprintf("ctx, db, esdm.ToBSON(%s)", keyExpr)
		write = derived + "."
	}
	if !inserts && e.Lifecycle == model.Delete {
		return []string{fmt.Sprintf("return %sDelete(%s, %s)", write, target, position)}
	}
	if inserts {
		var pairs []string
		for i := range rm.Columns.Fields {
			column := &rm.Columns.Fields[i]
			var value string
			switch source := e.Data.Field(column.Name); {
			case column.Name == rm.Key():
				value = keyExpr
			case column.Name == identity:
				value = fmt.Sprintf("p.At(%q)", key(identity))
			case source != nil && source.Required:
				value = fmt.Sprintf("p.At(%q)", key(column.Name))
			case source != nil:
				value = fmt.Sprintf("orDefault(p, %q, %s)", key(column.Name), literal(rowDefault(column)))
			default:
				value = literal(rowDefault(column))
			}
			pairs = append(pairs, fmt.Sprintf("%q, %s", key(column.Name), value))
		}
		return []string{
			fmt.Sprintf("row := esdm.NewObject(%s)", strings.Join(pairs, ", ")),
			fmt.Sprintf("return %sUpsert(%s, row, %s)", write, target, position),
		}
	}
	var changed []string
	for i := range e.Data.Fields {
		f := &e.Data.Fields[i]
		if f.Name != identity && f.Name != rm.Key() && rm.Columns.Has(f.Name) {
			changed = append(changed, fmt.Sprintf("%q", key(f.Name)))
		}
	}
	if len(changed) == 0 {
		return nil
	}
	return []string{fmt.Sprintf("return %sUpdate(%s, esdm.Stated(p, %s), %s)", write, target, strings.Join(changed, ", "), position)}
}

func (c *contextPlan) projector(b *lines, rp *readModelPlan, derived string) {
	rm := rp.readModel
	b.add("// %s is the read model %s.", rp.name, rm.Name)
	b.add("var %s = &esdm.ReadModel{", rp.name)
	b.add("\tCollection: %q,", collection(rm))
	b.add("\tSubscription: %q,", subscriptionID(rm))
	var columns []string
	for _, column := range rm.Columns.Fields {
		columns = append(columns, fmt.Sprintf("%q", key(column.Name)))
	}
	b.add("\tColumns: []string{%s},", strings.Join(columns, ", "))
	if indexed := c.indexed(rm); len(indexed) > 0 {
		b.add("\tIndexed: %s,", stringList(indexed))
	}
	if c.deletes(rm) {
		b.add("\tDeletes: true,")
	}
	if derived != "" {
		b.add("\tDefinition: %q,", c.definition(rm))
	}
	b.add("}")
	b.blank()
	if derived != "" {
		b.WriteString(c.derivedSource(rp, derived))
	}
	events := c.projectedEvents(rm)
	type armOf struct {
		ty    string
		event *model.Event
	}
	var arms []armOf
	for _, e := range events {
		if slices.ContainsFunc(arms, func(a armOf) bool { return a.ty == e.Type }) {
			continue
		}
		if len(c.arm(rp, derived, e, c.inserts(events, e), "position")) > 0 {
			arms = append(arms, armOf{e.Type, e})
		}
	}
	b.add("// %s is the projection of %s.", rp.project, rm.Name)
	switch len(arms) {
	case 0:
		b.add("func %s(context.Context, *mongo.Database, esdm.StoredEvent) error {", rp.project)
	case 1:
		e := arms[0].event
		b.add("func %s(ctx context.Context, db *mongo.Database, event esdm.StoredEvent) error {", rp.project)
		b.add("\tp := event.PayloadObject()")
		b.add("\tif event.Type == %q {", e.Type)
		for _, line := range c.arm(rp, derived, e, c.inserts(events, e), "esdm.RowPosition(event)") {
			b.add("\t\t%s", line)
		}
		b.add("\t}")
	default:
		b.add("func %s(ctx context.Context, db *mongo.Database, event esdm.StoredEvent) error {", rp.project)
		b.add("\tp := event.PayloadObject()")
		b.add("\tposition := esdm.RowPosition(event)")
		b.add("\tswitch event.Type {")
		for _, arm := range arms {
			b.add("\tcase %q:", arm.ty)
			for _, line := range c.arm(rp, derived, arm.event, c.inserts(events, arm.event), "position") {
				b.add("\t\t%s", line)
			}
		}
		b.add("\t}")
	}
	b.add("\treturn nil")
	b.add("}")
	b.blank()
	// Every arm writes exactly the row its key names; the key function names the same one.
	type keyOf struct {
		field string
		types []string
	}
	var keys []keyOf
	for _, arm := range arms {
		field, _ := c.rowKey(rm, arm.event)
		i := slices.IndexFunc(keys, func(k keyOf) bool { return k.field == field })
		if i < 0 {
			keys = append(keys, keyOf{field: field})
			i = len(keys) - 1
		}
		keys[i].types = append(keys[i].types, fmt.Sprintf("%q", arm.ty))
	}
	b.add("// %s is the row an event of %s writes, nil for an event it does not take.", rp.rows, rm.Name)
	switch {
	case len(keys) == 0:
		b.add("func %s(esdm.StoredEvent) *string {", rp.rows)
	case len(keys) == 1 && len(keys[0].types) == 1:
		b.add("func %s(event esdm.StoredEvent) *string {", rp.rows)
		b.add("\tif event.Type == %s {", keys[0].types[0])
		b.add("\t\treturn esdm.RowKey(event.PayloadObject().At(%q))", key(keys[0].field))
		b.add("\t}")
	default:
		b.add("func %s(event esdm.StoredEvent) *string {", rp.rows)
		b.add("\tswitch event.Type {")
		for _, k := range keys {
			b.add("\tcase %s:", strings.Join(k.types, ", "))
			b.add("\t\treturn esdm.RowKey(event.PayloadObject().At(%q))", key(k.field))
		}
		b.add("\t}")
	}
	b.add("\treturn nil")
	b.add("}")
	b.blank()
}

func paramsSchema(q *model.Query) string { return compact(paramsObject(q)) }

// paramsObject is the schema a request of the query is checked against; a list query always pages.
func paramsObject(q *model.Query) *pure.Object {
	properties := pure.NewObject()
	required := []any{}
	for _, f := range q.Parameters.Fields {
		properties.Set(f.Name, pure.Clone(f.Schema))
		if f.Required {
			required = append(required, f.Name)
		}
	}
	if q.IsList {
		if !properties.Has("page") {
			properties.Set("page", pure.NewObject("type", "integer", "minimum", pure.Number(1), "default", pure.Number(1)))
		}
		if !properties.Has("pageSize") {
			properties.Set("pageSize", pure.NewObject("type", "integer", "minimum", pure.Number(1), "maximum", pure.Number(200), "default", pure.Number(50)))
		}
		if size, ok := properties.At("pageSize").(*pure.Object); ok && !size.Has("default") {
			size.Set("default", pure.Number(50))
		}
	}
	return pure.NewObject("properties", properties, "required", required)
}

func (c *contextPlan) query(b *lines, qp *queryPlan, derived string) {
	q := qp.query
	rm := qp.readModel.readModel
	rmName := qp.readModel.name
	constraints, err := constraintsOf(q, rm)
	if err != nil {
		c.app.note("%v: the query is emitted without its constraints", err)
		constraints = nil
	}
	values, orders := sortValues(q, rm)
	search := derived != "" && searchSpec(rm) != nil
	lookup := len(constraints) == 1 && strings.HasPrefix(constraints[0].name, "key lookup by ")
	if lookup {
		b.add("// %s is the query %s, a lookup by key.", qp.name, q.Name)
	} else {
		b.add("// %s is the query %s.", qp.name, q.Name)
	}
	b.add("func %s(ctx context.Context, db *mongo.Database, raw string) (*esdm.Object, *esdm.APIError) {", qp.name)
	p := "p"
	if len(constraints) == 0 && !q.IsList && !search {
		p = "_"
	}
	b.add("\t%s, refused := esdm.ParseParams(%q, %s, raw)", p, q.Name, qp.params)
	b.add("\tif refused != nil {")
	b.add("\t\treturn nil, refused")
	b.add("\t}")
	b.add("\tvar filters []esdm.Filter")
	for _, cc := range constraints {
		params := make([]string, len(cc.params))
		for i, name := range cc.params {
			params[i] = strconv.Quote(name)
		}
		if lookup {
			b.add("\tif esdm.Present(p, %s) {", strings.Join(params, ", "))
			b.add("\t\tfilters = append(filters, esdm.Filter{Filter: %s})", cc.filter)
			b.add("\t}")
			continue
		}
		fields := make([]string, len(cc.fields))
		for i, field := range cc.fields {
			fields[i] = key(field)
		}
		b.add("\t// %s", cc.name)
		b.add("\tif esdm.Present(%s) {", strings.Join(append([]string{"p"}, params...), ", "))
		b.add("\t\tfilters = append(filters, esdm.Filter{Fields: %s, Filter: %s})", stringList(fields), cc.filter)
		b.add("\t}")
	}
	rows := fmt.Sprintf("esdm.QueryModel(ctx, db, %s)", rmName)
	if c.app.usesQueryRuntime() {
		rows = fmt.Sprintf("esdm.RowsOf(ctx, db, %s)", rmName)
	}
	switch {
	case search:
		keys := ""
		if len(values) > 0 {
			b.add("\tvar keys []esdm.SortKey")
			b.add("\tswitch p.At(\"sort\") {")
			for _, value := range values {
				b.add("\tcase %q:", value)
				b.add("\t\tkeys = %s", sortKeys(orders[value]))
			}
			b.add("\t}")
			keys = ", Sort: keys"
		}
		facets := ""
		if found := facetsOf(q); len(found) > 0 {
			facets = ", Facets: " + stringList(found)
		}
		b.add("\tsearch := esdm.Search{Query: %q, Derived: %s, Params: p, Filters: filters%s%s}", q.Name, derived, facets, keys)
		b.add("\treturn search.Run(ctx, db)")
	case q.IsList && len(values) > 0:
		b.add("\tsort := esdm.Order()")
		b.add("\tswitch p.At(\"sort\") {")
		for _, value := range values {
			b.add("\tcase %q:", value)
			b.add("\t\tsort = %s", sortOrder(orders[value]))
		}
		b.add("\t}")
		b.add("\treturn esdm.RunList(%s, %s.Columns, filters, sort, p)", rows, rmName)
	case q.IsList:
		b.add("\treturn esdm.RunList(%s, %s.Columns, filters, esdm.Order(), p)", rows, rmName)
	default:
		b.add("\treturn esdm.One(%s, %s.Columns, filters)", rows, rmName)
	}
	b.add("}")
	b.blank()
}

// readSource is the read side of a context: every read model with its projection, and the queries over them.
func (c *contextPlan) readSource() string {
	var b lines
	needs := false
	derived := map[*readModelPlan]string{}
	for _, rp := range c.readModels {
		if len(c.sortedText(rp.readModel)) > 0 || searchSpec(rp.readModel) != nil {
			derived[rp] = c.claim(local(rp.readModel.Name)+"Derived", local(rp.readModel.Name)+"DerivedFields")
		}
	}
	for _, rp := range c.readModels {
		c.projector(&b, rp, derived[rp])
	}
	if strings.Contains(b.String(), "orDefault(") {
		needs = true
	}
	if needs {
		b.add("// orDefault is a field of the payload, or the default of its column where the event leaves it out.")
		b.add("func orDefault(p *esdm.Object, name string, fallback any) any {")
		b.add("\tif value := p.At(name); value != nil {")
		b.add("\t\treturn value")
		b.add("\t}")
		b.add("\treturn fallback")
		b.add("}")
		b.blank()
	}
	if len(c.queries) > 0 {
		if c.commandHome == nil {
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
		for _, qp := range c.queries {
			b.add("\t%s = schema(%s)", qp.params, rawString(paramsSchema(qp.query)))
		}
		b.add(")")
		b.blank()
		for _, qp := range c.queries {
			c.query(&b, qp, derived[qp.readModel])
		}
		b.add("// ReadRoutes are the queries of the context.")
		b.add("func ReadRoutes(mux *http.ServeMux, db *mongo.Database) {")
		b.add("\tget := func(path, message string, query func(context.Context, *mongo.Database, string) (*esdm.Object, *esdm.APIError)) {")
		b.add("\t\tmux.Handle(\"GET \"+path, esdm.QueryRoute(message, func(ctx context.Context, raw string) (*esdm.Object, *esdm.APIError) {")
		b.add("\t\t\treturn query(ctx, db, raw)")
		b.add("\t\t}))")
		b.add("\t}")
		for _, qp := range c.queries {
			b.add("\tget(%q, %q, %s)", "/"+c.context.Name+"/"+qp.query.Name, qp.query.Domain+"."+c.context.Name+"."+qp.query.Name, qp.name)
		}
		b.add("}")
	}
	body := strings.TrimRight(b.String(), "\n") + "\n"
	var head lines
	if len(c.aggregates) == 0 {
		head.add("// Package %s is the bounded context %s: %s.", c.pkg, c.context.Name, c.doc())
	}
	head.add("package %s", c.pkg)
	head.blank()
	return head.String() + imports(c.app.module, body) + body
}
