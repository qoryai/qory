package preparation

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/integration"
)

// Seed is where a prebuilt image keeps its copy of the run's repository: a folder that
// holds the working tree its build left, with its .git, the dependencies the build
// installed among its untracked and ignored files.
const Seed = "/qory/seed"

// The words of a run that starts from the image's copy. The first %s is the copy's
// folder.
const (
	textSeedNotDir = "qory run prepare: %s is a file or a link; the image's copy of the run's repository is taken only from a folder"
	textSeedNoGit  = "qory run prepare: %s has no .git folder with a config file; the image's copy of the run's repository is a git working tree"
	textSeedConfig = "qory run prepare: the configuration of the image's copy in %s could not be read: %s"
	textSeedOrigin = "qory run prepare: the image's copy in %s is not of %s: its origin is not %s"
	textSeedEntry  = "qory run prepare: the image's copy in %s holds %s, which is not a file, a folder or a link; nothing is copied from it"
	textSeedAdded  = "qory run prepare: %s %s, %s, %s"
)

// notCopied are the entries at the top of the image's copy that are never copied: its
// .git, which a build that ran the repository's commands left, so that no object,
// ref, configuration, hook or link of it reaches the run, and its .qory, where qory
// keeps what the working folder has already.
var notCopied = []string{".git", checkout.Dir}

// Prepare is what qory run prepare does with the run's code inside the wall, before the
// start commands: with [EnvRepositories] unset or empty it does nothing and returns
// false. Otherwise it checks the list as [Check] does, with the bound [maxSetupList] in
// place of [maxList], since qory sets the list of a run code from its documents: a run
// whose run configuration sets the list has it checked at [maxList] by the fetch before
// the setup starts. When seed, a prebuilt image's
// copy of the run's repository such as [Seed], is there, it adds the copy's files that
// the fetched commit does not track to dir, the working folder qory run fetched the
// run's repository into, as [fromSeed] has it, and prints a line on report with the number
// of files it added, their size and the time it took, such as "qory run prepare: 1,204
// files, 38 MB, 44.4s".
// It returns true. Every error's text is one line, ready for stderr.
func Prepare(ctx context.Context, dir, seed string, getenv func(string) string, report io.Writer) (bool, error) {
	list := getenv(EnvRepositories)
	if list == "" {
		return false, nil
	}
	system := getenv(EnvSystem)
	paths, err := checkList(system, list, maxSetupList, fmt.Sprintf(textSetupTooLong, maxSetupList))
	if err != nil {
		return false, err
	}
	if dir, err = filepath.Abs(dir); err != nil {
		return false, localIn(err)
	}
	start := time.Now()
	var n copied
	seeded, err := fromSeed(ctx, dir, seed, system, paths[0], &n)
	if err != nil {
		return false, err
	}
	if seeded {
		fmt.Fprintf(report, textSeedAdded+"\n", grouped(n.files), plural(n.files, "file", "files"), size(n.bytes), seconds(time.Since(start)))
	}
	return true, nil
}

// copied counts what a copy from the image's copy added: its regular files and their
// bytes.
type copied struct {
	files int
	bytes int64
}

// grouped is n with a comma between each group of three digits, such as 41,000.
func grouped(n int) string {
	digits := strconv.Itoa(n)
	var b strings.Builder
	for i, d := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(d)
	}
	return b.String()
}

// size is n bytes as the prepare line shows it: whole kilobytes below 1 MB, rounded up, so
// that only 0 bytes is 0 KB, such as 512 KB; else whole megabytes, rounded to the nearest,
// such as 38 MB.
func size(n int64) string {
	if kb := (n + 999) / 1000; kb < 1000 {
		return fmt.Sprintf("%d KB", kb)
	}
	return fmt.Sprintf("%s MB", grouped(int((n+500_000)/1_000_000)))
}

