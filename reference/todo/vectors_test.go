package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// The shared list and search vectors through the app's MongoDB rows, on the real read store. They need the generator's
// query plans as well, so they live in a module of their own (mongovectors) that this test runs.
func TestQueryVectorsOnMongo(t *testing.T) {
	if os.Getenv("ESDM_IT_MONGO_URL") == "" {
		t.Skip("ESDM_IT_MONGO_URL is not set: eval \"$(scripts/stores.sh up)\"")
	}
	cmd := exec.Command("go", "test", "-count=1", "-v", "./...")
	cmd.Dir = "mongovectors"
	out, err := cmd.CombinedOutput()
	for _, line := range strings.Split(string(out), "\n") {
		if strings.Contains(line, "cases") || strings.HasPrefix(strings.TrimSpace(line), "--- ") {
			t.Log(strings.TrimSpace(line))
		}
	}
	if err != nil {
		t.Fatalf("the vectors on MongoDB failed: %v\n%s", err, out)
	}
}
