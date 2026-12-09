package conformance

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

var composeFiles = []string{"compose.yaml", "compose.yml", "docker-compose.yml"}
var overrideFiles = []string{"compose.override.yaml", "compose.override.yml"}

const (
	defaultAPIPort = 8080
	closedURL      = "http://127.0.0.1:1"
	// c4Secret stands in for the store secrets compose.yaml reads from the environment; an EventSourcingDB data
	// directory takes no token under 32 characters.
	c4Secret = "c4-conformance-secret-not-for-production"
)

// ComposeFiles are the files of a local stack: compose.yaml, and the override beside it when there is one.
func ComposeFiles(appDir string) (files []string, override bool) {
	find := func(names []string) string {
		for _, name := range names {
			if p := filepath.Join(appDir, name); isFile(p) {
				return p
			}
		}
		return ""
	}
	if f := find(composeFiles); f != "" {
		files = append(files, f)
	}
	if f := find(overrideFiles); f != "" {
		files = append(files, f)
		override = true
	}
	return files, override
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// OverrideYAML resets every host port and binds `api` to loopback on hostPort, so the stack collides with no dev
// stack and no other runner. env goes into every service built from the app; an outbound system env does not know
// gets a closed port, so no run calls a real provider. console switches 1003 on where no override file does it.
func OverrideYAML(compose any, hostPort int, env [][2]string, console bool) (string, error) {
	root, _ := compose.(*pure.Object)
	services, ok := root.At("services").(*pure.Object)
	if !ok {
		return "", errors.New("the compose file has no `services`")
	}
	api, ok := services.At("api").(*pure.Object)
	if !ok {
		return "", errors.New("the compose file has no `api` service")
	}
	var b strings.Builder
	b.WriteString("services:\n")
	for _, name := range services.Keys() {
		service, _ := services.At(name).(*pure.Object)
		fmt.Fprintf(&b, "  %s:\n", name)
		if name == "api" {
			fmt.Fprintf(&b, "    ports: !override\n      - \"127.0.0.1:%d:%d\"\n", hostPort, APIContainerPort(api))
		} else {
			b.WriteString("    ports: !reset []\n")
		}
		if !service.Has("build") {
			continue
		}
		all := append([][2]string{}, env...)
		if environment, ok := service.At("environment").(*pure.Object); ok {
			for _, key := range environment.Keys() {
				if strings.HasSuffix(key, "_BASE_URL") && !known(env, key) {
					all = append(all, [2]string{key, closedURL})
				}
			}
		}
		if name == "api" && console {
			all = append(all, [2]string{"DEV_CONSOLE", "true"})
		}
		if len(all) == 0 {
			continue
		}
		b.WriteString("    extra_hosts:\n      - \"host.docker.internal:host-gateway\"\n    environment:\n")
		for _, kv := range all {
			fmt.Fprintf(&b, "      %s: %s\n", kv[0], pure.Text(kv[1]))
		}
	}
	return b.String(), nil
}

func known(env [][2]string, key string) bool {
	for _, kv := range env {
		if kv[0] == key {
			return true
		}
	}
	return false
}

// APIContainerPort is the container side of the api's first port mapping, 8080 without one.
func APIContainerPort(api *pure.Object) int {
	ports, _ := api.At("ports").([]any)
	if len(ports) == 0 {
		return defaultAPIPort
	}
	var text string
	switch p := ports[0].(type) {
	case string:
		text = p[strings.LastIndexByte(p, ':')+1:]
		text, _, _ = strings.Cut(text, "/")
	case *pure.Object:
		text = strings.Trim(pure.Text(p.At("target")), `"`)
	default:
		text = pure.Text(p)
	}
	if n, err := strconv.Atoi(text); err == nil {
		return n
	}
	return defaultAPIPort
}

// Stack is a compose project that Down tears down with its volumes and its app image.
type Stack struct {
	Project, AppDir, Log string
	Files                []string
	Keep                 bool
	up                   bool
}

func (s *Stack) command(args ...string) *exec.Cmd {
	full := []string{"compose", "-p", s.Project, "--project-directory", s.AppDir}
	for _, f := range s.Files {
		full = append(full, "-f", f)
	}
	cmd := exec.Command("docker", append(full, args...)...)
	cmd.Env = os.Environ()
	for _, name := range []string{"ESDB_API_TOKEN", "POSTGRES_PASSWORD"} {
		if os.Getenv(name) == "" {
			cmd.Env = append(cmd.Env, name+"="+c4Secret)
		}
	}
	return cmd
}

func (s *Stack) run(args ...string) error {
	log, err := os.OpenFile(s.Log, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer func() { _ = log.Close() }()
	cmd := s.command(args...)
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("docker compose %s failed (%v):\n%s", strings.Join(args, " "), err, tail(s.Log, 40))
	}
	return nil
}

// Up clears what a killed run of this project left, then builds and starts it.
func (s *Stack) Up() error {
	s.up = true
	if err := s.run("down", "-v", "--remove-orphans"); err != nil {
		return err
	}
	return s.run("up", "-d", "--build")
}

// PrintLogs shows the last lines of every service.
func (s *Stack) PrintLogs() {
	cmd := s.command("logs", "--no-color", "--tail", "80")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	_ = cmd.Run()
}

// Down removes the stack, its volumes and its app image, unless Keep is set.
func (s *Stack) Down() {
	if !s.up {
		return
	}
	s.up = false
	if s.Keep {
		fmt.Printf("  stack left running: docker compose -p %s down -v --rmi local --remove-orphans\n", s.Project)
		return
	}
	if err := s.run("down", "-v", "--rmi", "local", "--remove-orphans"); err != nil {
		fmt.Fprintf(os.Stderr, "  WARN teardown of %s: %v\n", s.Project, err)
	}
	// The app image carries a name of its own, which `--rmi local` keeps.
	_ = exec.Command("docker", "image", "rm", "-f", s.Project+"-app").Run()
}

func tail(path string, lines int) string {
	raw, _ := os.ReadFile(path)
	all := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	if len(all) > lines {
		all = all[len(all)-lines:]
	}
	return strings.Join(all, "\n")
}