// plural is one for a count of 1 and many for any other.
func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// fromSeed adds to dir the files of the copy in seed that the fetched commit of the run's
// repository, path on system, does not track, when seed is there, and reports whether
// it did; with nothing at seed it does nothing. dir is the working folder qory run
// fetched the run's repository into.
//
// fromSeed refuses a seed that is not a folder, one with no .git folder holding a
// config file, and one whose origin is not the run's repository, as [checkOrigin]
// reads it: a check that the copy is of the run's repository, and nothing of the
// copy's .git is used past it. It copies each entry of the copy's working tree but
// [notCopied] that dir does not have, as [seedCopy.addTree] adds it: the files the
// fetched commit tracks are in dir already and stay as they are, and the untracked and
// ignored ones of the copy, the installed dependencies, are added. A file that a work
// item's branch removed, as [removedByBranch] finds it, stays out. n counts what it
// added.
func fromSeed(ctx context.Context, dir, seed, system, path string, n *copied) (bool, error) {
	if seed == "" {
		return false, nil
	}
	fi, err := os.Lstat(seed)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, localIn(err)
	}
	if !fi.IsDir() {
		return false, fmt.Errorf(textSeedNotDir, seed)
	}
	for _, name := range []string{".git", ".git/config"} {
		fi, err := os.Lstat(filepath.Join(seed, filepath.FromSlash(name)))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, localIn(err)
		}
		if err != nil || (name == ".git" && !fi.IsDir()) || (name == ".git/config" && !fi.Mode().IsRegular()) {
			return false, fmt.Errorf(textSeedNoGit, seed)
		}
	}
	if err := checkOrigin(ctx, dir, seed, system, path); err != nil {
		return false, err
	}
	removed, err := removedByBranch(ctx, dir)
	if err != nil {
		return false, err
	}
	if err := copySeed(dir, seed, removed, n); err != nil {
		return false, err
	}
	return true, nil
}

// checkOrigin reads the configuration of the copy in seed, its .git/config file alone,
// with git and the [hardened] options and without following an include, and refuses a
// copy whose remote origin has no url, more than one, or one that is not the run's
// repository: https://<system>/<path>, with .git at the end or without, the path in any
// case on a host whose forge entry has case_fold. No error quotes the copy's url.
//
// shortcut: qory run prepare reads no run documents, so it knows the forge file's hosts
// alone, and compares the path of a host that a run's documents added in exact case;
// replace when a copy's origin of such a host differs from the run's path in case.
func checkOrigin(ctx context.Context, dir, seed, system, path string) error {
	file := filepath.Join(seed, ".git", "config")
	out, err := git(ctx, dir, "config", "--file", file, "--no-includes", "--null", "--list")
	if err != nil {
		return fmt.Errorf(textSeedConfig, seed, integration.Printable(exports.HideURLError(err).Error()))
	}
	var urls []string
	for _, entry := range strings.Split(out, "\x00") {
		// git lists a key's section and name in lower case, and its subsection as
		// written: remote.Origin.url is another remote's.
		if key, value, _ := strings.Cut(entry, "\n"); key == "remote.origin.url" {
			urls = append(urls, value)
		}
	}
	if len(urls) != 1 || !sameOrigin(rulesOf(system).CaseFold, urls[0], system, path) {
		want := strings.TrimSuffix(repoURL(system, path), ".git")
		return fmt.Errorf(textSeedOrigin, seed, integration.Printable(exports.Value(path, false)), exports.URL(want))
	}
	return nil
}

// sameOrigin reports whether url is the URL of the repository at path on system, as
// [repoURL] makes it, with .git at the end or without; with fold, the case_fold of the
// host's forge entry, the path compares in any case.
func sameOrigin(fold bool, url, system, path string) bool {
	prefix := strings.TrimSuffix(repoURL(system, path), path+".git")
	rest, ok := strings.CutPrefix(url, prefix)
	if !ok {
		return false
	}
	return sameRepository(fold, strings.TrimSuffix(rest, ".git"), path)
}

