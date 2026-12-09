// Package emit turns a resolved model into the files of a Go app on one event store: the runtime files as they are,
// and the model's own code from templates, formatted by gofmt.
package emit

import (
	"bytes"
	"embed"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"text/template"

	"github.com/r-sw-eet/esdm-2-golang/internal/model"
	"github.com/r-sw-eet/esdm-2-golang/internal/model/gates"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
	"github.com/r-sw-eet/esdm-2-golang/runtime"
)

//go:embed templates
var templates embed.FS

var funcs = template.FuncMap{
	"quote": strconv.Quote,
	"join":  strings.Join,
}

func render(name string, data any) (string, error) {
	t, err := template.New(name).Funcs(funcs).ParseFS(templates, "templates/"+name)
	if err != nil {
		return "", err
	}
	var out bytes.Buffer
	if err := t.Execute(&out, data); err != nil {
		return "", err
	}
	return out.String(), nil
}

// Options are what the config adds to the model: `options` of esdmgen.yaml and the BPMN source of the app folder.
type Options struct {
	Config     *pure.Object
	BpmnSource string
	Wiring     *gates.Wiring
}

func (o Options) text(key string) string {
	text, _ := o.Config.At(key).(string)
	return text
}

// app is what every emitted file of one app shares.
type app struct {
	model    *model.Model
	target   Target
	name     string
	module   string
	source   string
	contexts []*contextPlan
	notes    []string
	reacting *reactionPlan
	wiring   *gates.Wiring
	external *externalPlan
}

func (a *app) note(format string, args ...any) {
	if note := fmt.Sprintf(format, args...); !slices.Contains(a.notes, note) {
		a.notes = append(a.notes, note)
	}
}

// moduleName is the module path of the app: its name where Go allows it.
func moduleName(name string) string {
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteRune('-')
		}
	}
	if out := strings.Trim(b.String(), "-."); out != "" {
		return out
	}
	return "app"
}

// Emit is the app of a model on a target, and the notes on what of the model it does not emit yet.
func Emit(m *model.Model, target Target, options Options) (*Project, []string, error) {
	a := &app{model: m, target: target, name: options.text("appName"), wiring: options.Wiring}
	if a.name == "" {
		a.name = m.Domain
	}
	a.module = moduleName(a.name)
	a.source = strconv.Quote(options.text("source"))
	if options.text("source") == "" {
		a.source = strconv.Quote("https://esdm-extensions.io/" + m.Domain)
		if m.Domain == a.name {
			a.source = `"https://esdm-extensions.io/"+appName`
		}
	}
	project := &Project{}
	files, err := runtime.Files(target.Store, a.module)
	if err != nil {
		return nil, nil, err
	}
	for path, text := range files {
		project.add(path, text)
	}
	extra, err := a.queryRuntime()
	if err != nil {
		return nil, nil, err
	}
	for path, text := range extra {
		project.add(path, text)
	}
	seen := map[string]bool{}
	for i := range m.BoundedContexts {
		plan := a.plan(&m.BoundedContexts[i], seen)
		a.contexts = append(a.contexts, plan)
		emitted, err := plan.files()
		if err != nil {
			return nil, nil, err
		}
		for path, text := range emitted {
			formatted, err := gofmt(path, text)
			if err != nil {
				return nil, nil, err
			}
			project.add(path, formatted)
		}
	}
	if err := a.reactions(project); err != nil {
		return nil, nil, err
	}
	if err := a.boundaryFiles(project); err != nil {
		return nil, nil, err
	}
	if err := a.externals(project); err != nil {
		return nil, nil, err
	}
	main, err := a.mainFile()
	if err != nil {
		return nil, nil, err
	}
	if main, err = gofmt("main.go", main); err != nil {
		return nil, nil, err
	}
	project.add("main.go", main)
	data := map[string]string{"App": a.name, "Wiring": a.composeWiring()}
	compose, err := render("compose."+target.Store+".yaml.tmpl", data)
	if err != nil {
		return nil, nil, err
	}
	project.add("compose.yaml", compose)
	override, err := render("compose.override."+target.Store+".yaml.tmpl", data)
	if err != nil {
		return nil, nil, err
	}
	project.add("compose.override.yaml", override)
	env, err := render("env."+target.Store+".tmpl", data)
	if err != nil {
		return nil, nil, err
	}
	project.add(".env.example", env)
	project.add("catalog.json", a.catalog())
	project.add("bpmn.xml", options.BpmnSource)
	modules, err := a.modules()
	if err != nil {
		return nil, nil, err
	}
	project.add("modules.json", modules)
	a.withoutUnusedFeel(project)
	return project, a.notes, nil
}
