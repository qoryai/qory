package runtimeinstall

import (
	"github.com/qoryai/qory/internal/runtimelist"
)

// installBlock is a runtime's install block in Forager's runtime list.
type installBlock = runtimelist.Install

// signed is what npm signs for version of the build p: <package>@<version><suffix>, such
// as @openai/codex@0.170.0-linux-x64.
func signed(p runtimelist.Platform, version string) string {
	return p.Package + "@" + version + p.Suffix
}

// installs is the install block of each runtime of Forager's runtime list that has one,
// by name, or the list's error. A test replaces it with SetInstalls.
var installs = func() (map[string]installBlock, error) {
	list, err := runtimelist.Forager()
	if err != nil {
		return nil, err
	}
	return installsOf(list), nil
}

// installsOf is the install block of each runtime of list that has one, by name.
func installsOf(list []runtimelist.Runtime) map[string]installBlock {
	out := map[string]installBlock{}
	for _, rt := range list {
		if rt.Install != nil {
			out[rt.Name] = *rt.Install
		}
	}
	return out
}

// blockOf is the install block of runtime; false for a runtime with none. The error is
// the runtime list's, see [runtimelist.From].
func blockOf(runtime string) (installBlock, bool, error) {
	all, err := installs()
	if err != nil {
		return installBlock{}, false, err
	}
	in, ok := all[runtime]
	return in, ok, nil
}

// buildOf is the build for platform, <os>/<arch>, of in, the first of install.platforms
// in the order written; false when in lists none.
func buildOf(in installBlock, platform string) (runtimelist.Platform, bool) {
	for _, p := range in.Platforms {
		if p.Name() == platform {
			return p, true
		}
	}
	return runtimelist.Platform{}, false
}

// layout is where the program is in the tarball of in's build for platform, as a
// [Release] has it: install.layout.program, and, when install.layout.folder has a folder
// for the platform, that folder and the files beside the program in it, the platform's in
// install.layout.platform_files, or else install.layout.files.
func layout(in installBlock, platform string) (program, folder string, files []string) {
	folder, ok := in.Layout.Folder[platform]
	if !ok {
		return in.Layout.Program, "", nil
	}
	files, ok = in.Layout.PlatformFiles[platform]
	if !ok {
		files = in.Layout.Files
	}
	return in.Layout.Program, folder, files
}
