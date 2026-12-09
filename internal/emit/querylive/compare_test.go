package querylive_test

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// The generated apps of search, directory and users beside the Rust apps of release 0.3 (ESDM_RUST_SEARCH_BIN,
// ESDM_RUST_DIRECTORY_BIN, ESDM_RUST_USERS_BIN, built from esdm-2-rust/examples/<app>/generated/rust): both on one
// EventSourcingDB, so both project every event; the same commands, then the same queries side by side.

var readQuotedID = regexp.MustCompile(`"[0-9A-HJKMNP-TV-Z]{26}"|"[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}"`)

// readPair is the Rust app and the Go app of one example.
type readPair struct {
	rust, golang *readApp
	// ids are per app the ids its commands minted, in order.
	ids [2][]string
}

func startReadPair(t *testing.T, example, rustEnv string) *readPair {
	readStores(t)
	rustBinary := os.Getenv(rustEnv)
	if rustBinary == "" {
		t.Skipf("%s is not set: build the Rust app of %s (see query_compare_test.go)", rustEnv, example)
	}
	goBinary := readBinary(t, example)
	db := readDB("cmp_" + example)
	return &readPair{rust: launchRead(t, "rust", rustBinary, db+"_rust"), golang: launchRead(t, "go", goBinary, db+"_go")}
}

// neutral is an answer with the ids an app minted as placeholders.
func (p *readPair) neutral(i int, r readReply) string {
	text := r.String()
	for n, id := range p.ids[i] {
		text = strings.ReplaceAll(text, id, fmt.Sprintf("<id%d>", n+1))
	}
	return readQuotedID.ReplaceAllString(text, `"<id>"`)
}

// command sends one command to both apps; <idN> stands for the N-th id each app minted.
func (p *readPair) command(t *testing.T, path, body string) {
	t.Helper()
	var answers [2]string
	for i, app := range []*readApp{p.rust, p.golang} {
		sent := body
		for n, id := range p.ids[i] {
			sent = strings.ReplaceAll(sent, fmt.Sprintf("<id%d>", n+1), id)
		}
		got := app.post(t, path, sent)
		if o, ok := got.body.(*pure.Object); ok && got.status == 200 {
			if id, ok := o.At("id").(string); ok && !strings.Contains(body, `"id"`) {
				p.ids[i] = append(p.ids[i], id)
			}
		}
		answers[i] = p.neutral(i, got)
	}
	if answers[0] != answers[1] {
		t.Errorf("DIFFERENCE POST %s %.80s\n  rust: %.400s\n  go:   %.400s", path, body, answers[0], answers[1])
	}
}

// settle waits until both apps answer the path alike: both projected every event.
func (p *readPair) settle(t *testing.T, path string, total int) {
	t.Helper()
	var last string
	defer func() {
		if t.Failed() {
			t.Logf("last answers of %s:\n%s", path, last)
		}
	}()
	readEventually(t, "both apps answer "+path+" alike", func() bool {
		a, b := p.rust.get(t, path), p.golang.get(t, path)
		last = fmt.Sprintf("  rust: %.600s\n  go:   %.600s", a, b)
		o, ok := b.body.(*pure.Object)
		n, _ := strconv.Atoi(pure.Text(o.At("total")))
		return ok && a.String() == b.String() && n >= total
	})
}

// compare asks both apps every path and counts the answers that differ.
func (p *readPair) compare(t *testing.T, paths []string) {
	t.Helper()
	differ := 0
	for _, path := range paths {
		a, b := p.rust.get(t, path), p.golang.get(t, path)
		if a.String() != b.String() {
			differ++
			t.Errorf("DIFFERENCE GET %s\n  rust: %.600s\n  go:   %.600s", path, a, b)
		} else if os.Getenv("ESDM_COMPARE_SHOW") != "" {
			t.Logf("GET %s\n  both: %.300s", path, b)
		}
	}
	t.Logf("%d of %d query answers equal", len(paths)-differ, len(paths))
}

type readCompany struct {
	slug, name, city, district, branchCodes, branchTitles, description, lat, lng, listedOn string
}

