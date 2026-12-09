package emit_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/r-sw-eet/esdm-2-golang/internal/model/modeltest"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// The console hints of the library's guards, as the Rust generator writes them into catalog.json for this model.
func TestCatalogFeelHints(t *testing.T) {
	dir := modeltest.Copy(t, "library", []any{
		pure.NewObject("file", "model/fine.statemachine.yaml", "from", "when: amount > 0", "to", `when: "amount > 0 and paidOn <= today() or amount in [1, 3]"`),
	})
	run := generate(t, dir, "golang-eventsourcingdb", "--skip-lint")
	text, err := os.ReadFile(filepath.Join(run.dir, "catalog.json"))
	if err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(run.lines, "\n"))
	}
	catalog, err := pure.ParseJSON(text)
	if err != nil {
		t.Fatal(err)
	}
	var hints []string
	for _, c := range catalog.(*pure.Object).At("contexts").([]any) {
		for _, command := range c.(*pure.Object).At("commands").([]any) {
			for _, field := range command.(*pure.Object).At("fields").([]any) {
				f := field.(*pure.Object)
				if f.At("feel") != nil {
					text := strings.NewReplacer(`\u003c`, "<", `\u003e`, ">", `\u0026`, "&").Replace(pure.Text(f))
					hints = append(hints, command.(*pure.Object).At("name").(string)+" "+text)
				}
			}
		}
	}
	want := []string{
		`place-hold {"name":"heldFor","type":"string","feel":{"temporal":null,"values":[""],"rules":["heldFor = \"\""]}}`,
		`charge-fine {"name":"amount","type":"integer","feel":{"temporal":null,"values":["0","1","3"],"rules":["amount > 0 and paidOn <= today() or amount in [1, 3]"]}}`,
		`pay-fine {"name":"paidOn","type":"string","feel":{"temporal":"date","values":[],"rules":["amount > 0 and paidOn <= today() or amount in [1, 3]"]}}`,
	}
	if strings.Join(hints, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(hints, "\n"), strings.Join(want, "\n"))
	}
}
