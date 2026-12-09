package emit

// mainView is what main.go.tmpl reads.
type mainView struct {
	App, Module, Source string
	Contexts            []mainContext
	Subscriptions       []mainSubscription
	ReadModels          []string
	Projections         []mainProjection
	// The reactions: the packages that hold them, the policies and process managers with their tasks.
	Imports   []string
	Policies  []mainPolicy
	Processes []mainProcess
	// Handlers are the event handlers of the external systems (0010), Inbound the function of their routes.
	Handlers []mainPolicy
	Inbound  string
}

type mainContext struct {
	Package                    string
	Events, Routes, ReadRoutes bool
}

type mainSubscription struct {
	ID, Legacy, Start string
}

type mainProjection struct {
	ID, Project, Key string
}

// mainFile is main.go: the app's settings, its subscriptions and read models, its worker and its routes.
func (a *app) mainFile() (string, error) {
	view := mainView{App: a.name, Module: a.module, Source: a.source}
	for _, c := range a.contexts {
		mc := mainContext{Package: c.pkg, Events: c.eventHome != nil, Routes: c.commandHome != nil, ReadRoutes: len(c.queries) > 0}
		if c.eventHome != nil || len(c.readModels) > 0 || len(c.queries) > 0 {
			view.Contexts = append(view.Contexts, mc)
		}
		for _, rp := range c.readModels {
			rm := rp.readModel
			view.Subscriptions = append(view.Subscriptions, mainSubscription{ID: subscriptionID(rm), Legacy: c.context.Name + "." + rm.Name, Start: "Beginning"})
			view.ReadModels = append(view.ReadModels, c.pkg+"."+rp.name)
			view.Projections = append(view.Projections, mainProjection{ID: subscriptionID(rm), Project: c.pkg + "." + rp.project, Key: c.pkg + "." + rp.rows})
		}
	}
	a.reactionMain(&view)
	a.externalMain(&view)
	return render("main.go.tmpl", view)
}
