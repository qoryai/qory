package preparation

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/qoryai/qory/internal/integration"
	"github.com/qoryai/qory/internal/render"
)

// AgentHome is the agent's configuration directory on a walled run of a runtime that is a
// [render.AgentHomer], such as Claude Code: a fixed path inside the container, which qory
// run agent-env makes. It is under /tmp, which an image
// usually has and any user may write, so it does not depend on the image's HOME or user;
// it is in the container alone, so nothing of it reaches the machine or the checkout, and
// it goes with the container.
const AgentHome = "/tmp/qory-agent-home"

// TempStore is the folder of the artifact files of a run that cannot write its checkout,
// in the agent's container, at one fixed path: qory artifact pull and push find it from
// any folder, and the Claude Code rules of a read run are written before the container
// starts.
const TempStore = "/tmp/qory-artifacts"

// Destinations is the folder that qory destination clone clones a run's destinations
// into, each at <system>/<path>, in the agent's container, at one fixed path: the Claude
// Code rules of a read run are written before the container starts.
const Destinations = "/tmp/qory-destinations"

// The words of the agent's home, which qory run agent-env prints after its name. Each
// is one format string, with the fix first.
const (
	textManaged        = "use an image without %s\n  %s reads settings there that apply over yours, so the run does not start"
	textManagedUnread  = "make %s readable for the agent's user in the image: %s reads settings there that apply over yours, and the check for them failed: %s"
	textHomeExists     = "remove %s from the image and from the setup commands\n  qory makes the agent's home only where nothing is, so the run does not start"
	textHomeNotEmpty   = "leave no program running that writes into %s\n  The agent's home held something once qory made it, so the run does not start; a program that the image or the setup commands started can write there"
	textHomeParentLink = "replace the symbolic link %s with a folder in the image: the agent's home %s is made only where no link leads"
	textHomeNotMade    = "let the agent's user make %s, then run again: the agent's home could not be made: %s"
)

// The words of [TempStore], which qory run agent-env prints after its name. Each is one
// format string, with the fix first.
const (
	textStoreExists     = "remove %s from the image: qory makes the folder of a run's artifact files only where nothing is, so a read run does not start"
	textStoreNotEmpty   = "leave no program of the image running that writes into %s: the folder of a run's artifact files contained something once qory made it, so a read run does not start"
	textStoreParentLink = "replace the symbolic link %s with a folder in the image: the folder of a run's artifact files, %s, is made only where no link leads"
	textStoreNotMade    = "let the agent's user make %s, then run again: the folder of a run's artifact files could not be made: %s"
)

// The words of [Destinations], which qory run agent-env prints after its name. Each is
// one format string: the fix on line 1, the cause on line 2.
const (
	textClonesExists     = "remove %s from the image\n  qory makes the folder of a run's clones only where nothing is, so a read run does not start"
	textClonesNotEmpty   = "leave no program of the image running that writes into %s\n  The folder of a run's clones contained something once qory made it, so a read run does not start"
	textClonesParentLink = "replace the symbolic link %s with a folder in the image\n  The folder of a run's clones, %s, is made only where no link leads"
	textClonesNotMade    = "let the agent's user make %s, then run again\n  The folder of a run's clones could not be made: %s"
)

// freshWords are the lines of [freshFolder] for one folder.
type freshWords struct{ exists, notEmpty, parentLink, notMade string }

// The lines of the agent's home, of [TempStore] and of [Destinations].
var (
	homeWords   = freshWords{textHomeExists, textHomeNotEmpty, textHomeParentLink, textHomeNotMade}
	storeWords  = freshWords{textStoreExists, textStoreNotEmpty, textStoreParentLink, textStoreNotMade}
	clonesWords = freshWords{textClonesExists, textClonesNotEmpty, textClonesParentLink, textClonesNotMade}
)

// FreshHome makes the agent's home, [AgentHome], new and empty when getenv sets the
// home variable of rt, the session's runtime, to it, as qory run does for a walled run
// of a runtime that is a [render.AgentHomer], and does nothing otherwise. qory run
// agent-env calls it last before the agent starts, after
// the setup commands, and it refuses anything at the home when it runs, such as a home
// the image holds or the setup commands made. It refuses first an image with anything at a
// system_config folder of rt, whose settings there no configuration
// directory replaces. These checks guard against what the image and the
// repository's files leave in place, not against a repository that acts against them:
// the image's programs and the repository's commands run as the agent's user in the
// agent's container, so a program they leave running can write in the home after
// FreshHome returns; against that, the boundary is the wall. Every error's text is ready
// for stderr: one line, or for [Destinations] the fix and the cause on two. With store, for a run that cannot write its checkout, it also
// makes [TempStore] and then [Destinations] new and empty with mode 0700, under the same
// rules: Claude Code reads permissions.additionalDirectories when it starts, and leaves
// out a folder that does not exist then.
func FreshHome(getenv func(string) string, store bool, rt Runtime) error {
	return freshHomeAt(getenv, AgentHome, store, TempStore, Destinations, rt)
}

