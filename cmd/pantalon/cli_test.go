package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These tests run the built binary and compare exit code, stdout and stderr
// with testdata/golden/*.golden. They pin what users see, so refactors must
// not change them. Regenerate deliberately with: go test ./cmd/pantalon -update
var update = flag.Bool("update", false, "rewrite golden files")

var binary string

func TestMain(m *testing.M) {
	flag.Parse()
	dir, err := os.MkdirTemp("", "pantalon-bin")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	binary = filepath.Join(dir, "pantalon")
	if out, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build failed: %v\n%s", err, out)
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

const header = "apiVersion: pantalon.kallan.dev/v1alpha1\nkind: TerraformConfiguration\n"

type cliCase struct {
	name  string
	args  []string
	env   []string
	files map[string]string // fixture written to a temp dir; if nil, run in examples/
	// gitChanges, when non-nil, makes the fixture a git repository: files are
	// committed, then these changes are applied and committed on top.
	gitChanges map[string]string
	subdir     string // run pantalon in this subdirectory of the fixture
}

// deleteFile as a gitChanges value removes the file.
const deleteFile = "\x00delete"

var cliCases = []cliCase{
	{name: "default-json"},
	{name: "yaml", args: []string{"--output-format=yaml"}},
	{name: "changed-dirs", args: []string{`--changed-dirs=["terraform/compute/environments/dev"]`}},
	{name: "changed-dir-parent", args: []string{`--changed-dirs=["terraform/compute"]`}},
	{name: "changed-dir-unrelated", args: []string{`--changed-dirs=["docs"]`}},
	{name: "changed-dir-outside-repo", args: []string{`--changed-dirs=["../x"]`}},
	{name: "changed-dirs-bad-json", args: []string{`--changed-dirs=nope`}},
	{name: "path-glob", args: []string{"--path-glob=terraform/data/**"}},
	{name: "path-glob-repeated", args: []string{"--path-glob=terraform/data/**/dev", "--path-glob=terraform/compute/**/prod"}},
	{name: "path-glob-no-match", args: []string{"--path-glob=nothing/**"}},
	{name: "selector-short", args: []string{"-l", "environment=prod"}},
	{name: "selector-set", args: []string{"--selector=environment in (dev,qa),component!=data"}},
	{name: "selector-bad", args: []string{"--selector=environment in"}},
	{name: "selector-empty", args: []string{"--selector="}},
	{name: "selector-twice", args: []string{"-l", "a=b", "--selector=c=d"}},
	{name: "filters-combined", args: []string{
		`--changed-dirs=["terraform/data","terraform/compute"]`,
		"--path-glob=terraform/**/dev", "-l", "component=data",
	}},
	{name: "empty-result-json", args: []string{"-l", "nope=nope"}},
	{name: "empty-result-yaml", args: []string{"-l", "nope=nope", "--output-format=yaml"}},
	{name: "bad-output-format", args: []string{"--output-format=xml"}},
	{name: "unknown-flag", args: []string{"--nope"}},
	{name: "help", args: []string{"--help"}},
	{name: "help-short", args: []string{"-h"}},
	{name: "version", args: []string{"--version"}},
	{
		name:  "no-configs",
		files: map[string]string{"README.md": "hi\n"},
	},
	{
		name: "full-config",
		files: map[string]string{"a/pantalon.yaml": header + `
metadata:
  name: a
  labels: {env: prod}
dependencies:
  paths: ["modules/**", "!modules/old"]
context:
  sa: x@y.z
`},
	},
	{
		name: "dependency-path-selects-config",
		args: []string{`--changed-dirs=["modules/shared"]`},
		files: map[string]string{
			"a/pantalon.yaml": header + "metadata: {name: a}\ndependencies: {paths: [\"modules/**\"]}\n",
			"b/pantalon.yaml": header + "metadata: {name: b}\n",
		},
	},
	{
		name: "changed-since",
		args: []string{"--changed-since=HEAD~1"},
		files: map[string]string{
			"README.md":         "hi\n",
			"a/pantalon.yaml":   header + "metadata: {name: a}\n",
			"a/main.tf":         "\n",
			"b/pantalon.yaml":   header + "metadata: {name: b}\n",
			"b/old.tf":          "\n",
			"c/pantalon.yaml":   header + "metadata: {name: c}\n",
			"d/pantalon.yaml":   header + "metadata: {name: d}\ndependencies: {paths: [\"modules/**\"]}\n",
			"modules/x/main.tf": "\n",
		},
		// a modified, b has a deleted file; c is untouched and must not be
		// selected by the root README change; d depends on modules.
		gitChanges: map[string]string{
			"README.md":         "changed\n",
			"a/main.tf":         "changed\n",
			"b/old.tf":          deleteFile,
			"modules/x/main.tf": "changed\n",
		},
	},
	{
		name: "changed-since-rename",
		args: []string{"--changed-since=HEAD~1"},
		files: map[string]string{
			"a/pantalon.yaml": header + "metadata: {name: a}\n",
			"a/moved.tf":      "resource {}\n",
			"b/pantalon.yaml": header + "metadata: {name: b}\n",
			"c/pantalon.yaml": header + "metadata: {name: c}\n",
		},
		// A file moved from a to b selects both.
		gitChanges: map[string]string{"a/moved.tf": deleteFile, "b/moved.tf": "resource {}\n"},
	},
	{
		name:   "changed-since-subdir",
		args:   []string{"--changed-since=HEAD~1"},
		subdir: "infra",
		files: map[string]string{
			"infra/a/pantalon.yaml": header + "metadata: {name: a}\n",
			"infra/a/main.tf":       "\n",
			"infra/b/pantalon.yaml": header + "metadata: {name: b}\n",
		},
		// Paths are relative to where pantalon runs; changes outside it are ignored.
		gitChanges: map[string]string{"infra/a/main.tf": "changed\n", "app/main.go": "\n"},
	},
	{
		name:  "changed-since-root-config",
		args:  []string{"--changed-since=HEAD~1"},
		files: map[string]string{"pantalon.yaml": header + "metadata: {name: root}\n", "README.md": "hi\n"},
		// A configuration at the root contains every file, including root files.
		gitChanges: map[string]string{"README.md": "changed\n"},
	},
	{
		name: "changed-since-unusual-file-names",
		args: []string{"--changed-since=HEAD~1"},
		files: map[string]string{
			"a/pantalon.yaml": header + "metadata: {name: a}\n",
			"b/pantalon.yaml": header + "metadata: {name: b}\n",
		},
		// A newline in a name must not be read as a second path, "b/x.tf".
		gitChanges: map[string]string{"a/evil\nb/x.tf": "\n", "a/-dash [1] *.tf": "\n"},
	},
	{
		name:       "changed-since-range",
		args:       []string{"--changed-since=HEAD~1..HEAD"},
		files:      map[string]string{"a/pantalon.yaml": header + "metadata: {name: a}\n"},
		gitChanges: map[string]string{"a/main.tf": "\n"},
	},
	{
		name:       "changed-since-symmetric-range",
		args:       []string{"--changed-since=HEAD~1...HEAD"},
		files:      map[string]string{"a/pantalon.yaml": header + "metadata: {name: a}\n"},
		gitChanges: map[string]string{"a/main.tf": "\n"},
	},
	{
		name:       "changed-since-tree",
		args:       []string{"--changed-since=HEAD:a"},
		files:      map[string]string{"a/pantalon.yaml": header + "metadata: {name: a}\n"},
		gitChanges: map[string]string{"a/main.tf": "\n"},
	},
	{
		name:       "changed-since-no-parent",
		args:       []string{"--changed-since=HEAD~2"},
		files:      map[string]string{"a/pantalon.yaml": header + "metadata: {name: a}\n"},
		gitChanges: map[string]string{},
	},
	{
		name:       "changed-since-no-changes",
		args:       []string{"--changed-since=HEAD"},
		files:      map[string]string{"a/pantalon.yaml": header + "metadata: {name: a}\n"},
		gitChanges: map[string]string{},
	},
	{
		name:       "changed-since-unknown-rev",
		args:       []string{"--changed-since=nope"},
		files:      map[string]string{"a/pantalon.yaml": header + "metadata: {name: a}\n"},
		gitChanges: map[string]string{},
	},
	{
		name:       "changed-since-option-injection",
		args:       []string{"--changed-since=--output=x"},
		files:      map[string]string{"a/pantalon.yaml": header + "metadata: {name: a}\n"},
		gitChanges: map[string]string{},
	},
	{
		name:  "changed-since-not-git-repo",
		args:  []string{"--changed-since=HEAD~1"},
		files: map[string]string{"a/pantalon.yaml": header + "metadata: {name: a}\n"},
	},
	{name: "changed-since-empty", args: []string{"--changed-since="}},
	{name: "changed-since-twice", args: []string{"--changed-since=a", "--changed-since=b"}},
	{name: "changed-since-with-changed-dirs", args: []string{"--changed-since=HEAD", `--changed-dirs=["a"]`}},
	{
		name: "duplicate-name",
		files: map[string]string{
			"a/pantalon.yaml": header + "metadata: {name: dup}\n",
			"b/pantalon.yaml": header + "metadata: {name: dup}\n",
		},
	},
	{
		name:  "unknown-field-warning",
		files: map[string]string{"a/pantalon.yaml": header + "metadata: {name: a}\nfromTheFuture: true\n"},
	},
	{
		name:  "unknown-field-warning-github-actions",
		env:   []string{"GITHUB_ACTIONS=true"},
		files: map[string]string{"a/pantalon.yaml": header + "metadata: {name: a}\nfromTheFuture: true\n"},
	},
	{
		name:  "misspelt-required-field",
		files: map[string]string{"a/pantalon.yaml": header + "metadta: {name: a}\n"},
	},
	{
		name:  "decode-error-with-unknown-field",
		files: map[string]string{"a/pantalon.yaml": header + "metadata:\n  name: a\n  labels: [x]\ncontxt: {}\n"},
	},
	{
		name:  "invalid-name",
		files: map[string]string{"a/pantalon.yaml": header + "metadata: {name: Not_Valid}\n"},
	},
	{
		name:  "non-string-label",
		files: map[string]string{"a/pantalon.yaml": header + "metadata:\n  name: a\n  labels:\n    version: 1.10\n"},
	},
	{
		name:  "wrong-kind",
		files: map[string]string{"a/pantalon.yaml": "apiVersion: pantalon.kallan.dev/v1alpha1\nkind: Other\nmetadata: {name: a}\n"},
	},
	{
		name:  "invalid-yaml",
		files: map[string]string{"a/pantalon.yaml": "metadata: [unclosed\n"},
	},
	{
		name:  "yaml-anchor",
		files: map[string]string{"a/pantalon.yaml": header + "metadata: &m {name: a}\n"},
	},
	{
		name:  "bad-dependency-path",
		files: map[string]string{"a/pantalon.yaml": header + "metadata: {name: a}\ndependencies: {paths: [\"../x\"]}\n"},
	},
	{
		name: "stops-descent-at-first-match",
		files: map[string]string{
			"a/pantalon.yaml":     header + "metadata: {name: a}\n",
			"a/sub/pantalon.yaml": header + "metadata: {name: nested}\n",
		},
	},
}

var logTimestamp = regexp.MustCompile(`(?m)^\d{4}/\d\d/\d\d \d\d:\d\d:\d\d `)

func runCLI(t *testing.T, c cliCase) string {
	t.Helper()
	dir := t.TempDir()
	if c.files == nil {
		abs, err := filepath.Abs("../../examples")
		require.NoError(t, err)
		dir = abs
	}
	writeFiles(t, dir, c.files)

	if c.gitChanges != nil {
		gitCommit(t, dir, "base")
		for name, content := range c.gitChanges {
			p := filepath.Join(dir, name)
			if content == deleteFile {
				require.NoError(t, os.Remove(p))
				continue
			}
			require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
			require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
		}
		gitCommit(t, dir, "change")
	}

	cmd := exec.Command(binary, c.args...)
	cmd.Dir = filepath.Join(dir, c.subdir)
	// Stop git finding a repository above the fixture, e.g. when TMPDIR is in one.
	cmd.Env = append(gitEnv(), "GITHUB_ACTIONS=", "GIT_CEILING_DIRECTORIES="+filepath.Dir(dir))
	cmd.Env = append(cmd.Env, c.env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	code := 0
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		require.True(t, errors.As(err, &ee), "run: %v", err)
		code = ee.ExitCode()
	}

	// The log package timestamps stderr lines; that is noise, not contract.
	stderrText := logTimestamp.ReplaceAllString(stderr.String(), "")
	return fmt.Sprintf("exit: %d\n--- stdout ---\n%s--- stderr ---\n%s", code, stdout.String(), stderrText)
}

// gitEnv is the environment without inherited GIT_* variables (a git hook
// running the tests may set GIT_DIR, which would redirect every git command)
// and isolated from the user's git configuration.
func gitEnv() []string {
	env := make([]string, 0)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			env = append(env, kv)
		}
	}
	return append(env,
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
	)
}

