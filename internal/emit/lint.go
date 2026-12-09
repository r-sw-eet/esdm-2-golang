package emit

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// lintFinding is one finding of `esdm lint --format json`.
type lintFinding struct {
	severity, message string
	file              string
	line, column      *int64
}

func (f lintFinding) isError() bool {
	return f.severity == "error"
}

// location is `file`, `file:line:column`, or empty when the finding has no file.
func (f lintFinding) location() string {
	switch {
	case f.file == "":
		return ""
	case f.line == nil:
		return f.file
	}
	column := int64(0)
	if f.column != nil {
		column = *f.column
	}
	return fmt.Sprintf("%s:%d:%d", f.file, *f.line, column)
}

// parseLint reads the stdout of `esdm lint --format json`; empty output means no findings.
func parseLint(stdout string) ([]lintFinding, bool) {
	text := strings.TrimSpace(stdout)
	if text == "" {
		return nil, true
	}
	var items []any
	if err := json.Unmarshal([]byte(text), &items); err != nil {
		return nil, false
	}
	var findings []lintFinding
	for _, item := range items {
		raw, ok := item.(map[string]any)
		if !ok {
			continue
		}
		location, _ := raw["location"].(map[string]any)
		file, _ := location["file"].(string)
		findings = append(findings, lintFinding{
			severity: textOr(raw["severity"], "error"), message: textOr(raw["message"], ""), file: file,
			line: lintNumber(location["line"]), column: lintNumber(location["column"]),
		})
	}
	return findings, true
}

func textOr(value any, fallback string) string {
	if text, ok := value.(string); ok {
		return text
	}
	return fallback
}

func lintNumber(value any) *int64 {
	var n int64
	switch v := value.(type) {
	case float64:
		n = int64(v)
	case string:
		parsed, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil {
			return nil
		}
		n = parsed
	default:
		return nil
	}
	return &n
}

// esdmBinary is the upstream `esdm` CLI: $ESDM_BIN, the repo's tools/esdm (scripts/fetch-esdm.sh), or PATH.
func esdmBinary() string {
	candidates := []string{os.Getenv("ESDM_BIN")}
	if _, source, _, ok := runtime.Caller(0); ok {
		candidates = append(candidates, filepath.Join(filepath.Dir(source), "..", "..", "tools", "esdm"))
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); candidate != "" && err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			return candidate
		}
	}
	if found, err := exec.LookPath("esdm"); err == nil {
		return found
	}
	return ""
}

// lint runs the external `esdm lint` on the model folder; an error finding, or a warning when strict, refuses the model.
func lint(modelDir string, strict bool, out io.Writer) error {
	binary := esdmBinary()
	if binary == "" {
		return fmt.Errorf("Cannot validate the model: esdm (not found on PATH, ESDM_BIN, or tools/esdm)")
	}
	_, _ = fmt.Fprintf(out, "\nLinting model in %s\n\n", modelDir)
	run := exec.Command(binary, "lint", "-d", modelDir, "--format", "json", "--color", "never")
	var stdout, stderr strings.Builder
	run.Stdout, run.Stderr = &stdout, &stderr
	if err := run.Run(); err != nil && run.ProcessState == nil {
		return fmt.Errorf("failed to run %s: %w", binary, err)
	}
	findings, ok := parseLint(stdout.String())
	if !ok {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = strings.TrimSpace(stdout.String())
		}
		return fmt.Errorf("esdm lint did not return parseable JSON (exit %d): %s", run.ProcessState.ExitCode(), detail)
	}
	errors, warnings := 0, 0
	for _, wanted := range []bool{true, false} {
		for _, f := range findings {
			if f.isError() != wanted {
				continue
			}
			kind := "warning"
			if wanted {
				kind = "error"
				errors++
			} else {
				warnings++
			}
			_, _ = fmt.Fprintf(out, "  %s %s (%s)\n", kind, f.message, f.location())
		}
	}
	switch {
	case errors > 0:
		return fmt.Errorf("Model is not valid ESDM - aborting before generation.")
	case strict && warnings > 0:
		return fmt.Errorf("Lint warnings present and --strict is set - aborting.")
	case len(findings) == 0:
		_, _ = fmt.Fprintln(out, "Model passes esdm lint cleanly.")
	}
	return nil
}
