package commitcopy

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// The variables that keep the member's tools apart from the copy: mise reads a mise.toml of a
// folder that it trusts alone, and the clone is a new folder; Docker Compose gives what it
// makes the name of the project.
const (
	miseTrusted    = "MISE_TRUSTED_CONFIG_PATHS"
	composeProject = "COMPOSE_PROJECT_NAME"
)

// move is a path of the member's and the one that a copy has in its place.
type move struct{ from, to string }

// environment is env for the commands in clone: every variable has its paths after moves, mise
// trusts clone besides what the member trusts, and project is the project of Docker Compose, in
// place of the member's.
func environment(env []string, moves []move, clone, project string) []string {
	longestFirst(moves)
	trusted := clone
	var out []string
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		value = moved(value, moves)
		switch name {
		case composeProject:
		case miseTrusted:
			if value != "" {
				trusted += ":" + value
			}
		default:
			out = append(out, name+"="+value)
		}
	}
	return append(out, miseTrusted+"="+trusted, composeProject+"="+project)
}

// movesOf are the moves of checkout and of its main checkout main to to, one for each of their
// [spellings]: a member in a linked worktree can have a tool of the main checkout.
func movesOf(env []string, checkout, main, to string) []move {
	var moves []move
	for _, from := range append(spellings(env, checkout), spellings(env, main)...) {
		moves = append(moves, move{from, to})
	}
	return moves
}

// spellings are the paths of checkout: as given, with links resolved, and
// as the member's shell has it in PWD, since git resolves the links of the path it prints.
func spellings(env []string, checkout string) []string {
	paths := []string{checkout}
	if real, err := filepath.EvalSymlinks(checkout); err == nil {
		paths = append(paths, real)
		for _, kv := range env {
			pwd, ok := strings.CutPrefix(kv, "PWD=")
			if !ok {
				continue
			}
			at, err := filepath.EvalSymlinks(pwd)
			if err != nil {
				continue
			}
			if at == real {
				paths = append(paths, pwd)
			} else if below, ok := strings.CutPrefix(at, real+"/"); ok {
				if top, ok := strings.CutSuffix(pwd, "/"+below); ok {
					paths = append(paths, top)
				}
			}
		}
	}
	return paths
}

// longestFirst sorts moves for [moved]: one path can be below another.
func longestFirst(moves []move) []move {
	slices.SortStableFunc(moves, func(a, b move) int { return len(b.from) - len(a.from) })
	return moves
}

// option is a short option that stands before a path with nothing between them, such as -I.
var option = regexp.MustCompile(`(^|\s)-[A-Za-z]$`)

// moved is value after moves, each where no character of a name stands before or after its
// path: /work/shop is not in /srv/work/shop or in /work/shop-api.
func moved(value string, moves []move) string {
	if !slices.ContainsFunc(moves, func(m move) bool { return strings.Contains(value, m.from) }) {
		return value
	}
	var b strings.Builder
	for i := 0; i < len(value); {
		n, to := 0, ""
		for _, m := range moves {
			rest, ok := strings.CutPrefix(value[i:], m.from)
			if ok && (rest == "" || !inName(rest[0])) && (i == 0 || !inName(value[i-1]) || option.MatchString(value[max(0, i-3):i])) {
				n, to = len(m.from), m.to
				break
			}
		}
		if n > 0 {
			b.WriteString(to)
			i += n
			continue
		}
		b.WriteByte(value[i])
		i++
	}
	return b.String()
}

// inName reports whether c is a character of a file's name, or a part of one outside ASCII.
func inName(c byte) bool {
	return c >= 0x80 || c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || strings.IndexByte("_.~-", c) >= 0
}