// git runs git in dir with gitEnv.
func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = gitEnv()
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
}

// gitCommit commits everything in dir, creating the repository if needed.
func gitCommit(t *testing.T, dir, msg string) {
	t.Helper()
	git(t, dir, "init", "-q")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "--allow-empty", "-m", msg)
}

// A submodule bump is reported by git as one path, the submodule itself. It
// must select configurations depending on it and configurations inside it.
func TestCLIChangedSinceSubmodule(t *testing.T) {
	sub := t.TempDir()
	writeFiles(t, sub, map[string]string{
		"main.tf":           "\n",
		"net/pantalon.yaml": header + "metadata: {name: inside-submodule}\n",
	})
	gitCommit(t, sub, "v1")

	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"a/pantalon.yaml": header + "metadata: {name: depends-on-submodule}\ndependencies: {paths: [vendor/mods]}\n",
		"b/pantalon.yaml": header + "metadata: {name: unrelated}\n",
	})
	git(t, dir, "init", "-q")
	git(t, dir, "-c", "protocol.file.allow=always", "submodule", "add", "-q", sub, "vendor/mods")
	gitCommit(t, dir, "base")

	writeFiles(t, sub, map[string]string{"main.tf": "changed\n"})
	gitCommit(t, sub, "v2")
	git(t, filepath.Join(dir, "vendor/mods"), "pull", "-q", "origin", "HEAD")
	gitCommit(t, dir, "bump")

	cmd := exec.Command(binary, "--changed-since=HEAD~1", "--output-format=yaml")
	cmd.Dir = dir
	cmd.Env = append(gitEnv(), "GIT_CEILING_DIRECTORIES="+filepath.Dir(dir))
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	assert.Contains(t, string(out), "name: depends-on-submodule")
	assert.Contains(t, string(out), "name: inside-submodule")
	assert.NotContains(t, string(out), "name: unrelated")
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		p := filepath.Join(dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
	}
}

