package render

import (
	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/sessionguard"
)

// WalledPreparer is a [Runtime] whose program reads its home from a variable and writes
// into that home, such as Codex. A walled run writes such a home on this machine before
// the join: a new folder that the session writes, and over it, bound read-only, the parts
// that the session may not change. A runtime whose home qory run agent-env makes inside
// the container is an [AgentHomer] instead.
type WalledPreparer interface {
	Runtime
	// WalledHome is the variable that the program reads its home from, such as CODEX_HOME,
	// and the folder in the wall where a walled run binds the writable home and that the run
	// sets the variable to.
	WalledHome() (variable, folder string)
	// StartDirs are the folders that args, a walled run's arguments, start the program in,
	// for [WalledRun.WorkDirs].
	StartDirs(args []string) []string
	// AllowedSkills are the skills of res that a walled run may load, for
	// [WalledRun.Skills].
	AllowedSkills(res *compose.Result) []string
	// WriteWalledHome makes the folder files, which must not exist, and writes into it each
	// part of run's home that the run binds read-only, from dir, the runtime's directory of
	// the composed home. It returns the binds.
	WriteWalledHome(dir, files string, run WalledRun) ([]Bound, error)
}

// Bound is one file or folder that a walled run of a [WalledPreparer] binds read-only at
// Target: a part of the run's home, or a folder of the runtime's system settings.
type Bound struct {
	// Path is the path under the home, such as config.toml, [HarnessHomeFile] or rules, or
	// the name of a folder of system settings in the folder
	// [WalledPreparer.WriteWalledHome] writes.
	Path string
	// Source is the file or folder on this machine, in the folder
	// [WalledPreparer.WriteWalledHome] writes, which shares no path with any other mount of
	// the run.
	Source string
	// Target is the path in the wall: Path under the home, or a folder of
	// [WalledRun.System].
	Target string
	// Dir marks a folder.
	Dir bool
}

// WalledRun is what [WalledPreparer.WriteWalledHome] needs to know of the run.
type WalledRun struct {
	// Projects are the paths where the run's checkout is in the wall.
	Projects []string
	// Checkouts are the folders on this machine that the wall shows at Projects, where the
	// runtime reads the skills of a project.
	Checkouts []string
	// WorkDirs are the paths in the wall of the folder the program starts in, the run's
	// working folder, at each path where the wall shows it, as given and with its links
	// resolved, and those of each folder that an argument of the run names, see
	// [WalledPreparer.StartDirs].
	WorkDirs []string
	// Skills are the skills the run may load, from [WalledPreparer.AllowedSkills]. With
	// stack.AllSkills, the run may load every skill of the home's skills folder.
	Skills []string
	// Access is what the run may do on its target, stack.AccessRead or
	// stack.AccessWrite.
	Access string
	// Read are the places of a run whose access is read, which the home limits the session
	// to.
	Read ReadPlaces
	// Guard are the limits of the session that starts on the home, for a [HomeGuard], nil
	// for a session with none.
	Guard *sessionguard.Rules
	// LinkRoots are the folders, besides the composed home, that a link in the composed
	// home may lead into for the copy of its skills, rules and agents: every folder the
	// compose read a module from and qory's module cache, compose.Result.SourceDirs. A
	// link to anywhere else fails the write.
	LinkRoots []string
	// HarnessHome is the path of the harness home as the session sees it, the value the
	// session gets as QORY_HARNESS_HOME, for [HarnessHomeFile]. With none, the write fails.
	HarnessHome string
	// System are the folders in the wall where the runtime reads its system settings, the
	// system_config of its descriptor, such as /etc/codex.
	System []string
	// Descriptor is the path of this machine's descriptor of the runtime as a person reads
	// it, for a refusal of what the descriptor leaves out.
	Descriptor string
}
