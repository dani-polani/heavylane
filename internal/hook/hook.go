// Package hook stops a coding agent that is about to run a check past the queue, and says how to run
// it. Claude Code and Codex call it before every shell command.
package hook

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"

	"github.com/dani-polani/heavylane/internal/config"
)

type request struct {
	Folder string `json:"cwd"`
	Tool   string `json:"tool_name"`
	Input  struct {
		Command string `json:"command"`
	} `json:"tool_input"`
}

type answer struct {
	Output decision `json:"hookSpecificOutput"`
}

type decision struct {
	Event    string `json:"hookEventName"`
	Decision string `json:"permissionDecision"`
	Reason   string `json:"permissionDecisionReason"`
}

// Answer reads what an agent is about to do and writes a refusal if that is a check past the queue.
// It writes nothing for anything else, and the agent goes on.
func Answer(from io.Reader, to io.Writer) error {
	var asked request
	if err := json.NewDecoder(from).Decode(&asked); err != nil {
		return fmt.Errorf("read the agent's request: %w", err)
	}
	if asked.Tool != "Bash" {
		return nil
	}
	reason, err := refusal(asked.Input.Command, asked.Folder)
	if err != nil || reason == "" {
		return err
	}
	return json.NewEncoder(to).Encode(answer{decision{Event: "PreToolUse", Decision: "deny", Reason: reason}})
}

// refusal says why a command line must not run as it is, or nothing.
func refusal(line, folder string) (string, error) {
	reader := &reader{folder: folder, values: map[string]string{}}
	reader.read(line)
	for _, command := range reader.commands {
		project, err := projectOf(command.folder)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if project.PastQueue(command.words) {
			return explain(project, command), nil
		}
	}
	return "", nil
}

func explain(project config.Project, command command) string {
	how := project.Hook.Say
	if how == "" {
		how = "Run it like this: " + command.assigned + "heavylane run -- " + command.source
	}
	return fmt.Sprintf(`heavylane: this check goes through the queue all agents share: %s
%s
Give it a long timeout or run it in the background. Waiting in the queue is normal.
Only when the queue didn't take the check (exit code 75), or the user wants it to run here, put %s=1 before the command itself.`,
		command.source, how, config.HereVariable)
}

// projectOf reads the settings of the project a folder belongs to.
func projectOf(folder string) (config.Project, error) {
	for {
		if _, err := os.Stat(filepath.Join(folder, config.ProjectFile)); err == nil {
			return config.LoadProject(folder)
		}
		// A repository of its own inside the project isn't a part of it.
		_, err := os.Lstat(filepath.Join(folder, ".git"))
		if parent := filepath.Dir(folder); err != nil && parent != folder {
			folder = parent
			continue
		}
		return config.Project{}, fs.ErrNotExist
	}
}

// command is one program call of a command line.
type command struct {
	words []string
	// source is how the line spells it, and assigned the variables set before it.
	source, assigned string
	folder           string
}

// reader collects the program calls of a command line, with the folder each would run in. It follows
// what can be told without running anything: cd, and variables with a plain value.
type reader struct {
	folder   string
	values   map[string]string
	commands []command
}

func (reader *reader) read(line string) {
	file, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(line), "")
	if err != nil {
		return // The shell will say what is wrong with it.
	}
	syntax.Walk(file, func(node syntax.Node) bool {
		if call, ok := node.(*syntax.CallExpr); ok {
			return reader.call(line, call)
		}
		return true
	})
}

// call takes in one program call and tells whether to look for others inside it.
func (reader *reader) call(line string, call *syntax.CallExpr) bool {
	assigned := map[string]string{}
	for _, assign := range call.Assigns {
		if assign.Name != nil && assign.Value != nil {
			assigned[assign.Name.Value], _ = reader.text(line, assign.Value.Parts)
		}
	}
	if len(call.Args) == 0 {
		for name, value := range assigned {
			reader.values[name] = value
		}
		return true
	}
	if assigned[config.HereVariable] == "1" {
		return false
	}
	words := make([]string, len(call.Args))
	for i, word := range call.Args {
		words[i], _ = reader.text(line, word.Parts)
	}
	if words[0] == "cd" && len(words) > 1 {
		if folder, known := reader.text(line, call.Args[len(words)-1].Parts); known {
			reader.enter(folder)
		}
		return true
	}
	end := call.Args[len(words)-1].End().Offset()
	for {
		first := len(call.Args) - len(words)
		start := call.Args[first].Pos().Offset()
		reader.commands = append(reader.commands, command{
			words: words, source: line[start:end], assigned: line[call.Pos().Offset():call.Args[0].Pos().Offset()], folder: reader.folder,
		})
		if script, ok := scriptOf(words); ok {
			reader.read(script)
		}
		inner := launched(words)
		if inner == nil {
			return true
		}
		words = inner
	}
}

func (reader *reader) enter(folder string) {
	if home, err := os.UserHomeDir(); err == nil && (folder == "~" || strings.HasPrefix(folder, "~/")) {
		folder = home + folder[1:]
	}
	if !filepath.IsAbs(folder) {
		folder = filepath.Join(reader.folder, folder)
	}
	reader.folder = folder
}

// text returns what the shell makes of a word's parts. What can't be told without running something
// stays as it is written, and known is false.
func (reader *reader) text(line string, parts []syntax.WordPart) (text string, known bool) {
	var whole strings.Builder
	known = true
	for _, part := range parts {
		piece, told := line[part.Pos().Offset():part.End().Offset()], false
		switch part := part.(type) {
		case *syntax.Lit:
			piece, told = part.Value, true
		case *syntax.SglQuoted:
			piece, told = part.Value, true
		case *syntax.DblQuoted:
			piece, told = reader.text(line, part.Parts)
		case *syntax.ParamExp:
			if value, set := reader.values[part.Param.Value]; set && piece == "$"+part.Param.Value || set && piece == "${"+part.Param.Value+"}" {
				piece, told = value, true
			}
		}
		whole.WriteString(piece)
		known = known && told
	}
	return whole.String(), known
}

// launchers start the command given to them. The value lists their options that take a word more.
var launchers = map[string][]string{
	"command": nil, "env": {"-u", "-C"}, "exec": {"-a"}, "nice": {"-n"}, "nohup": nil, "setsid": nil,
	"stdbuf": {"-i", "-o", "-e"}, "timeout": {"-k", "-s"},
}

// launched returns the command a launcher starts, or nil when this is none.
func launched(words []string) []string {
	name := filepath.Base(words[0])
	valued, ok := launchers[name]
	if !ok {
		return nil
	}
	rest := words[1:]
	for len(rest) > 0 && (strings.HasPrefix(rest[0], "-") || name == "env" && strings.Contains(rest[0], "=")) {
		if slices.Contains(valued, rest[0]) && len(rest) > 1 {
			rest = rest[1:]
		}
		rest = rest[1:]
	}
	if name == "timeout" && len(rest) > 0 {
		rest = rest[1:] // How long.
	}
	if len(rest) == 0 {
		return nil
	}
	return rest
}

// scriptOf returns the script in a call such as bash -c "...".
func scriptOf(words []string) (string, bool) {
	if !slices.Contains([]string{"bash", "sh", "zsh", "dash"}, filepath.Base(words[0])) {
		return "", false
	}
	for i, word := range words[1:] {
		if !strings.HasPrefix(word, "-") {
			break
		}
		if !strings.HasPrefix(word, "--") && strings.HasSuffix(word, "c") && i+2 < len(words) {
			return words[i+2], true
		}
	}
	return "", false
}