var readCompanies = []readCompany{
	{"hammer", "Hammerwerk Olda", "Olda", "OQ", `["25"]`, `["Schmiede"]`, "Gesenkschmiede für Stahl", "51.03", "-12.15", "2020-01-15"},
	{"zahnrad", "Zahnradfabrik Müller", "Lüdenbracht", "ML", `["28","25"]`, `["Getriebe","Zerspanung"]`, "Zahnräder und Wellen", "51.22", "-12.37", "2021-06-01"},
	{"glas", "Glasbläserei Süß", "Atterholm", "OQ", `["23"]`, `["Glas"]`, "Mundgeblasenes Glas", "51.12", "-12.10", "2019-03-30"},
	{"draht", "Drahtzieherei Altrup", "Altrup", "ML", `["24"]`, `["Draht","Stahl"]`, "Draht aus Stahl und Kupfer", "51.30", "-12.33", "2022-11-11"},
	{"fraes", "Fräserei Becker 2", "Isenrath", "ML", `["28"]`, `["Fräsen","Drehen"]`, "CNC Fräsen und Drehen", "51.37", "-12.30", "2018-08-08"},
	{"fraes10", "Fräserei Becker 10", "Isenrath", "ML", `["28"]`, `["Fräsen"]`, "Lohnfertigung", "51.37", "-12.30", "2023-02-02"},
	{"brau", "Brauhaus Siegal", "Siegal", "SJ", `["11"]`, `["Brauerei"]`, "Bier seit 1880", "50.87", "-11.98", "2017-05-05"},
	{"stahl", "Stahlbau Krämer", "Plettenhorn", "ML", `["25","24"]`, `["Stahlbau","Schweißen"]`, "Hallen aus Stahl", "51.21", "-12.13", "2020-01-15"},
	{"kupfer", "Kupferschmiede Öztürk", "Meinerstedde", "ML", `[]`, `[]`, "Kupfer und Messing", "51.11", "-12.36", "2024-09-09"},
	{"aaa", "Ärztebedarf", "Olda", "OQ", `["32"]`, `["Medizin"]`, "Verbandsmaterial", "51.03", "-12.15", "2016-12-24"},
}

func (c readCompany) body(withGeo bool) string {
	parts := []string{
		fmt.Sprintf(`"slug":%q,"name":%q,"district":%q,"branchCodes":%s,"listedOn":%q`, c.slug, c.name, c.district, c.branchCodes, c.listedOn),
	}
	if withGeo {
		parts = append(parts, fmt.Sprintf(`"city":%q,"branchTitles":%s,"description":%q,"lat":%s,"lng":%s`, c.city, c.branchTitles, c.description, c.lat, c.lng))
	}
	return "{" + strings.Join(parts, ",") + "}"
}

// readSearchPaths are the requests of the search example, refusals among them.
func readSearchPaths() []string {
	f := "/listing/find-companies"
	var out []string
	add := func(path string, params ...string) { out = append(out, readQuery(path, params...)) }
	add(f)
	for _, q := range []string{"stahl", "Stahl", "staal", "stah", "sta", "hammerwerk", "hamerwerk", "zahnrad", "zahnräder", "zahnraeder",
		"glasblaser", "glasblaeser", "müller", "muller", "mueller", "fräsen", "fraesen", "frasen", "drahtzieherei altrup", "stahl kupfer",
		"nichts", "!!!", "2", "10", "becker 10", "kupfer", "olda", "schmiede", "lohnfertigung", "a"} {
		add(f, "q="+readEscaped(q))
		add(f, "q="+readEscaped(q), "sort=name")
		add(f, "q="+readEscaped(q), "sort=-listedOn", "pageSize=3", "page=2")
		add(f, "q="+readEscaped(q), "near=51.2,-12.3")
		add(f, "q="+readEscaped(q), "near=51.2,-12.3", "sort=distance")
		add(f, "q="+readEscaped(q), "districts=ML")
		add(f, "q="+readEscaped(q), "branch=25", "districts=ML", "districts=OQ")
	}
	add(f, "sort=name")
	add(f, "sort=-listedOn")
	add(f, "sort=name", "pageSize=3", "page=3")
	add(f, "sort=name", "pageSize=3", "page=99")
	add(f, "districts=ML")
	add(f, "districts=ML", "districts=SJ", "sort=name")
	add(f, "branch=28")
	add(f, "branch=28", "districts=OQ")
	add(f, "near=51.2,-12.3")
	add(f, "near=51.2,-12.3", "sort=distance")
	add(f, "near=51.2,-12.3", "sort=distance", "pageSize=2", "page=2")
	add(f, "near=51.2,-12.3", "sort=name", "districts=ML")
	add(f, "near=-33.9,151.2", "sort=distance")
	add(f, "near=0,0", "sort=distance", "branch=25")
	add(f, "sort=distance")
	add(f, "near=91,7")
	add(f, "near=51.2")
	add(f, "near=abc,def")
	add(f, "near=51.2,-12.3,1")
	add(f, "page=two")
	add(f, "page=0")
	add(f, "pageSize=51")
	add(f, "sort=relevance")
	add(f, "district=ML")
	add(f, "q="+strings.Repeat("x", 121))
	add(f, "q=a", "q=b")
	add(f, "__proto__=1")
	add(f, "branch%5B%5D=25")
	t := "/listing/find-companies-tuned"
	for _, q := range []string{"zerspanung", "fraesen", "drehen", "fräsen", "getriebe", "verdrahtet", "gedreht", "stahlbau", "stahlbaus",
		"schmieden", "zahnräder", "beschmiede", "glasbläsereien", "kupferschmiede", "zersp", "zerspa"} {
		add(t, "q="+readEscaped(q))
		add(t, "q="+readEscaped(q), "pageSize=2")
	}
	add(t)
	add(t, "sort=name")
	return out
}