// copySeed adds the entries at the top of seed but [notCopied] to dir, as
// [seedCopy.addTree] adds them. Every path is opened through an [os.Root] of dir and one
// of seed, and every entry is made new, so no link in dir is followed and nothing there
// is written over. A path in removed is not copied. n counts the regular files it adds
// and their bytes.
//
// One worker per CPU that Go may use, [runtime.GOMAXPROCS], copies the regular files
// while the walk goes on. The first error stops the walk and the workers, and copySeed
// returns it. Each folder gets its permission bits and time of change after every file
// in it is written.
func copySeed(dir, seed string, removed map[string]bool, n *copied) error {
	dst, err := os.OpenRoot(dir)
	if err != nil {
		return localIn(err)
	}
	defer dst.Close()
	src, err := os.OpenRoot(seed)
	if err != nil {
		return localIn(err)
	}
	defer src.Close()
	c := &seedCopy{ctx: context.Background(), src: src, dst: dst, seed: seed, n: n}
	return c.run(func() error { return c.addTree(".", notCopied, removed) })
}

// CopyTree copies the folder src, whose files nothing writes meanwhile, to dst, a new
// folder: its folders, regular files and links with their modes and times of change. Names
// of one file in src are names of one file in dst, and no file of dst is one of src. A hole
// in a file is a hole in its copy. It follows no link, leaves out each pipe, socket and
// device and what is removed meanwhile, and copies what its owner may not read too. When ctx
// ends, it stops with ctx's cause. On an error, dst can have a part of the copy.
func CopyTree(ctx context.Context, src, dst string) error {
	err := copyWhole(ctx, src, dst)
	var local *localError
	if errors.As(err, &local) {
		return exports.HideError(local.cause)
	}
	return err
}

// copyWhole is [CopyTree] with the errors of [localIn].
func copyWhole(ctx context.Context, src, dst string) (err error) {
	fi, err := os.Lstat(src)
	if err != nil {
		return localIn(err)
	}
	if fi.Mode()&0o500 != 0o500 {
		if err := os.Chmod(src, 0o700); err != nil {
			return localIn(err)
		}
		defer func() {
			if modeErr := os.Chmod(src, wholeMode(fi)); modeErr != nil && err == nil {
				err = localIn(modeErr)
			}
		}()
	}
	if err := os.Mkdir(dst, 0o700); err != nil {
		return localIn(err)
	}
	from, err := os.OpenRoot(src)
	if err != nil {
		return localIn(err)
	}
	defer from.Close()
	to, err := os.OpenRoot(dst)
	if err != nil {
		return localIn(err)
	}
	defer to.Close()
	c := &seedCopy{ctx: ctx, src: from, dst: to, n: &copied{}, whole: true, names: map[fileID]string{}}
	err = c.run(func() error { return c.copyTree(".") })
	for _, f := range c.opened {
		if modeErr := from.Chmod(f.name, wholeMode(f.fi)); modeErr != nil && err == nil && !errors.Is(modeErr, fs.ErrNotExist) {
			err = localIn(modeErr)
		}
	}
	if err != nil {
		return err
	}
	if err := os.Chmod(dst, wholeMode(fi)); err != nil {
		return localIn(err)
	}
	if err := os.Chtimes(dst, fi.ModTime(), fi.ModTime()); err != nil {
		return localIn(err)
	}
	return nil
}

// run runs walk with the workers beside it, then makes the further names of the files, and
// gives each folder its mode and time.
func (c *seedCopy) run(walk func() error) error {
	c.files, c.stop = make(chan seedEntry, 1024), make(chan struct{})
	var wg sync.WaitGroup
	for range runtime.GOMAXPROCS(0) {
		wg.Go(c.work)
	}
	if err := walk(); err != nil {
		c.fail(err)
	}
	close(c.files)
	wg.Wait()
	if c.err != nil {
		return c.err
	}
	for _, l := range c.links {
		if err := c.ctx.Err(); err != nil {
			return context.Cause(c.ctx)
		}
		err := c.dst.Link(l.first, l.name)
		if errors.Is(err, fs.ErrNotExist) {
			// The first name was removed before its copy: this one is copied for it.
			if err := c.add(l.seedEntry); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return localIn(err)
		}
	}
	for _, f := range c.folders {
		if err := c.keep(f); err != nil {
			return err
		}
	}
	return nil
}

