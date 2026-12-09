package emit_test

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/r-sw-eet/esdm-2-golang/internal/model/modeltest"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// The compose files of the generated apps: compose.yaml deploys, compose.override.yaml is local work only (1003
// section 6), and the outbound settings of the wiring reach api and worker as references to the environment.

var composeTargets = []struct{ name, secret, known string }{
	{"golang-eventsourcingdb", "ESDB_API_TOKEN", "dev-insecure-token-do-not-use-in-production"},
	{"golang-postgres", "POSTGRES_PASSWORD", ":app@"},
}

func needsDocker(t *testing.T) {
	t.Helper()
	if testing.Short() || exec.Command("docker", "compose", "version").Run() != nil {
		t.Skip("needs docker compose")
	}
}

type composed struct {
	code int
	said string
}

// compose runs docker compose in an app folder; secret is a variable and its value, nil for none.
func compose(dir string, secret []string, args ...string) composed {
	cmd := exec.Command("docker", append([]string{"compose"}, args...)...)
	cmd.Dir = dir
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "ESDB_API_TOKEN=") && !strings.HasPrefix(kv, "POSTGRES_PASSWORD=") {
			env = append(env, kv)
		}
	}
	if secret != nil {
		env = append(env, secret[0]+"="+secret[1])
	}
	cmd.Env = env
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	code := 0
	if err != nil {
		code = 1
		if exit, ok := err.(*exec.ExitError); ok {
			code = exit.ExitCode()
		}
	}
	return composed{code, out.String()}
}

// merged are the services of `docker compose config` with these files (both by default).
func merged(t *testing.T, dir string, secret []string, files ...string) *pure.Object {
	t.Helper()
	var args []string
	for _, f := range files {
		args = append(args, "-f", f)
	}
	ran := compose(dir, secret, append(args, "config", "--format", "json")...)
	if ran.code != 0 {
		t.Fatalf("compose config: %s", ran.said)
	}
	parsed, err := pure.ParseJSON([]byte(ran.said))
	if err != nil {
		t.Fatalf("compose config: %v\n%s", err, ran.said)
	}
	return parsed.(*pure.Object).At("services").(*pure.Object)
}

// published are the ports each service publishes, as host address and container port.
func published(services *pure.Object) map[string][]string {
	out := map[string][]string{}
	for _, name := range services.Keys() {
		ports, _ := services.At(name).(*pure.Object).At("ports").([]any)
		out[name] = []string{}
		for _, p := range ports {
			port := p.(*pure.Object)
			host, ok := port.At("host_ip").(string)
			if !ok {
				host = "*"
			}
			out[name] = append(out[name], fmt.Sprintf("%s:%v", host, port.At("target")))
		}
	}
	return out
}

func environment(services *pure.Object, service string) *pure.Object {
	env, _ := services.At(service).(*pure.Object).At("environment").(*pure.Object)
	return env
}

