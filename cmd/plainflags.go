package cmd

import (
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// plainFlag is the value of an on/off flag without its IsBoolFlag method: with that method,
// pflag prints --json[=true|false], not --json.
type plainFlag struct{ pflag.Value }

// PlainFlags makes c's help print each on/off flag as --json. The flags still parse, and a
// second call changes nothing.
func PlainFlags(c *cobra.Command) {
	plain := func(f *pflag.Flag) {
		if f.Value.Type() == "bool" {
			f.Value = plainFlag{f.Value}
		}
	}
	c.LocalFlags().VisitAll(plain)
	c.InheritedFlags().VisitAll(plain)
}
