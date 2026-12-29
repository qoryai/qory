// Package parserfetch gets the parser packages and the grammars of the agent image, the list
// in images/agent/parsers, for the sessions on a member's computer. They are in a folder of
// qory's cache for each version of the list. A folder there is complete, and an older one
// stays.
package parserfetch

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/qoryai/qory/images/agent/parsers"
	"github.com/qoryai/qory/internal/again"
	"github.com/qoryai/qory/internal/foragerdir"
	"github.com/qoryai/qory/internal/hostrun"
)

// limit is the most time that [Fetch] takes. A test shortens it.
var limit = 5 * time.Minute

// swiftURL and swiftSHA256 are those of the list. A test replaces them.
var swiftURL, swiftSHA256 = parsers.SwiftURL, parsers.SwiftSHA256

// lockPause is the time between two tries of the lock that another program has.
const lockPause = 200 * time.Millisecond

// ErrNoNpm is the error of a computer without npm.
var ErrNoNpm = errors.New("npm is missing")

// Folder has the absolute paths of the two folders.
type Folder struct {
	// Packages is the node_modules folder of the packages, and Grammars the folder of the
	// grammars with grammars.json.
	Packages, Grammars string
}

// Fetch returns the folders of the list, and gets them when they are not in the cache yet: the
// packages with the member's npm, which compares each with its sha512 in package-lock.json and
// runs no script, and the grammar of Swift from its address. log gets the output of npm. The
// text of an error is one clause that a member can read, with no value of a setting in it.
func Fetch(ctx context.Context, log io.Writer) (Folder, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return Folder{}, err
	}
	base := filepath.Join(cache, "qory", "parsers")
	version, err := versionOf()
	if err != nil {
		return Folder{}, err
	}
	dir := filepath.Join(base, version)
	limited, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	err = fetch(limited, base, dir, log)
	switch {
	case err == nil:
		return Folder{Packages: filepath.Join(dir, "node_modules"), Grammars: filepath.Join(dir, "grammars")}, nil
	case ctx.Err() == nil && limited.Err() != nil:
		return Folder{}, fmt.Errorf("it took longer than %d minutes", int(limit.Minutes()))
	}
	return Folder{}, err
}

// versionOf is the name of the folder of the list: another list has another one.
func versionOf() (string, error) {
	h := sha256.New()
	for _, name := range []string{"package.json", "package-lock.json", "grammars.json"} {
		b, err := parsers.Files.ReadFile(name)
		if err != nil {
			return "", err
		}
		h.Write(b)
	}
	fmt.Fprint(h, parsers.Grammars, swiftSHA256)
	return hex.EncodeToString(h.Sum(nil))[:16], nil
}

// fetch makes dir, a folder in base, unless it is there. One program at a time does.
func fetch(ctx context.Context, base, dir string, log io.Writer) error {
	if there(dir) {
		return nil
	}
	if _, err := exec.LookPath("npm"); err != nil {
		return ErrNoNpm
	}
	if err := os.MkdirAll(base, 0o700); err != nil {
		return err
	}
	lock, err := lockIn(ctx, base)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	if there(dir) {
		return nil
	}
	// A program that was stopped can have left one.
	made := filepath.Join(base, "new")
	if err := os.RemoveAll(made); err != nil {
		return err
	}
	if err = fill(ctx, made, log); err == nil {
		err = os.Rename(made, dir)
	}
	if err != nil {
		_ = os.RemoveAll(made)
	}
	return err
}

func there(dir string) bool {
	_, err := os.Stat(dir)
	return err == nil
}

// lockIn takes the lock of the folder base, and waits for it until ctx ends.
func lockIn(ctx context.Context, base string) (*foragerdir.Lock, error) {
	for {
		lock, err := foragerdir.LockFile(filepath.Join(base, "lock"))
		if !errors.Is(err, foragerdir.ErrLocked) {
			return lock, err
		}
		if err := again.Sleep(ctx, lockPause); err != nil {
			return nil, err
		}
	}
}