// blueprint-test: R10-18.compose-is-safe-to-deploy
func TestComposeIsSafeToDeploy(t *testing.T) {
	needsDocker(t)
	for _, target := range composeTargets {
		dir := generate(t, modeltest.Copy(t, "courses", nil), target.name).dir
		text, err := os.ReadFile(filepath.Join(dir, "compose.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(text), "DEV_CONSOLE") {
			t.Errorf("%s: compose.yaml has DEV_CONSOLE", target.name)
		}
		services := merged(t, dir, nil)
		switched := map[string]any{}
		for _, name := range services.Keys() {
			switched[name] = environment(services, name).At("DEV_CONSOLE")
		}
		want(t, target.name, switched, map[string]any{"api": "true", "eventstore": nil, "readstore": nil, "worker": nil})
	}
}

// blueprint-test: R11-23.compose-needs-its-secret
func TestComposeNeedsItsSecret(t *testing.T) {
	needsDocker(t)
	for i, target := range composeTargets {
		dir := generate(t, modeltest.Copy(t, "library", nil), target.name).dir
		value := fmt.Sprintf("%032dx%d", os.Getpid(), i)
		secret := []string{target.secret, value}
		project := fmt.Sprintf("%s-secret-%d-%d", itPrefix(), os.Getpid(), i)
		t.Cleanup(func() { compose(dir, secret, "-p", project, "-f", "compose.yaml", "down", "-v", "--remove-orphans") })
		up := func(secret []string, wait string) composed {
			return compose(dir, secret, "-p", project, "-f", "compose.yaml", "up", "-d", "--wait", "--wait-timeout", wait, "eventstore")
		}
		if none := up(nil, "90"); none.code == 0 || !strings.Contains(none.said, target.secret) {
			t.Errorf("%s: it started without %s: %s", target.name, target.secret, none.said)
		}
		if empty := up([]string{target.secret, ""}, "15"); empty.code == 0 {
			t.Errorf("%s: it started with an empty secret", target.name)
		}
		compose(dir, secret, "-p", project, "-f", "compose.yaml", "down", "-v")
		if given := up(secret, "90"); given.code != 0 {
			t.Fatalf("%s: %s", target.name, given.said)
		}
		port := "3000"
		if target.secret == "POSTGRES_PASSWORD" {
			port = "5432"
		}
		deployed := merged(t, dir, secret, "compose.yaml")
		want(t, target.name+" deployed", published(deployed), map[string][]string{"api": {"*:8080"}, "eventstore": {}, "readstore": {}, "worker": {}})
		local := merged(t, dir, nil)
		want(t, target.name+" local", published(local), map[string][]string{"api": {"127.0.0.1:8080"}, "eventstore": {"127.0.0.1:" + port},
			"readstore": {"127.0.0.1:27017"}, "worker": {}})
		for _, c := range []struct {
			services *pure.Object
			secret   string
		}{{deployed, value}, {local, target.known}} {
			for _, role := range []string{"api", "worker"} {
				env := environment(c.services, role)
				used := fmt.Sprint(env.At("ESDB_API_TOKEN"), env.At("DATABASE_URL"))
				if !strings.Contains(used, c.secret) {
					t.Errorf("%s %s: the secret is another one: %s", target.name, role, used)
				}
			}
		}
	}
}

// blueprint-test: R11-23.empty-password-ends-the-app
func TestEmptyPasswordEndsTheApp(t *testing.T) {
	dir := generate(t, todoCopy(t, "kind: domain\n", "kind: domain\n"), "golang-postgres").dir
	build := exec.Command("nice", "-n", "19", "go", "build", "-o", "app", ".")
	build.Dir = dir
	build.Env = append(os.Environ(), "GOFLAGS=-p=4")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	// A server that would let anybody in: it only counts who comes.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	var sessions atomic.Int32
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			sessions.Add(1)
			_ = conn.Close()
		}
	}()
	for _, role := range []string{"api", "worker"} {
		cmd := exec.Command(filepath.Join(dir, "app"))
		cmd.Env = append(os.Environ(), "APP_ROLE="+role, "DATABASE_URL=postgres://app:@"+listener.Addr().String()+"/app",
			"MONGO_URL=mongodb://127.0.0.1:1", "HTTP_PORT="+freeLivePort(t), "OPS_HEARTBEAT="+filepath.Join(t.TempDir(), "alive"))
		out, _ := cmd.CombinedOutput()
		said := string(out)
		if cmd.ProcessState.ExitCode() != 78 || !strings.Contains(said, "eventStore") || !strings.Contains(said, "password") {
			t.Errorf("%s: exit %d\n%s", role, cmd.ProcessState.ExitCode(), said)
		}
	}
	if n := sessions.Load(); n != 0 {
		t.Errorf("%d sessions were opened", n)
	}
}

// blueprint-test: P0010.secrets-are-environment-references
func TestWiringReachesApiAndWorker(t *testing.T) {
	for _, target := range composeTargets {
		dir := generate(t, modeltest.Copy(t, "0010-external-systems", nil), target.name).dir
		text, err := os.ReadFile(filepath.Join(dir, "compose.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"POSTBOX_API_KEY", "POSTBOX_BASE_URL", "PSP_API_KEY", "PSP_BASE_URL", "PSP_WEBHOOK_SECRET"} {
			line := fmt.Sprintf("      %s: \"${%s:-}\"\n", name, name)
			if n := strings.Count(string(text), line); n != 2 {
				t.Errorf("%s: %s stands %d times", target.name, name, n)
			}
		}
		override, _ := os.ReadFile(filepath.Join(dir, "compose.override.yaml"))
		if slices.ContainsFunc([]string{"POSTBOX", "PSP"}, func(s string) bool { return strings.Contains(string(override), s) }) {
			t.Errorf("%s: the override names a variable of the wiring", target.name)
		}
	}
}
