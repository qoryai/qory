package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/charmbracelet/x/term"
	"golang.org/x/sys/unix"
)

// prompter asks a person at a terminal: it reads what they type from in and prints its
// prompts to out.
type prompter struct {
	in  *os.File
	out io.Writer
}

// say prints one line.
func (p *prompter) say(line string) { fmt.Fprintln(p.out, line) }

// ask prints prompt and returns the line the person types, without its line ending. With
// hidden the terminal does not show what they type. The terminal's settings are back when
// ask returns, also once ctx ends. ctx's end and the end of the input are [errStopped]. At
// ctx's end what they typed is dropped, so it does not reach the shell's prompt.
func (p *prompter) ask(ctx context.Context, prompt string, hidden bool) (string, error) {
	if hidden {
		show, err := hideTyping(p.in)
		if err != nil {
			return "", fmt.Errorf("Run this in another terminal: this one shows what you type: %w.", err)
		}
		defer show()
	}
	fmt.Fprint(p.out, prompt)
	type read struct {
		line string
		err  error
	}
	done := make(chan read, 1)
	go func() {
		line, err := readTypedLine(p.in)
		done <- read{line, err}
	}()
	select {
	case <-ctx.Done():
		_ = dropTyped(p.in)
		p.say("")
		return "", errStopped
	case r := <-done:
		if hidden || r.err != nil {
			p.say("")
		}
		if r.err != nil {
			return "", errStopped
		}
		return r.line, nil
	}
}

// hideTyping turns off that the terminal f shows what a person types, and returns the
// function that puts its settings back. It turns off the keys that suspend qory too: the
// shell would show the typing again, and still show it once qory goes on.
func hideTyping(f *os.File) (func(), error) {
	before, err := term.GetState(f.Fd())
	if err != nil {
		return nil, err
	}
	hidden := *before
	hidden.Lflag &^= unix.ECHO
	hidden.Lflag |= unix.ICANON | unix.ISIG
	hidden.Iflag |= unix.ICRNL
	for _, key := range suspendKeys {
		hidden.Cc[key] = noKey
	}
	if err := term.SetState(f.Fd(), &hidden); err != nil {
		return nil, err
	}
	return func() { _ = term.Restore(f.Fd(), before) }, nil
}

// readTypedLine reads r up to a line ending, one byte at a time, so what follows stays for
// the next prompt.
func readTypedLine(r io.Reader) (string, error) {
	var line strings.Builder
	b := make([]byte, 1)
	for {
		n, err := r.Read(b)
		switch {
		case n == 1 && b[0] == '\n':
			return line.String(), nil
		case n == 1:
			line.WriteByte(b[0])
		case err != nil && !errors.Is(err, io.EOF):
			return "", err
		case err != nil && line.Len() > 0:
			return line.String(), nil
		case err != nil:
			return "", err
		}
	}
}
