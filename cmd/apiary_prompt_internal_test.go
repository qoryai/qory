package cmd

import (
	"testing"
	"time"

	"github.com/creack/pty"
)

// TestHideTypingTurnsOffSuspending types Ctrl-Z and Ctrl-Y at a hidden prompt: they are
// characters of the line and suspend nothing.
func TestHideTypingTurnsOffSuspending(t *testing.T) {
	person, tty, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tty.Close(); person.Close() })
	show, err := hideTyping(tty)
	if err != nil {
		t.Fatal(err)
	}
	defer show()
	const typed = "a\x1ab\x19c"
	if _, err := person.WriteString(typed + "\n"); err != nil {
		t.Fatal(err)
	}
	line := make(chan string, 1)
	go func() {
		got, _ := readTypedLine(tty)
		line <- got
	}()
	select {
	case got := <-line:
		if got != typed {
			t.Errorf("the line is %q, want %q", got, typed)
		}
	case <-time.After(10 * time.Second):
		t.Error("the line does not arrive")
	}
}