// homeIsAt reports whether getenv sets the variable that rt's program reads its
// configuration directory from, its renderer's [render.AgentHomer.AgentHomeVariable], to
// home. It is false for a runtime whose renderer is no [render.AgentHomer].
func homeIsAt(getenv func(string) string, rt Runtime, home string) bool {
	r, err := render.Lookup(rt.Name)
	if err != nil {
		return false
	}
	h, ok := r.(render.AgentHomer)
	return ok && getenv(h.AgentHomeVariable()) == home
}

// freshHomeAt is [FreshHome] with the agent's home at home, and with store, the folders of
// a read run at storeDir and clones.
func freshHomeAt(getenv func(string) string, home string, store bool, storeDir, clones string, rt Runtime) error {
	if !homeIsAt(getenv, rt, home) {
		return nil
	}
	if err := agentHome(home, rt); err != nil {
		return err
	}
	if store {
		return readFolders(storeDir, clones)
	}
	return nil
}

// readFolders makes the folders of a read run, store, the folder of its artifact files,
// and clones, the folder of its clones, see [freshFolder], each with its lines.
func readFolders(store, clones string) error {
	if err := freshFolder(store, storeWords); err != nil {
		return err
	}
	return freshFolder(clones, clonesWords)
}

// agentHome refuses anything at a system_config folder of rt, the session's runtime, a
// link or a file too, and then makes path fresh, see [freshHome].
func agentHome(path string, rt Runtime) error {
	for _, dir := range rt.SystemConfig {
		if _, err := os.Lstat(dir); err == nil {
			return fmt.Errorf(textManaged, integration.Printable(dir), rt.Title)
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf(textManagedUnread, integration.Printable(dir), rt.Title, integration.Printable(err.Error()))
		}
	}
	return freshHome(path)
}

// freshHome makes path the agent's home, see [freshFolder].
func freshHome(path string) error { return freshFolder(path, homeWords) }

// freshFolder makes path an empty directory of mode 0700, with the lines of words. It
// refuses anything at path when it runs, a file, a folder or a link, which the image or
// the repository's commands put there, and a symbolic link in a folder above it. The
// directory is opened after Mkdir without following a link, refused unless it is empty,
// and given its mode through that open file, so a folder put at path in between is used
// only when it is empty, and then with mode 0700.
func freshFolder(path string, words freshWords) error {
	notMade := func(err error) error {
		return fmt.Errorf(words.notMade, integration.Printable(path), integration.Printable(err.Error()))
	}
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf(words.exists, integration.Printable(path))
	} else if !errors.Is(err, os.ErrNotExist) {
		return notMade(err)
	}
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		fi, err := os.Lstat(dir)
		if err != nil {
			return notMade(err)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf(words.parentLink, integration.Printable(dir), integration.Printable(path))
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	if err := os.Mkdir(path, 0o700); errors.Is(err, os.ErrExist) {
		return fmt.Errorf(words.exists, integration.Printable(path))
	} else if err != nil {
		return notMade(err)
	}
	madeHome(path)
	f, err := openDir(path)
	if err != nil {
		return notMade(err)
	}
	defer f.Close()
	if _, err := f.Readdirnames(1); err == nil {
		return fmt.Errorf(words.notEmpty, integration.Printable(path))
	} else if !errors.Is(err, io.EOF) {
		return notMade(err)
	}
	if err := f.Chmod(0o700); err != nil {
		return notMade(err)
	}
	return nil
}

// PrepareHome writes what the program of rt, the session's runtime, reads in the agent's
// home, [AgentHome], at its start, as its renderer's [render.HomePreparer.PrepareHome]
// writes it, and does nothing for a renderer that is none or when getenv does not set the
// home variable of rt to the agent's home. qory run agent-env calls it after [FreshHome],
// so the home is empty. A file already there, which a program of the image or the setup
// commands left running wrote, stops the run, as in [FreshHome].
func PrepareHome(getenv func(string) string, rt Runtime) error {
	return prepareHomeAt(getenv, AgentHome, rt)
}

// prepareHomeAt is [PrepareHome] with the agent's home at home.
func prepareHomeAt(getenv func(string) string, home string, rt Runtime) error {
	if !homeIsAt(getenv, rt, home) {
		return nil
	}
	r, err := render.Lookup(rt.Name)
	if err != nil {
		return err
	}
	p, ok := r.(render.HomePreparer)
	if !ok {
		return nil
	}
	err = p.PrepareHome(home, getenv)
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf(textHomeNotEmpty, integration.Printable(home))
	}
	return err
}

