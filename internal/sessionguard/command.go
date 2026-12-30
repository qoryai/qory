package sessionguard

import (
	"fmt"
	"strings"
)

// matches reports whether words, a simple command, match form, whose * is any text and
// whose \* is the character *. The words are joined with sep, and so are those of form: with
// a sep that no word has, a space in a quoted word is no end of a word; with a space, it is
// one. Quotes in form only show how to type it. As on Claude Code, a form whose only * is a
// last word also matches the command with no such word.
func matches(form string, words []string, sep string) bool {
	// A NUL, which no form has, stands for \* until form is split at each other *.
	form = strings.NewReplacer("'", "", `\*`, "\x00").Replace(form)
	typed := strings.NewReplacer(" ", sep, "\x00", "*")
	text := strings.Join(words, sep)
	if bare, ok := strings.CutSuffix(form, " *"); ok && !strings.Contains(bare, "*") && text == typed.Replace(bare) {
		return true
	}
	parts := strings.Split(form, "*")
	for i := range parts {
		parts[i] = typed.Replace(parts[i])
	}
	if len(parts) == 1 {
		return text == parts[0]
	}
	rest, ok := strings.CutPrefix(text, parts[0])
	if !ok {
		return false
	}
	last := parts[len(parts)-1]
	for _, part := range parts[1 : len(parts)-1] {
		i := strings.Index(rest, part)
		if i < 0 {
			return false
		}
		rest = rest[i+len(part):]
	}
	return strings.HasSuffix(rest, last)
}

// split returns the simple commands of text, each as the words that the shell passes on,
// split at ; & && | || and a line break. It reads plain words and quoted text alone, and
// returns a refusal for all else, which a shell could turn into another command: a redirect,
// a variable, a substitution, a group, a wildcard, a backslash, a comment, and a quote with
// no end.
func split(text string) ([][]string, error) {
	var commands [][]string
	var words []string
	var word strings.Builder
	inWord := false
	endWord := func() {
		if inWord {
			words = append(words, word.String())
			word.Reset()
			inWord = false
		}
	}
	unread := func(what string) error { return fmt.Errorf(textUnread, Shown(what)) }
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case c == ' ' || c == '\t':
			endWord()
		case c == '\n' || c == ';' || c == '&' || c == '|':
			endWord()
			// A line break or a ; may follow a whole command; an operator joins two.
			joins := c == '&' || c == '|'
			if joins && i+1 < len(text) && text[i+1] == c {
				i++
			}
			if len(words) == 0 {
				if c == '\n' {
					continue
				}
				return nil, unread(string(c))
			}
			commands, words = append(commands, words), nil
			if joins && strings.TrimSpace(text[i+1:]) == "" {
				return nil, unread(string(c))
			}
		case c == '\'' || c == '"':
			end := strings.IndexByte(text[i+1:], c)
			if end < 0 {
				return nil, unread(text[i:])
			}
			quoted := text[i+1 : i+1+end]
			if bad := strings.IndexAny(quoted, "$`\\"); c == '"' && bad >= 0 {
				return nil, unread(quoted[bad : bad+1])
			}
			if strings.ContainsRune(quoted, 0) {
				return nil, unread("\x00")
			}
			word.WriteString(quoted)
			inWord = true
			i += end + 1
		case c < ' ' || c == 0x7f || strings.IndexByte("$`\\<>(){}*?[]", c) >= 0 || !inWord && strings.IndexByte("#~=!", c) >= 0:
			return nil, unread(string(c))
		default:
			word.WriteByte(c)
			inWord = true
		}
	}
	endWord()
	if len(words) > 0 {
		commands = append(commands, words)
	}
	if len(commands) == 0 {
		return nil, unread(text)
	}
	return commands, nil
}
