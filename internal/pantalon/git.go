package pantalon

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// GitChangedFiles returns the files that differ between rev and HEAD, as
// slash-separated paths relative to the current directory, which pantalon
// treats as the root; files outside it are omitted. Deleted files are
// included, and a renamed file is reported at both its old and new path.
func GitChangedFiles(rev string) ([]string, error) {
	if rev == "" {
		return nil, errors.New("revision must not be empty")
	}
	// rev comes from CI templating; never let it be parsed as a git option.
	if strings.HasPrefix(rev, "-") {
		return nil, fmt.Errorf("revision %q must not start with '-'", rev)
	}

	// diff-tree is plumbing: unlike "git diff" it ignores user diff config and
	// never falls back to comparing files outside a repository. --relative
	// makes paths relative to the current directory. -z stops git
	// quoting unusual file names; "--" stops rev being read as a path.
	cmd := exec.Command("git", "diff-tree", "-r", "--relative", "--name-only", "--no-renames", "-z", rev, "HEAD", "--")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("git diff against %q failed: %s (in a shallow clone, fetch enough history to include it)", rev, msg)
	}

	files := strings.Split(stdout.String(), "\x00")
	return files[:len(files)-1], nil // output ends with a NUL
}
