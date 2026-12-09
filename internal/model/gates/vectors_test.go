package gates_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/r-sw-eet/esdm-2-golang/internal/model/gates"
	"github.com/r-sw-eet/esdm-2-golang/internal/model/modeltest"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
	"github.com/r-sw-eet/esdm-2-golang/internal/vectors"
)

// told finds the line of a finding that holds every name.
func told(lines []string, head string, names []any) bool {
	return slices.ContainsFunc(lines, func(line string) bool {
		if !strings.HasPrefix(line, head) {
			return false
		}
		for _, n := range names {
			if !strings.Contains(line, n.(string)) {
				return false
			}
		}
		return true
	})
}

// blueprint-test: V.model-gates
func TestVModelGates(t *testing.T) {
	suite := vectors.Load(t, "model-gates", []string{"example", "edits", "strict", "options"}, []string{"error", "warning", "names"})
	generated := 0
	vectors.Check(t, "model-gates", suite.Cases, func(c vectors.Case) any {
		edits, _ := c.Input.At("edits").([]any)
		dir := modeltest.Copy(t, vectors.Text(t, c.Input, "example"), edits)
		if options := c.Input.At("options"); options != nil {
			config := pure.Text(pure.NewObject("options", options))
			if err := os.WriteFile(filepath.Join(dir, "esdmgen.yaml"), []byte(config), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		report := gates.Inspect(dir, gates.Request{Strict: c.Input.At("strict") == true})
		names, _ := c.Expect.At("names").([]any)
		code, refused := c.Expect.At("error").(string)
		head := "error " + code + ": "
		if !refused {
			generated++
			code, _ = c.Expect.At("warning").(string)
			head = "warning " + code + ": "
		}
		right := report.Refused == refused && (code == "" || told(report.Lines, head, names))
		if right {
			return pure.Clone(c.Expect)
		}
		lines := make([]any, len(report.Lines))
		for i, l := range report.Lines {
			lines[i] = l
		}
		return pure.NewObject("refused", report.Refused, "lines", lines)
	})
	t.Logf("model-gates: %d cases expect an app; the gates pass them, generate is not there yet to write it", generated)
}
