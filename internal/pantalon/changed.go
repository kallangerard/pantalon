package pantalon

import (
	"encoding/json"
	"errors"
	"path"
	"path/filepath"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

var ErrChangedDirOutsideRepo = errors.New("changed dir must be relative to the repository root")

// ParseChangedDirs parses a JSON array of changed directories and
// normalises each to a clean, slash-separated path relative to the repository
// root, so "a/dev/", "./a/dev" and "a/dev" are equivalent and "" becomes ".".
func ParseChangedDirs(j []byte) ([]string, error) {
	var actualPaths []string
	err := json.Unmarshal(j, &actualPaths)
	if err != nil {
		return nil, err
	}

	var errs []error

	for i, p := range actualPaths {
		p = path.Clean(filepath.ToSlash(p))
		if path.IsAbs(p) || p == ".." || strings.HasPrefix(p, "../") {
			errs = append(errs, errors.New(actualPaths[i]+": "+ErrChangedDirOutsideRepo.Error()))
			continue
		}
		actualPaths[i] = p
	}

	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return actualPaths, nil
}

// ChangedFiles filters the list of unfiltered configuration files based on the list of changed directories.
//
// A configuration is selected when a changed directory is within its own
// directory (or contains it), or matches its dependencies.paths.
func ChangedFiles(allItems []ConfigurationItem, changedDirs []string) ([]ConfigurationItem, error) {
	return selectChanged(allItems, nil, changedDirs)
}

// ChangedDirsWithin filters configurations by the directories that contain
// changed files, such as those from GitChangedDirs. A directory selects a
// configuration when it is within the configuration's directory, or matches
// dependencies.paths.
//
// Unlike ChangedFiles, a directory never selects the configurations below it,
// so a changed README.md at the repository root (dir ".") selects nothing.
// The exception is opaque, for directories such as submodules whose whole
// contents may have changed: those also select configurations below them.
func ChangedDirsWithin(allItems []ConfigurationItem, dirs, opaque []string) ([]ConfigurationItem, error) {
	return selectChanged(allItems, dirs, opaque)
}

// selectChanged keeps configurations matched by any of dirs or parentDirs.
// A parentDir also matches the configurations below it.
func selectChanged(allItems []ConfigurationItem, dirs, parentDirs []string) ([]ConfigurationItem, error) {
	filteredCfgs := make([]ConfigurationItem, 0)

	for _, cfg := range allItems {
		matched, err := anyChanged(cfg, dirs, false)
		if err == nil && !matched {
			matched, err = anyChanged(cfg, parentDirs, true)
		}
		if err != nil {
			return nil, err
		}
		if matched {
			filteredCfgs = append(filteredCfgs, cfg)
		}
	}

	return filteredCfgs, nil
}

// anyChanged reports whether any of dirs selects cfg. With includeParents, a
// dir containing the configuration's directory selects it too.
func anyChanged(cfg ConfigurationItem, dirs []string, includeParents bool) (bool, error) {
	for _, dir := range dirs {
		if isWithin(dir, cfg.Dir) || (includeParents && isWithin(cfg.Dir, dir)) {
			return true, nil
		}
		if cfg.Dependencies != nil {
			matched, err := matchesDependencyPaths(dir, cfg.Dependencies.Paths)
			if matched || err != nil {
				return matched, err
			}
		}
	}
	return false, nil
}

// isWithin reports whether dir equals parent or is a descendant of it,
// comparing whole path segments so "a/b-2" is not treated as being within
// "a/b". Both paths must be clean and slash-separated.
func isWithin(dir, parent string) bool {
	return parent == "." || dir == parent || strings.HasPrefix(dir, parent+"/")
}

// matchesDependencyPaths reports whether dir matches the patterns, following
// GitHub Actions paths filters: patterns are evaluated in order, a "!" prefix
// excludes, and the last matching pattern wins. Each pattern matches a
// directory and everything below it.
func matchesDependencyPaths(dir string, patterns []string) (bool, error) {
	matched := false
	for _, p := range patterns {
		pattern, negated := strings.CutPrefix(p, "!")
		pattern = path.Clean(pattern)

		ok, err := matchesDir(pattern, dir)
		if err != nil {
			return false, err
		}
		if ok {
			matched = !negated
		}
	}
	return matched, nil
}

// matchesDir reports whether dir matches pattern or is below a directory that does.
func matchesDir(pattern, dir string) (bool, error) {
	if pattern == "." {
		return true, nil
	}
	if ok, err := doublestar.Match(pattern, dir); ok || err != nil {
		return ok, err
	}
	return doublestar.Match(pattern+"/**", dir)
}
