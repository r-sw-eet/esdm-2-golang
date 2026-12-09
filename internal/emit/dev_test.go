package emit_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/r-sw-eet/esdm-2-golang/internal/model/modeltest"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// The catalog of 1003 is the file the app embeds and serves verbatim at GET /_dev/catalog, so these read it as
// generated; dev_live_test.go asks the running apps.

// catalogOf is the parsed catalog.json of an app generated from a model folder.
func catalogOf(t *testing.T, dir, target string) *pure.Object {
	t.Helper()
	run := generate(t, dir, target)
	if run.code != 0 {
		t.Fatalf("generate: %s", strings.Join(run.lines, "\n"))
	}
	raw, err := os.ReadFile(filepath.Join(run.dir, "catalog.json"))
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := pure.ParseJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	return parsed.(*pure.Object)
}

// named is the entry of a catalog list with this name, nil without one.
func named(list any, name string) *pure.Object {
	items, _ := list.([]any)
	for _, item := range items {
		if o, ok := item.(*pure.Object); ok && o.At("name") == name {
			return o
		}
	}
	return nil
}

// inContexts is the named entry of a list of any context of a catalog.
func inContexts(catalog *pure.Object, list, name string) *pure.Object {
	contexts, _ := catalog.At("contexts").([]any)
	for _, raw := range contexts {
		if found := named(raw.(*pure.Object).At(list), name); found != nil {
			return found
		}
	}
	return nil
}

func sameCatalogJSON(t *testing.T, what string, got any, want string) {
	t.Helper()
	expected, err := pure.ParseJSON([]byte(want))
	if err != nil {
		t.Fatal(err)
	}
	if !pure.Same(got, expected) {
		t.Errorf("%s:\n got  %s\n want %s", what, pure.Text(got), pure.Text(expected))
	}
}

// blueprint-test: P1003.guard-hints-are-in-the-catalog
func TestGuardHintsAreInTheCatalog(t *testing.T) {
	dir := modeltest.Copy(t, "library", nil)
	for _, target := range []string{"golang-eventsourcingdb", "golang-postgres"} {
		catalog := catalogOf(t, dir, target)
		sameCatalogJSON(t, target+" renew-loan guard", inContexts(catalog, "commands", "renew-loan").At("guard"),
			`{"from": ["on-loan", "reminded"], "when": "heldFor = \"\""}`)
		hold := inContexts(catalog, "commands", "place-hold")
		sameCatalogJSON(t, target+" place-hold heldFor", named(hold.At("fields"), "heldFor"),
			`{"name": "heldFor", "type": "string", "feel": {"temporal": null, "values": [""], "rules": ["heldFor = \"\""]}}`)
	}
}

// blueprint-test: P1003-2.catalog-has-the-state-machine
func TestCatalogHasTheStateMachine(t *testing.T) {
	dir := modeltest.Copy(t, "library", nil)
	for _, target := range []string{"golang-eventsourcingdb", "golang-postgres"} {
		fines := inContexts(catalogOf(t, dir, target), "readModels", "fines")
		sameCatalogJSON(t, target+" fines", fines.At("stateMachine"), `{"statusColumn": "status", "initial": "outstanding",
			"states": [{"name": "outstanding", "final": false}, {"name": "paid", "final": true}, {"name": "waived", "final": true}],
			"admits": [{"command": "pay-fine", "from": ["outstanding"], "when": "amount > 0", "to": "paid"},
				{"command": "waive-fine", "from": ["outstanding"], "when": null, "to": "waived"}]}`)
	}
}

// blueprint-test: R9-10.catalog-has-the-shape-of-the-proposal
func TestCatalogHasTheShapeOfTheProposal(t *testing.T) {
	dir := modeltest.Copy(t, "0009-search-index", nil)
	for _, target := range []string{"golang-eventsourcingdb", "golang-postgres"} {
		catalog := catalogOf(t, dir, target)
		context := catalog.At("contexts").([]any)[0].(*pure.Object)
		queries := context.At("queries").([]any)
		sameCatalogJSON(t, target+" find-companies", queries[0].(*pure.Object).At("search"), `{
			"fields": [{"name": "name", "weight": 3}, {"name": "branchTitles", "weight": 1.5}, {"name": "city", "weight": 1},
				{"name": "description", "weight": 1}],
			"settings": {"search-prefix": 3, "search-typos": [5, 9], "search-second-spelling": true, "search-synonyms": [],
				"search-stemming": "off", "search-prefixes": null},
			"facets": ["district", "branchCodes"], "near": true}`)
		sameCatalogJSON(t, target+" find-companies-tuned", queries[1].(*pure.Object).At("search").(*pure.Object).At("settings"), `{
			"search-prefix": 4, "search-typos": [4, 8], "search-second-spelling": false,
			"search-synonyms": [["zerspanung", ["fraesen", "drehen"]]], "search-stemming": "light", "search-prefixes": ["branchTitles"]}`)
		var lists []any
		for _, raw := range context.At("readModels").([]any) {
			rm := raw.(*pure.Object)
			keys := []any{}
			for _, column := range rm.At("columns").([]any) {
				if c := column.(*pure.Object); c.At("identity") == true {
					keys = append(keys, c.At("name"))
				}
			}
			lists = append(lists, []any{rm.At("listPath"), keys})
		}
		sameCatalogJSON(t, target+" list paths and keys", lists, `[["/listing/find-companies", ["id"]], ["/listing/find-companies-tuned", ["id"]]]`)
	}
}
