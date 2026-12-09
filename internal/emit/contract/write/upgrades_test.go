package write_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// Rows of an older release get the derived fields of this one at boot, on the search example.

var searchApp = variant{example: "search"}

// inUpgrades runs a test of testdata/upgrades_main_test.go.txt in the search app on both targets, with the seams of the
// upgrade copied into its esdm package.
func inUpgrades(t *testing.T, test string) {
	t.Helper()
	needStores(t)
	for _, tg := range bothStores {
		t.Run(tg.store, func(t *testing.T) {
			files := map[string]string{"kit_main_test.go.txt": "zz_cw_kit_test.go", "store_" + tg.store + "_main_test.go.txt": "zz_cw_store_test.go",
				"upgrades_main_test.go.txt": "zz_cw_upgrades_test.go", "upgrades_hooks.go.txt": "esdm/zz_cw_upgrades_hooks.go",
				"monitor_main_test.go.txt": "zz_cw_monitor_test.go"}
			binary := built(t, "search-upgrades", searchApp, tg, ".", files)
			inApp(t, binary, test, freshStores(t, tg))
		})
	}
}

// blueprint-test: R8-2.matching-mark-reads-no-rows
func TestUpgradeMatchingMarkReadsNoRows(t *testing.T) {
	inUpgrades(t, "TestUpgradeMatchingMarkReadsNoRows")
}

// blueprint-test: R8-2.interrupted-upgrade-goes-on
func TestUpgradeInterruptedGoesOn(t *testing.T) {
	inUpgrades(t, "TestUpgradeInterruptedGoesOn")
}

// blueprint-test: R8-2.other-definition-is-upgraded
func TestUpgradeOtherDefinitionIsUpgraded(t *testing.T) {
	inUpgrades(t, "TestUpgradeOtherDefinitionIsUpgraded")
}

// blueprint-test: R8-2.row-written-meanwhile-is-kept
func TestUpgradeRowWrittenMeanwhileIsKept(t *testing.T) {
	inUpgrades(t, "TestUpgradeRowWrittenMeanwhileIsKept")
}

// blueprint-test: R8-2.two-workers-upgrade-at-once
func TestUpgradeTwoWorkersAtOnce(t *testing.T) {
	inUpgrades(t, "TestUpgradeTwoWorkersAtOnce")
}

// blueprint-test: R12-2.upgrade-of-large-rows-ends
func TestUpgradeOfLargeRowsEnds(t *testing.T) {
	inUpgrades(t, "TestUpgradeOfLargeRowsEnds")
}

// blueprint-test: R7-7.older-rows-are-upgraded-at-boot
func TestUpgradeOlderRowsAtBoot(t *testing.T) {
	inUpgrades(t, "TestUpgradeOlderRowsAtBoot")
}

// upgradeAsked is the status and the errorCode of an answer of the api, "" for none.
func upgradeAsked(t *testing.T, a *liveApp, method, path string) (int, string) {
	t.Helper()
	body := ""
	if method == http.MethodPost {
		body = "{}"
	}
	request, err := http.NewRequest(method, a.base+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	text, _ := io.ReadAll(response.Body)
	var answer struct {
		Details struct {
			ErrorCode string `json:"errorCode"`
		} `json:"details"`
	}
	_ = json.Unmarshal(text, &answer)
	return response.StatusCode, answer.Details.ErrorCode
}

// blueprint-test: R8-2.api-waits-for-the-mark
func TestUpgradeAPIWaitsForTheMark(t *testing.T) {
	needStores(t)
	for _, tg := range bothStores {
		t.Run(tg.store, func(t *testing.T) {
			binary := appBinary(t, "search-upgrades-app", searchApp, tg)
			s := freshStores(t, tg)
			api := launch(t, binary, s, "api")
			eventually(t, "the api listens", func() bool {
				response, err := http.Get(api.base + "/health")
				if err == nil {
					response.Body.Close()
				}
				return err == nil
			})
			for _, path := range []string{"/health", "/health/subscriptions"} {
				if _, code := upgradeAsked(t, api, http.MethodGet, path); code == "STARTING" {
					t.Fatalf("%s: STARTING", path)
				}
			}
			paths := []struct{ method, path string }{{http.MethodGet, "/listing/find-companies?q=x"}, {http.MethodGet, "/listing/no-such-query"},
				{http.MethodPost, "/listing/list-company"}, {http.MethodGet, "/_dev/catalog"}}
			for _, p := range paths {
				if status, code := upgradeAsked(t, api, p.method, p.path); status != http.StatusServiceUnavailable || code != "STARTING" {
					t.Fatalf("%s: %d %s", p.path, status, code)
				}
			}
			launch(t, binary, s, "worker")
			eventually(t, "the api answers once the worker set the marks", func() bool {
				status, _ := upgradeAsked(t, api, paths[0].method, paths[0].path)
				return status == http.StatusOK
			})
			eventually(t, "no route waits any more", func() bool {
				for _, p := range paths {
					if status, _ := upgradeAsked(t, api, p.method, p.path); status == http.StatusServiceUnavailable {
						return false
					}
				}
				return true
			})
		})
	}
}
