package reviewfiles

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// globMatcher is what tells whether a glob takes the file at p, a path below its folder, as
// ripgrep's --glob does: * and ? match within a name, ** as a whole part of a path any
// folders, {a,b} either text and [a-z] one character. A glob with no / matches the name of
// a file at any depth, and one with a / the path below the folder. With a ! first, it takes
// each file but those that match and those in a folder that matches. An empty glob takes
// every file.
func globMatcher(glob string) (func(p string) bool, error) {
	if glob == "" {
		return func(string) bool { return true }, nil
	}
	glob, not := strings.CutPrefix(glob, "!")
	glob, folder := strings.CutSuffix(glob, "/")
	start := "(?:.*/)?"
	if strings.Contains(glob, "/") {
		glob, start = strings.TrimPrefix(glob, "/"), ""
	}
	if glob == "" {
		return nil, errors.New("no name")
	}
	expr, err := globExpression(glob)
	if err != nil {
		return nil, err
	}
	end := ""
	switch {
	case folder:
		end = "/.*"
	case not:
		end = "(?:/.*)?"
	}
	re, err := regexp.Compile("(?s)^" + start + "(?:" + expr + ")" + end + "$")
	if err != nil {
		return nil, errors.New("a range such as [z-a]")
	}
	return func(p string) bool { return re.MatchString(p) != not }, nil
}

// globExpression is glob, with no ! and no / around it, as a regular expression.
func globExpression(glob string) (string, error) {
	var b strings.Builder
	runes, depth := []rune(glob), 0
	at := func(i int) rune {
		if i < 0 || i >= len(runes) {
			return '/'
		}
		return runes[i]
	}
	// ends reports whether a part of a path starts after c, or ends before it.
	ends := func(c rune) bool { return c == '/' || depth > 0 && strings.ContainsRune("{,}", c) }
	for i := 0; i < len(runes); i++ {
		switch c := runes[i]; {
		case c == '*' && at(i+1) == '*' && ends(at(i-1)) && ends(at(i+2)):
			i++
			if i+1 < len(runes) && runes[i+1] == '/' {
				i++
				b.WriteString("(?:.*/)?")
			} else {
				b.WriteString(".*")
			}
		case c == '*':
			b.WriteString("[^/]*")
		case c == '?':
			b.WriteString("[^/]")
		case c == '[':
			i++
			b.WriteString("[")
			if at(i) == '!' || at(i) == '^' {
				i++
				b.WriteString("^/")
			}
			for first := true; first || at(i) != ']'; first = false {
				if i >= len(runes) {
					return "", errors.New("a [ with no ]")
				}
				if runes[i] != '-' {
					b.WriteString(fmt.Sprintf(`\x{%x}`, runes[i]))
				} else if first || at(i+1) == ']' {
					b.WriteString("\\-")
				} else {
					b.WriteString("-")
				}
				i++
			}
			b.WriteString("]")
		case c == '{':
			depth++
			b.WriteString("(?:")
		case c == ',' && depth > 0:
			b.WriteString("|")
		case c == '}':
			if depth--; depth < 0 {
				return "", errors.New("a } with no {")
			}
			b.WriteString(")")
		case c == '\\':
			if i++; i == len(runes) {
				return "", errors.New("a \\ at the end")
			}
			b.WriteString(regexp.QuoteMeta(string(runes[i])))
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	if depth > 0 {
		return "", errors.New("a { with no }")
	}
	return b.String(), nil
}
