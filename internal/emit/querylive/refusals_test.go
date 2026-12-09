package querylive_test

import (
	"testing"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// refused asks the directory app and wants a 400 with the given details.
func refused(t *testing.T, app *readApp, path, kind, code, parameter string) {
	t.Helper()
	got := app.get(t, path)
	o, _ := got.body.(*pure.Object)
	details, _ := o.At("details").(*pure.Object)
	message, _ := o.At("message").(string)
	if got.status != 400 || o.At("error") != kind || message == "" || details == nil ||
		details.At("errorCode") != code || details.At("query") != "find-companies" || details.At("parameter") != parameter {
		t.Errorf("GET %s: %s", path, got)
	}
}

// blueprint-test: R3-7.query-refusals-name-code-query-and-parameter
func TestQueryRefusalsNameCodeQueryAndParameter(t *testing.T) {
	readStores(t)
	app := launchRead(t, "go", readBinary(t, "directory"), readDB("refusals"))
	refused(t, app, "/listing/find-companies?page=two", "INVALID_INPUT", "INVALID_PARAMETER", "page")
	refused(t, app, "/listing/find-companies?district=ML", "INVALID_INPUT", "UNKNOWN_PARAMETER", "district")
}

// blueprint-test: R10-23.parameter-name-is-plain-text
func TestParameterNameIsPlainText(t *testing.T) {
	readStores(t)
	app := launchRead(t, "go", readBinary(t, "directory"), readDB("names"))
	for _, name := range []string{"__proto__", "constructor", "branch[]", "branch[$ne]", "branch.x", "$where", ""} {
		refused(t, app, "/listing/find-companies?"+readEscaped(name)+"=1", "INVALID_INPUT", "UNKNOWN_PARAMETER", name)
	}
}
