package hook

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const check = `
[[check]]
name = "test"
match = 'pnpm .*\b(test|vitest run)\b.*|make check'
cpus = 1
memory = "1G"
timeout = "1m"
`

// projects makes a shop whose checks agents start with heavylane run, a farm with a script of its own,
// and a folder without settings.
func projects(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for path, content := range map[string]string{
		"shop/.heavylane.toml": "project = \"shop\"\nhere = '.* --update'\n" + check,
		"farm/.heavylane.toml": "project = \"farm\"\n[hook]\nallow = 'make .*'\nrefuse = '.*playwright test.*'\nsay = \"Use scripts/check.sh <command>.\"\n" + check,
		"shop/web/page":        "", "shop/vendored/.git/HEAD": "", "plain/page": "",
	} {
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestRefusesAChecksCommandHoweverItIsStarted(t *testing.T) {
	root := projects(t)
	for line, offered := range map[string]string{
		"pnpm test":                                                      "heavylane run -- pnpm test",
		"pnpm --filter web test 2>&1 | tail -20":                         "heavylane run -- pnpm --filter web test",
		"git status && CI=1 pnpm test; echo $?":                          "CI=1 heavylane run -- pnpm test",
		"timeout -k 5 300 pnpm test":                                     "heavylane run -- pnpm test",
		"env -u CI A=1 nice -n 10 pnpm test":                             "heavylane run -- pnpm test",
		"bash -lc 'cd web && pnpm test'":                                 "heavylane run -- pnpm test",
		"(cd web; time pnpm exec vitest run a.ts)":                       "heavylane run -- pnpm exec vitest run a.ts",
		"for i in 1 2 3; do pnpm test; done":                             "heavylane run -- pnpm test",
		"out=$(pnpm test) || echo failed":                                "heavylane run -- pnpm test",
		"P='pnpm'; $P test":                                              "heavylane run -- $P test",
		"cd ../plain; R=" + root + "; cd \"$R/shop/web\" && pnpm test":   "heavylane run -- pnpm test",
		"cd \"$(git rev-parse --show-toplevel)\" && pnpm test \"$name\"": "heavylane run -- pnpm test \"$name\"",
	} {
		reason, err := refusal(line, filepath.Join(root, "shop"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(reason, "Run it like this: "+offered+"\n") {
			t.Errorf("%s\n\tanswered %q\n\twant an offer of %q", line, reason, offered)
		}
	}
}

func TestLetsEverythingElsePass(t *testing.T) {
	root := projects(t)
	for _, line := range []string{
		"git commit -m 'pnpm test passes'", "grep -rn \"pnpm test\" .", "echo pnpm test",
		"cat >notes <<'END'\npnpm test\nmake check\nEND",
		"# pnpm test\nls", "pnpm install", "pnpm test --update",
		"heavylane run -- pnpm test", "HEAVYLANE_AGAIN=1 heavylane run -- pnpm test", "/opt/heavy.sh pnpm test",
		"HEAVYLANE_HERE=1 pnpm test", "HEAVYLANE_HERE=1 bash -c 'pnpm test'",
		"cd ../plain && pnpm test", "cd vendored && pnpm test", "ssh host 'pnpm test'",
		"pnpm test ) (", "",
	} {
		if reason, err := refusal(line, filepath.Join(root, "shop")); reason != "" || err != nil {
			t.Errorf("%s\n\tanswered %q, %v", line, reason, err)
		}
	}
}

func TestAProjectSaysHowItsChecksAreRun(t *testing.T) {
	farm := filepath.Join(projects(t), "farm")
	for line, refused := range map[string]bool{
		"make check": false, "pnpm test": true, "npx playwright test cart": true, "npx playwright install": false,
	} {
		reason, err := refusal(line, farm)
		if err != nil {
			t.Fatal(err)
		}
		if refused != strings.Contains(reason, "\nUse scripts/check.sh <command>.\n") {
			t.Errorf("%s answered %q", line, reason)
		}
	}
}

func TestAnswersInTheAgentsFormat(t *testing.T) {
	root := projects(t)
	ask := func(tool, folder string) (string, error) {
		asked, err := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse", "tool_name": tool, "cwd": folder, "tool_input": map[string]any{"command": "pnpm test"},
		})
		if err != nil {
			t.Fatal(err)
		}
		var said strings.Builder
		err = Answer(strings.NewReader(string(asked)), &said)
		return said.String(), err
	}
	said, err := ask("Bash", filepath.Join(root, "shop"))
	var answer map[string]map[string]string
	if err != nil || json.Unmarshal([]byte(said), &answer) != nil {
		t.Fatalf("said %q, %v", said, err)
	}
	if got := answer["hookSpecificOutput"]; got["hookEventName"] != "PreToolUse" || got["permissionDecision"] != "deny" || got["permissionDecisionReason"] == "" {
		t.Errorf("said %s", said)
	}
	if said, err := ask("Write", filepath.Join(root, "shop")); said != "" || err != nil {
		t.Errorf("another tool got %q, %v", said, err)
	}
	broken := filepath.Join(root, "plain")
	if err := os.WriteFile(filepath.Join(broken, ".heavylane.toml"), []byte("project = 5"), 0o600); err != nil {
		t.Fatal(err)
	}
	if said, err := ask("Bash", broken); said != "" || err == nil {
		t.Errorf("broken settings got %q, %v: want an error, which doesn't stop the agent", said, err)
	}
}