// fill makes the folder dir as the Dockerfile of the agent image makes /opt/qory/parsers, but
// without the licences of the grammars.
func fill(ctx context.Context, dir string, log io.Writer) error {
	grammars, packages := filepath.Join(dir, "grammars"), filepath.Join(dir, "node_modules")
	if err := os.MkdirAll(grammars, 0o755); err != nil {
		return err
	}
	for name, to := range map[string]string{"package.json": dir, "package-lock.json": dir, "grammars.json": grammars} {
		b, err := parsers.Files.ReadFile(name)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(to, name), b, 0o644); err != nil {
			return err
		}
	}
	if err := getSwift(ctx, filepath.Join(grammars, parsers.Swift)); err != nil {
		return err
	}
	// The grammars are devDependencies, which the member's settings can leave out.
	if err := npm(ctx, dir, log, "ci", "--ignore-scripts", "--no-audit", "--no-fund", "--include=dev"); err != nil {
		return err
	}
	for _, g := range parsers.Grammars {
		b, err := os.ReadFile(filepath.Join(packages, filepath.FromSlash(g.From)))
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(grammars, g.To), b, 0o644); err != nil {
			return err
		}
	}
	// With package-lock=false in the member's .npmrc, prune would ask for data of the packages.
	if err := npm(ctx, dir, log, "prune", "--package-lock", "--omit=dev", "--ignore-scripts", "--no-audit", "--no-fund", "--offline"); err != nil {
		return err
	}
	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		return os.Chmod(path, 0o444)
	})
}

// getSwift downloads the grammar of Swift to path and checks its sum. It uses the proxy of the
// environment, and none that only the member's .npmrc has.
func getSwift(ctx context.Context, path string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, swiftURL, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		// The address of a redirect can have a key in its query.
		var of *url.Error
		if errors.As(err, &of) {
			err = of.Err
		}
		return fmt.Errorf("%s: %w", req.URL.Host, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s returned %d", req.URL.Host, resp.StatusCode)
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("%s: %w", req.URL.Host, err)
	}
	if sum := sha256.Sum256(b); hex.EncodeToString(sum[:]) != swiftSHA256 {
		return fmt.Errorf("the file from %s has the wrong checksum", req.URL.Host)
	}
	return os.WriteFile(path, b, 0o644)
}

// npmCode is the line of npm with the code of its error, such as ENOTFOUND, E401 or EINTEGRITY.
var npmCode = regexp.MustCompile(`(?m)^npm (?:error|ERR!) code (\w+)\s*$`)

// npm runs npm with args in dir, which has a package.json, so npm reads the settings of the
// member and those of no project. Its error has the code alone: the other lines can have an
// address with a password.
func npm(ctx context.Context, dir string, log io.Writer, args ...string) error {
	var out bytes.Buffer
	r, err := hostrun.Run(ctx, hostrun.Command{
		Args: append([]string{"npm"}, args...), Dir: dir, Env: npmEnv(), Limit: limit, Log: io.MultiWriter(log, &out),
	})
	switch {
	case err != nil:
		return err
	case ctx.Err() != nil:
		return ctx.Err()
	case r.Status() == 0:
		return nil
	}
	if m := npmCode.FindSubmatch(out.Bytes()); m != nil {
		return fmt.Errorf("npm failed with %s", m[1])
	}
	return fmt.Errorf("npm failed with status %d", r.Status())
}

// npmVariables are the variables that npm gets besides its settings, which are those that start
// with npm_config_.
var npmVariables = []string{
	"HOME", "PATH", "HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy",
	"NODE_EXTRA_CA_CERTS", "NODE_USE_SYSTEM_CA",
}

// inSettings is a variable that a file with settings of npm names, such as ${NPM_TOKEN}.
var inSettings = regexp.MustCompile(`\$\{([^${}?]+)\??\}`)

// npmEnv is the environment of npm: of the member's variables, those that it needs, with the ones
// that their .npmrc names.
//
// shortcut: a program that a script of a project started has the project's settings of npm as
// variables, and they count here; leave them out when a member starts one so.
func npmEnv() []string {
	names := slices.Clone(npmVariables)
	file := cmp.Or(os.Getenv("npm_config_userconfig"), os.Getenv("NPM_CONFIG_USERCONFIG"), filepath.Join(os.Getenv("HOME"), ".npmrc"))
	b, _ := os.ReadFile(file)
	for _, m := range inSettings.FindAllSubmatch(b, -1) {
		names = append(names, string(m[1]))
	}
	env := []string{}
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if slices.Contains(names, name) || strings.HasPrefix(strings.ToLower(name), "npm_config_") {
			env = append(env, kv)
		}
	}
	return env
}
