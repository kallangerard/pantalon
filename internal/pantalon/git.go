package pantalon

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"path"
	"strings"
)

// gitlinkMode is the mode git gives a submodule entry in a tree.
const gitlinkMode = "160000"

// GitChangedDirs returns the directories containing files that differ between
// rev and HEAD, and separately the changed submodules, relative to the
// current directory, which pantalon treats as the root; changes outside it
// are omitted. Deleted files are included, and a renamed file counts at both
// its old and new path. Each path is returned once.
func GitChangedDirs(rev string) (dirs, submodules []string, err error) {
	base, err := resolveCommit(rev)
	if err != nil {
		return nil, nil, err
	}

	// diff-tree is plumbing: unlike "git diff" it ignores user diff config and
	// never falls back to comparing files outside a repository. --relative
	// makes paths relative to the current directory; -z stops git quoting
	// unusual file names; --raw gives modes, to recognise submodules.
	out, err := runGit("diff-tree", "-r", "--relative", "--raw", "--no-renames", "-z", base, "HEAD", "--")
	if err != nil {
		return nil, nil, err
	}

	// Each entry is ":<old mode> <new mode> <old sha> <new sha> <status>\0<path>\0".
	fields := strings.Split(out, "\x00")
	seen := map[string]bool{}
	dirs, submodules = make([]string, 0), make([]string, 0)
	for i := 0; i+1 < len(fields); i += 2 {
		meta, name := strings.Fields(fields[i]), fields[i+1]
		if len(meta) < 2 {
			return nil, nil, fmt.Errorf("unexpected git diff-tree output %q", fields[i])
		}
		if strings.TrimPrefix(meta[0], ":") == gitlinkMode || meta[1] == gitlinkMode {
			submodules = append(submodules, name)
			continue
		}
		if dir := path.Dir(name); !seen[dir] {
			seen[dir] = true
			dirs = append(dirs, dir)
		}
	}
	return dirs, submodules, nil
}

// resolveCommit resolves rev to a single commit hash. This rejects ranges such
// as "A..B", which diff-tree would otherwise silently treat as no changes.
func resolveCommit(rev string) (string, error) {
	if rev == "" {
		return "", errors.New("revision must not be empty")
	}
	// --end-of-options stops a rev from CI templating being read as an option.
	out, err := runGit("rev-parse", "--verify", "--quiet", "--end-of-options", rev+"^{commit}")
	var notFound *exitWithoutMessage
	if errors.As(err, &notFound) {
		return "", fmt.Errorf("revision %q does not name a single commit (ranges such as A..B are not supported); in a shallow clone, fetch enough history to include it", rev)
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// exitWithoutMessage is a git failure that printed nothing to stderr.
type exitWithoutMessage struct{ err error }

func (e *exitWithoutMessage) Error() string { return e.err.Error() }

// runGit runs git and returns its stdout. On failure the error is git's own
// stderr, so its advice (e.g. safe.directory) can be followed as printed.
func runGit(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			return "", fmt.Errorf("running git: %w", err)
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			return "", &exitWithoutMessage{err}
		}
		return "", fmt.Errorf("git %s: %s", args[0], msg)
	}
	return stdout.String(), nil
}