// The words of [LinkTranscripts], which qory run agent-env prints after its name. Each is
// one format string, with the fix first.
const (
	textLinkBad     = "point wall.helper at the Linux build of the qory that starts the run: the transcripts' folder %s or its place %s is not a relative path without a .. name"
	textLinkExists  = "leave no program running that writes into %s\n  Something was at %s when qory linked the agent's transcripts there, so the run does not start; a program that the image or the setup commands started can write there"
	textLinkNotMade = "let the agent's user write %s, then run again: the link of the agent's transcripts to %s could not be made: %s"
)

// LinkTranscripts makes folder in the agent's home, [AgentHome], a symbolic link to under
// below HOME, the place inside where Forager binds the run's transcript folder, so the
// program writes its transcripts into that folder of the machine. qory run agent-env
// calls it after [FreshHome], so the check of the home finds it empty. It does nothing
// when getenv does not set the home variable of rt, the session's runtime, to the agent's
// home, when folder is empty, when getenv sets no HOME, and when no mount is at the place
// or the read of the mounts failed. Without a mount there, Forager binds no transcript
// folder for the run: the program then writes its transcripts in the agent's home, and
// nothing the image has at the place reaches the agent.
func LinkTranscripts(getenv func(string) string, folder, under string, rt Runtime) error {
	if !homeIsAt(getenv, rt, AgentHome) {
		return nil
	}
	return linkTranscripts(AgentHome, getenv("HOME"), folder, under)
}

// linkTranscripts makes folder of the agent's home at agentHome a link to under below
// home, see [LinkTranscripts].
func linkTranscripts(agentHome, home, folder, under string) error {
	if folder == "" {
		return nil
	}
	if !Relative(folder) || !Relative(under) {
		return fmt.Errorf(textLinkBad, integration.Printable(folder), integration.Printable(under))
	}
	if !filepath.IsAbs(home) {
		return nil
	}
	target := filepath.Join(home, under)
	if info, err := readMountinfo(); err != nil || !Mounted(info, target) {
		return nil
	}
	link := filepath.Join(agentHome, folder)
	notMade := func(err error) error {
		if errors.Is(err, os.ErrExist) || errors.Is(err, syscall.ENOTDIR) {
			return fmt.Errorf(textLinkExists, integration.Printable(agentHome), integration.Printable(link))
		}
		return fmt.Errorf(textLinkNotMade, integration.Printable(link), integration.Printable(target), integration.Printable(err.Error()))
	}
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		return notMade(err)
	}
	if err := os.Symlink(target, link); err != nil {
		return notMade(err)
	}
	return nil
}

// OpenSavedResults returns args, the arguments of the launch, with the ones that let the
// session of rt read the long tool results that its program saves in the transcript
// folder, see [render.TranscriptLinker.SavedResults], and makes the folder of those files:
// Claude Code leaves out an added folder that does not exist when it starts. folder and
// under are those of [LinkTranscripts], cwd is the program's working folder, and id is the
// id of a session that args give none. It returns args when LinkTranscripts made no link,
// since the program then reads those files with no change, and when the folder cannot be
// made: the program then refuses them, and the run goes on.
func OpenSavedResults(getenv func(string) string, folder, under, cwd, id string, args []string, rt Runtime) []string {
	if !homeIsAt(getenv, rt, AgentHome) {
		return args
	}
	return openSavedResults(AgentHome, getenv("HOME"), folder, under, cwd, id, args, rt)
}

// openSavedResults is [OpenSavedResults] with the agent's home at agentHome and HOME at
// home.
func openSavedResults(agentHome, home, folder, under, cwd, id string, args []string, rt Runtime) []string {
	target := filepath.Join(home, under)
	if to, err := os.Readlink(filepath.Join(agentHome, folder)); folder == "" || err != nil || to != target {
		return args
	}
	r, err := render.Lookup(rt.Name)
	if err != nil {
		return args
	}
	l, ok := r.(render.TranscriptLinker)
	if !ok {
		return args
	}
	launch, results := l.SavedResults(args, agentHome, cwd, id)
	if results == "" || makeBelow(target, results) != nil {
		return args
	}
	return launch
}

// makeBelow makes the folder below, a clean relative path, and each missing folder above
// it, in dir, with mode 0700. Anything on the way that is no folder, a symbolic link too,
// is an error.
func makeBelow(dir, below string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	at := ""
	for _, name := range strings.Split(below, "/") {
		at = filepath.Join(at, name)
		if err := root.Mkdir(at, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if fi, err := root.Lstat(at); err != nil {
			return err
		} else if !fi.IsDir() {
			return fmt.Errorf("%s is no folder", at)
		}
	}
	return nil
}

// Relative reports whether p is a clean relative path that is not . and has no .. name,
// as Forager checks the place where it binds a run's transcript folder.
func Relative(p string) bool {
	return p != "" && !filepath.IsAbs(p) && filepath.Clean(p) == p && p != "." && !slices.Contains(strings.Split(p, "/"), "..")
}

// madeHome runs between the Mkdir of the agent's home and its open; a test puts
// something at the path there.
var madeHome = func(string) {}