func TestCLIGolden(t *testing.T) {
	for _, c := range cliCases {
		t.Run(c.name, func(t *testing.T) {
			got := runCLI(t, c)
			path := filepath.Join("..", "..", "testdata", "golden", c.name+".golden")
			if *update {
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
				require.NoError(t, os.WriteFile(path, []byte(got), 0o644))
				return
			}
			want, err := os.ReadFile(path)
			require.NoError(t, err, "missing golden; run with -update")
			require.Equal(t, string(want), got)
		})
	}
}

// TestJSONSchema pins the JSON keys independently of the goldens, so a
// carelessly regenerated golden cannot approve a renamed field.
func TestJSONSchema(t *testing.T) {
	out := runCLI(t, cliCase{name: "schema", files: map[string]string{
		"a/pantalon.yaml": header + "metadata: {name: a}\ndependencies: {paths: [x]}\n",
	}})
	body := strings.TrimSuffix(strings.SplitN(strings.SplitN(out, "--- stdout ---\n", 2)[1], "--- stderr ---", 2)[0], "\n")
	var items []map[string]any
	require.NoError(t, json.Unmarshal([]byte(body), &items))
	require.Len(t, items, 1)
	keys := make([]string, 0)
	for k := range items[0] {
		keys = append(keys, k)
	}
	require.ElementsMatch(t, []string{"name", "path", "dir", "labels", "dependencies", "context"}, keys)
}
