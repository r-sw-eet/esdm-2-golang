// Package modeltest copies the examples of the family and edits them as the shared vectors say.
package modeltest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
	"github.com/r-sw-eet/esdm-2-golang/internal/vectors"
)

// Examples is the examples folder of the spec.
func Examples(t testing.TB) string {
	return filepath.Join(vectors.Dir(t), "..", "examples")
}

// Copy is a fresh copy of an example after the edits: `from` null makes a file, `from` and `to` null remove one.
func Copy(t testing.TB, example string, edits []any) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(filepath.Join(Examples(t), example))); err != nil {
		t.Fatal(err)
	}
	for _, raw := range edits {
		edit, ok := raw.(*pure.Object)
		if !ok {
			t.Fatalf("an edit is no object: %s", pure.Text(raw))
		}
		for _, key := range edit.Keys() {
			if key != "file" && key != "from" && key != "to" {
				t.Fatalf("the runner does not know edits.%s", key)
			}
		}
		file, _ := edit.At("file").(string)
		path := filepath.Join(dir, file)
		from, hasFrom := edit.At("from").(string)
		to, hasTo := edit.At("to").(string)
		switch {
		case hasFrom && hasTo:
			text, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if n := strings.Count(string(text), from); n != 1 {
				t.Fatalf("%q stands %d times in %s", from, n, file)
			}
			write(t, path, strings.Replace(string(text), from, to, 1))
		case hasTo:
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			write(t, path, to)
		default:
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}
	}
	return dir
}

func write(t testing.TB, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}
