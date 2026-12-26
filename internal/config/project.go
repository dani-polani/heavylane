// Package config reads the two settings files: the project's, kept in its repository, and the
// client's, which says where the worker is.
package config

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/dani-polani/heavylane/internal/proto"
)

// ProjectFile is the name of a project's settings, in the root of its repository.
const ProjectFile = ".heavylane.toml"

type Project struct {
	Name string `toml:"project"`
	// Prepare is a shell script run before every command, for what a fresh checkout lacks.
	Prepare string            `toml:"prepare"`
	Env     map[string]string `toml:"env"`
	// PassEnv names the variables taken from the client's environment when they are set there.
	PassEnv []string `toml:"pass_env"`
	// Here matches the commands that change files in the working folder, such as a linter that
	// fixes what it finds. They stay on the client's machine even when a check matches.
	Here      Pattern  `toml:"here"`
	Artifacts []string `toml:"artifacts"`
	Checks    []Check  `toml:"check"`
	Hook      Hook     `toml:"hook"`
}

// Hook adds to what the checks say for heavylane hook, which keeps coding agents from running a check
// past the queue.
type Hook struct {
	// Allow matches the commands that go to the queue by themselves, though a check names them.
	Allow Pattern `toml:"allow"`
	// Refuse matches the commands that go to the queue only through a script of the project's.
	Refuse Pattern `toml:"refuse"`
	// Say tells the agent how checks are run. Without it that is heavylane run.
	Say string `toml:"say"`
}

// Check is a kind of command the worker may run, with what one run of it may use.
type Check struct {
	Name string `toml:"name"`
	// Match is a regular expression for the whole command, its words joined by single spaces.
	Match    Pattern           `toml:"match"`
	CPUs     int               `toml:"cpus"`
	Memory   Size              `toml:"memory"`
	Timeout  Duration          `toml:"timeout"`
	Priority proto.Priority    `toml:"priority"`
	Env      map[string]string `toml:"env"`
}

type Pattern struct{ *regexp.Regexp }

// Matches tells whether the pattern is set and covers the whole command.
func (pattern Pattern) Matches(command string) bool {
	return pattern.Regexp != nil && pattern.MatchString(command)
}

func (pattern *Pattern) UnmarshalText(text []byte) error {
	// A dot stands for a line end too: a script passed to a shell may have several lines.
	compiled, err := regexp.Compile(`(?s)^(?:` + string(text) + `)$`)
	pattern.Regexp = compiled
	return err
}

type Duration struct{ time.Duration }

func (duration *Duration) UnmarshalText(text []byte) (err error) {
	duration.Duration, err = time.ParseDuration(string(text))
	return err
}

var projectName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// LoadProject reads the settings in a repository's root.
func LoadProject(root string) (Project, error) {
	var project Project
	path := filepath.Join(root, ProjectFile)
	if err := decode(path, &project); err != nil {
		return Project{}, err
	}
	if err := project.validate(); err != nil {
		return Project{}, fmt.Errorf("%s: %w", path, err)
	}
	return project, nil
}

func (project Project) validate() error {
	if !projectName.MatchString(project.Name) {
		return fmt.Errorf("project %q: want lowercase letters, digits and dashes", project.Name)
	}
	for _, artifact := range project.Artifacts {
		if clean := filepath.Clean(artifact); !filepath.IsLocal(artifact) || clean == "." || slices.Contains(strings.Split(clean, "/"), ".git") {
			return fmt.Errorf("artifact %q: want a file or a folder inside the project that only the checks write", artifact)
		}
	}
	if len(project.Checks) == 0 {
		return errors.New("no [[check]]: nothing would ever run on the worker")
	}
	for _, check := range project.Checks {
		if check.Name == "" || check.Match.Regexp == nil || check.CPUs < 1 || check.Memory == 0 || check.Timeout.Duration <= 0 {
			return fmt.Errorf("check %q: name, match, cpus, memory and timeout are all required", check.Name)
		}
	}
	if project.Hook.Refuse.Regexp != nil && project.Hook.Say == "" {
		return errors.New("[hook] refuse needs say: which script takes these commands to the queue")
	}
	return nil
}

// PastQueue tells whether a command an agent wants to run directly belongs in the queue.
func (project Project) PastQueue(argv []string) bool {
	command := strings.Join(argv, " ")
	if project.Here.Matches(command) || project.Hook.Allow.Matches(command) {
		return false
	}
	_, found := project.Find(argv)
	return found || project.Hook.Refuse.Matches(command)
}

// Find returns the first check the command matches, unless it has to run here.
func (project Project) Find(argv []string) (Check, bool) {
	command := strings.Join(argv, " ")
	if project.Here.Matches(command) {
		return Check{}, false
	}
	for _, check := range project.Checks {
		if check.Match.Matches(command) {
			return check, true
		}
	}
	return Check{}, false
}

// Job describes a run of the command as this check. The caller adds the code it runs on.
func (project Project) Job(check Check, argv []string, getenv func(string) (string, bool)) proto.Job {
	env := maps.Clone(project.Env)
	if env == nil {
		env = map[string]string{}
	}
	maps.Copy(env, check.Env)
	passed := map[string]string{}
	for _, name := range project.PassEnv {
		if value, set := getenv(name); set {
			passed[name] = value
		}
	}
	return proto.Job{
		Project:   project.Name,
		Check:     check.Name,
		Argv:      argv,
		Env:       env,
		Passed:    passed,
		Prepare:   project.Prepare,
		Artifacts: project.Artifacts,
		Priority:  check.Priority,
		CPUs:      check.CPUs,
		Memory:    int64(check.Memory),
		Timeout:   check.Timeout.Duration,
	}
}

// decode refuses unknown names, so a misspelt setting is an error and not a silent default.
func decode(path string, into any) error {
	content, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	meta, err := toml.Decode(string(content), into)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if unknown := meta.Undecoded(); len(unknown) > 0 {
		return fmt.Errorf("%s: unknown setting %s", path, unknown[0])
	}
	return nil
}
