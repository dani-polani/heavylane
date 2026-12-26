package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dani-polani/heavylane/internal/proto"
)

const settings = `
project = "shop"
prepare = "npm ci"
pass_env = ["SPEC", "MISSING"]
artifacts = ["test-results"]
here = '.* --update'

[env]
PORT = "{port}"
WORKERS = "2"

[[check]]
name = "e2e"
match = 'make e2e'
cpus = 8
memory = "12G"
timeout = "25m"
priority = "low"
env = { WORKERS = "8" }

[[check]]
name = "unit"
match = 'npm (run )?test( .*)?'
cpus = 4
memory = "512M"
timeout = "5m"
priority = "normal"
`

func load(t *testing.T, content string) (Project, error) {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ProjectFile), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return LoadProject(root)
}

func TestACommandFindsItsCheckAndItsLimits(t *testing.T) {
	project, err := load(t, settings)
	if err != nil {
		t.Fatal(err)
	}
	check, found := project.Find([]string{"make", "e2e"})
	if !found {
		t.Fatal("make e2e matched nothing")
	}
	job := project.Job(check, []string{"make", "e2e"}, func(name string) (string, bool) { return "cart", name == "SPEC" })
	if job.Check != "e2e" || job.CPUs != 8 || job.Memory != 12<<30 || job.Timeout != 25*time.Minute || job.Priority != proto.Low {
		t.Errorf("wrong limits: %+v", job)
	}
	if len(job.Passed) != 1 || job.Passed["SPEC"] != "cart" {
		t.Errorf("passed %v, want SPEC alone", job.Passed)
	}
	want := map[string]string{"PORT": "{port}", "WORKERS": "8"}
	if len(job.Env) != len(want) {
		t.Errorf("environment %v, want %v", job.Env, want)
	}
	for name, value := range want {
		if job.Env[name] != value {
			t.Errorf("%s is %q, want %q", name, job.Env[name], value)
		}
	}
	if project.Env["WORKERS"] != "2" {
		t.Error("a check's environment changed the project's")
	}
}

func TestTheWholeCommandHasToMatch(t *testing.T) {
	project, err := load(t, settings)
	if err != nil {
		t.Fatal(err)
	}
	for command, want := range map[string]string{
		"npm test": "unit", "npm run test cart": "unit", "make e2e-other": "", "make e2e; ls": "", "npm test cart --update": "", "echo make e2e": "",
		"npm test cart\nbasket": "unit", "npm test cart\nbasket --update": "",
	} {
		check, _ := project.Find(strings.Split(command, " "))
		if check.Name != want {
			t.Errorf("%q matched %q, want %q", command, check.Name, want)
		}
	}
}

func TestMistakesInSettingsAreErrors(t *testing.T) {
	for name, change := range map[string][2]string{
		"an unknown name":             {"prepare =", "prepair ="},
		"a size without a unit":       {`"12G"`, `"12"`},
		"an unknown priority":         {`"low"`, `"lowest"`},
		"an artifact outside":         {`"test-results"`, `"../results"`},
		"the project as an artifact":  {`"test-results"`, `"app/.."`},
		"git's folder as an artifact": {`"test-results"`, `"./.git/hooks"`},
		"a check without a limit":     {`timeout = "25m"`, ``},
		"a project name with a slash": {`"shop"`, `"../shop"`},
		"a broken expression":         {"make e2e", "make (e2e"},
	} {
		changed := strings.Replace(settings, change[0], change[1], 1)
		if changed == settings {
			t.Fatalf("%s: nothing changed", name)
		}
		if _, err := load(t, changed); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
