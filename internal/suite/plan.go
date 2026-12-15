// Package suite runs the full suite of a run's repository after the agent's session.
//
// [Command] builds the after step of a session: a script that clones the commit that HEAD has
// when the session ends and runs the full suite's command on the clone. [Judge] reads the files
// that the script wrote and how the step ended, and [ReadRefused] reads the hosts that the
// proxy refused while it ran. The command comes from the commands of the repository's
// qory.yaml, and the suite is judged by its exit status.
package suite

// Full is the full suite of a repository: the command that runs its whole test suite.
type Full struct {
	Command string
}