func TestSearchLikeTheRustApp(t *testing.T) {
	p := startReadPair(t, "search", "ESDM_RUST_SEARCH_BIN")
	for _, c := range readCompanies {
		p.command(t, "/listing/list-company", c.body(true))
	}
	p.command(t, "/listing/list-company", `{"slug":"x"}`)
	p.command(t, "/listing/list-company", `{"slug":"x","name":"X","city":"X","district":"X","branchCodes":"25","branchTitles":[],"description":"","lat":1,"lng":2,"listedOn":"2020-01-01"}`)
	p.command(t, "/listing/rename-company", `{"id":"<id2>","name":"Zahnradwerk Müller & Söhne"}`)
	p.command(t, "/listing/rename-company", `{"id":"<id8>","name":"Stahlbau Krämer"}`)
	p.command(t, "/listing/rename-company", `{"id":"nope","name":"x"}`)
	p.settle(t, "/listing/find-companies?q=zahnradwerk", 2)
	p.settle(t, "/listing/find-companies-tuned?q=zahnradwerk", 2)
	p.settle(t, "/listing/find-companies", 2*len(readCompanies))
	p.compare(t, readSearchPaths())
}

func TestDirectoryLikeTheRustApp(t *testing.T) {
	p := startReadPair(t, "directory", "ESDM_RUST_DIRECTORY_BIN")
	for _, c := range readCompanies {
		p.command(t, "/listing/list-company", c.body(false))
	}
	p.command(t, "/listing/list-company", `{"slug":"x","name":7}`)
	p.command(t, "/listing/rename-company", `{"id":"<id3>","name":"aaa Glas"}`)
	p.settle(t, "/listing/find-companies?sort=name&pageSize=50", 2*len(readCompanies))
	p.settle(t, "/listing/get-company-by-slug?slug=glas", 2)
	f, m, g := "/listing/find-companies", "/listing/map-companies", "/listing/get-company-by-slug"
	var paths []string
	add := func(path string, params ...string) { paths = append(paths, readQuery(path, params...)) }
	add(f)
	for _, sort := range []string{"", "sort=name", "sort=-listedOn"} {
		for _, filter := range [][]string{nil, {"districts=ML"}, {"districts=ML", "districts=OQ"}, {"branch=25"}, {"branches=24", "branches=11"},
			{"branch=25", "branches=24"}, {"districts=SJ", "branch=28"}, {"districts="}, {"branch="}} {
			for _, page := range [][]string{nil, {"pageSize=3"}, {"pageSize=3", "page=2"}, {"pageSize=4", "page=6"}} {
				params := append(append([]string{}, filter...), page...)
				if sort != "" {
					params = append(params, sort)
				}
				add(f, params...)
			}
		}
	}
	add(m)
	add(m, "districts=OQ")
	add(m, "pageSize=5000")
	add(m, "pageSize=5001")
	add(m, "page=2", "pageSize=3")
	add(m, "sort=name")
	add(g, "slug=glas")
	add(g, "slug=hammer")
	add(g, "slug=none")
	add(g)
	add(g, "slug=")
	add(g, "id=x")
	add(f, "page=two")
	add(f, "district=ML")
	add(f, "sort=nope")
	add(f, "pageSize=0")
	add(f, "page=99999999999999999999")
	add(f, "page=184467440737095516", "pageSize=50")
	add(f, "%24where=1")
	add(f, "=1")
	p.compare(t, paths)
}

func TestUsersLikeTheRustApp(t *testing.T) {
	p := startReadPair(t, "users", "ESDM_RUST_USERS_BIN")
	run := time.Now().UnixNano()
	for i := range 7 {
		// Each app signs up its own addresses: the boundary of 0007 is not part of this comparison.
		for side, app := range []*readApp{p.rust, p.golang} {
			got := app.post(t, "/identity/register-user", fmt.Sprintf(`{"email":"u%d-%d-%d@example.org","name":"User %d"}`, run, i, side, i))
			if got.status != 200 {
				t.Fatalf("%s: %s", app.name, got)
			}
			p.ids[side] = append(p.ids[side], got.body.(*pure.Object).At("id").(string))
		}
	}
	p.command(t, "/identity/remove-user", `{"id":"<id3>"}`)
	p.command(t, "/identity/register-user", `{"email":5}`)
	p.settle(t, "/identity/list-users?pageSize=100", 14)
	var paths []string
	for _, params := range [][]string{nil, {"pageSize=3"}, {"pageSize=3", "page=2"}, {"page=5", "pageSize=4"}, {"pageSize=200"}, {"pageSize=201"},
		{"page=0"}, {"sort=name"}, {"status=active"}} {
		paths = append(paths, readQuery("/identity/list-users", params...))
	}
	p.compare(t, paths)
}