// seedCopy is one copy from the image's copy, seed, into the working folder: the walk
// makes the folders and links, and the workers copy the regular files it sends on files.
type seedCopy struct {
	ctx      context.Context
	src, dst *os.Root
	seed     string
	files    chan seedEntry
	// stop is closed when err is set; once sets it to the first error.
	stop chan struct{}
	once sync.Once
	err  error
	// mu guards n, the regular files copied and their bytes.
	mu sync.Mutex
	n  *copied
	// folders are the folders made, each after the folders below it, for their modes
	// and times once every file is written.
	folders []seedEntry
	// whole is set for [CopyTree]. names is then the first name of each file with several,
	// links each further name after its first, and opened the folders of src that the copy
	// made readable, each after the folders below it.
	whole  bool
	names  map[fileID]string
	links  []seedLink
	opened []seedEntry
}

// seedEntry is the entry name and the information of its source.
type seedEntry struct {
	name string
	fi   fs.FileInfo
}

// seedLink is a further name of the file that has the name first.
type seedLink struct {
	first string
	seedEntry
}

// fail records err if no error came before it and stops the copy.
func (c *seedCopy) fail(err error) {
	c.once.Do(func() {
		c.err = err
		close(c.stop)
	})
}

// work copies each regular file sent on files, with its permission bits and time of
// change, until files is closed. After the first error it copies nothing more.
func (c *seedCopy) work() {
	for f := range c.files {
		select {
		case <-c.stop:
			continue
		default:
		}
		if err := c.add(f); err != nil {
			c.fail(err)
		}
	}
}

// add copies the regular file f with its permission bits and time of change, and counts it.
// A whole copy leaves out a file that is gone.
func (c *seedCopy) add(f seedEntry) error {
	size, err := c.file(f)
	var local *localError
	if c.whole && errors.As(err, &local) && errors.Is(local.cause, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.n.files++
	c.n.bytes += size
	c.mu.Unlock()
	return c.keep(f)
}

// file is [copyFile] of f. For a whole copy, it also copies a file that its owner may not
// read, and stops when ctx ends.
func (c *seedCopy) file(f seedEntry) (int64, error) {
	if !c.whole {
		return copyFile(c.src, c.dst, f.name)
	}
	if f.fi.Mode()&0o400 == 0 {
		if err := c.src.Chmod(f.name, 0o600); err != nil {
			return 0, localIn(err)
		}
		defer c.src.Chmod(f.name, wholeMode(f.fi))
	}
	return copyFileWith(c.src, c.dst, f.name, func(out, in *os.File) (int64, error) { return copyData(c.ctx, out, in) })
}

// keep is [keepMode] of f, with every bit of its mode for a whole copy.
func (c *seedCopy) keep(f seedEntry) error {
	if err := keepMode(c.dst, f.name, f.fi); err != nil {
		return err
	}
	if mode := wholeMode(f.fi); c.whole && mode != f.fi.Mode().Perm() {
		if err := c.dst.Chmod(f.name, mode); err != nil {
			return localIn(err)
		}
	}
	return nil
}

// wholeMode is the mode bits of fi that chmod sets.
func wholeMode(fi fs.FileInfo) fs.FileMode {
	return fi.Mode() & (fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky)
}

// holdsRemoved reports whether a path in removed is below the folder p.
func holdsRemoved(removed map[string]bool, p string) bool {
	prefix := filepath.ToSlash(p) + "/"
	for path := range removed {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return false
}

// addTree adds the entries of the folder name of src, but the ones skip names, to the
// folder of that name in dst: an entry dst does not have is copied as [seedCopy.copyEntry]
// copies it; a folder dst has as a folder, not a link, gets what it lacks the same way;
// and any other entry dst has stays as it is, so no file of dst is written over. A path
// in removed is not copied, and a folder above one is copied without it.
func (c *seedCopy) addTree(name string, skip []string, removed map[string]bool) error {
	f, err := c.src.Open(name)
	if err != nil {
		return localIn(err)
	}
	entries, err := f.ReadDir(-1)
	f.Close()
	if err != nil {
		return localIn(err)
	}
	for _, e := range entries {
		if slices.Contains(skip, e.Name()) {
			continue
		}
		p := filepath.Join(name, e.Name())
		if removed[filepath.ToSlash(p)] {
			continue
		}
		fi, err := c.src.Lstat(p)
		if err != nil {
			return localIn(err)
		}
		have, err := c.dst.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			if !fi.IsDir() || !holdsRemoved(removed, p) {
				if err := c.copyEntry(p); err != nil {
					return err
				}
				continue
			}
			if err := c.dst.Mkdir(p, 0o700); err != nil {
				return localIn(err)
			}
			if err := c.addTree(p, nil, removed); err != nil {
				return err
			}
			c.folders = append(c.folders, seedEntry{p, fi})
			continue
		}
		if err != nil {
			return localIn(err)
		}
		if have.IsDir() && fi.IsDir() {
			if err := c.addTree(p, nil, removed); err != nil {
				return err
			}
		}
	}
	return nil
}

// copyTree copies the folder name of src into dst, the same name, entry by entry, as
// the user the preparation runs as, each as [seedCopy.copyEntry] copies it. An entry is
// never written over.
func (c *seedCopy) copyTree(name string) error {
	f, err := c.src.Open(name)
	if c.whole && errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return localIn(err)
	}
	entries, err := f.ReadDir(-1)
	f.Close()
	if err != nil {
		return localIn(err)
	}
	for _, e := range entries {
		if c.ctx.Err() != nil {
			return context.Cause(c.ctx)
		}
		if err := c.copyEntry(filepath.Join(name, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// copyEntry copies the entry p of src to a new entry of that name in dst: a folder with
// its contents, a regular file with its bytes, each with its permission bits and its
// time of change, and a link as a link to the same target, never followed. A regular
// file goes to the workers. It fails on an entry of any other kind, naming it relative
// to seed, src's folder; a whole copy leaves it out, and an entry that is gone.
func (c *seedCopy) copyEntry(p string) error {
	fi, err := c.src.Lstat(p)
	if c.whole && errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return localIn(err)
	}
	switch mode := fi.Mode(); {
	case mode&fs.ModeSymlink != 0:
		target, err := c.src.Readlink(p)
		if c.whole && errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return localIn(err)
		}
		if err := c.dst.Symlink(target, p); err != nil {
			return localIn(err)
		}
		if c.whole {
			if err := keepLinkTime(c.dst, p, fi); err != nil {
				return localIn(err)
			}
		}
	case mode.IsDir():
		if err := c.dst.Mkdir(p, 0o700); err != nil {
			return localIn(err)
		}
		if c.whole && mode&0o500 != 0o500 {
			if err := c.src.Chmod(p, 0o700); err != nil {
				return localIn(err)
			}
			defer func() { c.opened = append(c.opened, seedEntry{p, fi}) }()
		}
		if err := c.copyTree(p); err != nil {
			return err
		}
		c.folders = append(c.folders, seedEntry{p, fi})
	case mode.IsRegular():
		if c.whole && linkCount(fi) > 1 {
			id := idOf(fi)
			if first, ok := c.names[id]; ok {
				c.links = append(c.links, seedLink{first, seedEntry{p, fi}})
				return nil
			}
			c.names[id] = p
		}
		select {
		case c.files <- seedEntry{p, fi}:
		case <-c.stop:
			return c.err
		}
	case !c.whole:
		return fmt.Errorf(textSeedEntry, c.seed, integration.Printable(exports.HidePath(filepath.ToSlash(p))))
	}
	return nil
}

// copyFile copies the regular file name of src to a new file of that name in dst, and
// returns the bytes it wrote.
func copyFile(src, dst *os.Root, name string) (int64, error) {
	return copyFileWith(src, dst, name, func(out, in *os.File) (int64, error) { return io.Copy(out, in) })
}

// copyFileWith is [copyFile], whose bytes copyTo copies.
func copyFileWith(src, dst *os.Root, name string, copyTo func(out, in *os.File) (int64, error)) (int64, error) {
	in, err := src.Open(name)
	if err != nil {
		return 0, localIn(err)
	}
	defer in.Close()
	out, err := dst.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return 0, localIn(err)
	}
	size, err := copyTo(out, in)
	if err != nil {
		out.Close()
		return 0, localIn(err)
	}
	if err := out.Close(); err != nil {
		return 0, localIn(err)
	}
	return size, nil
}

const (
	// copyPart is how many bytes [copyRange] copies between two looks at ctx.
	copyPart = 64 << 20
	// copyBeyond is how many bytes more than a file uses on its disk [copyData] writes at
	// most: a file system that compresses files gives fewer than a copy writes.
	copyBeyond = 1 << 30
)

// copyData copies in to out, a new file, and leaves each hole of in a hole. It stops with
// ctx's cause when ctx ends. On a file system that does not say where the holes are, a file
// whose copy would use much more of the disk than the file does gets the error of a full
// disk.
func copyData(ctx context.Context, out, in *os.File) (int64, error) {
	fi, err := in.Stat()
	if err != nil {
		return 0, err
	}
	size, used := fi.Size(), usedBytes(fi)
	if used >= size {
		return copyRange(ctx, out, in, math.MaxInt64)
	}
	var written int64
	for at := int64(0); ; {
		start, end := nextData(in, at)
		if end = min(end, size); start >= end {
			return written, out.Truncate(size)
		}
		if written+end-start > used+copyBeyond {
			return written, &fs.PathError{Op: "copy", Path: in.Name(), Err: syscall.ENOSPC}
		}
		for _, f := range []*os.File{in, out} {
			if _, err := f.Seek(start, io.SeekStart); err != nil {
				return written, err
			}
		}
		n, err := copyRange(ctx, out, in, end-start)
		if written += n; err != nil {
			return written, err
		}
		at = end
	}
}

// copyRange copies the next n bytes of in to out, or those up to in's end. It stops with
// ctx's cause when ctx ends.
func copyRange(ctx context.Context, out, in *os.File, n int64) (written int64, err error) {
	for written < n {
		if ctx.Err() != nil {
			return written, context.Cause(ctx)
		}
		part, err := io.CopyN(out, in, min(n-written, copyPart))
		written += part
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return written, err
		}
	}
	return written, nil
}

// CopyFile is [copyFile] for a caller outside the preparation.
func CopyFile(src, dst *os.Root, name string) error {
	_, err := copyFile(src, dst, name)
	return err
}

// KeepMode is [keepMode] for a caller outside the preparation.
func KeepMode(dst *os.Root, name string, fi fs.FileInfo) error { return keepMode(dst, name, fi) }

// keepMode gives the entry name of dst the permission bits and the time of change of
// fi, the entry it was copied from.
func keepMode(dst *os.Root, name string, fi fs.FileInfo) error {
	if err := dst.Chmod(name, fi.Mode().Perm()); err != nil {
		return localIn(err)
	}
	if err := dst.Chtimes(name, fi.ModTime(), fi.ModTime()); err != nil {
		return localIn(err)
	}
	return nil
}
