package cmd

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/preparation"
)

// textStoreNotFolder is the stop of a run whose checkout has a link or a file at .qory or
// .qory/artifacts when [emptyArtifactStore] runs, or one that took the place of the folder
// after its check: the part, relative to the checkout, and then the checkout.
const textStoreNotFolder = "Remove the link or file at %s from the change or its setup, then run again.\n" +
	"  .qory and .qory/artifacts in %s must be folders: qory empties .qory/artifacts before the session."

// The fixes of [storeStop]: for the checkout that did not open, for a permission error
// while qory reads the store's folders, for one while it empties the store, and for any
// other error.
const (
	textStoreCheckout    = "Make sure the checkout folder exists and qory's user can read it, then run again."
	textStoreNoAccess    = "Let qory's user open .qory and .qory/artifacts in the checkout, then run again."
	textStoreNotWritable = "Make every folder in .qory/artifacts in the checkout writable, then run again."
	textStoreCheck       = "Check .qory/artifacts in the checkout, then run again."
)

// storePart is the store's folder relative to the checkout, as the lines show it.
const storePart = checkout.Dir + "/" + artifactsDir

// storeNames lists the entries of the store's folder f. A variable for the tests.
var storeNames = func(f *os.File) ([]string, error) { return f.Readdirnames(-1) }

// storeChecked runs in [openStorePart] after the check of part and before its opening, so
// a test can put a link in the folder's place there. A variable for the tests.
var storeChecked = func(part string) {}

// closeSetup closes the setup of a run whose workflow declares before_session, after the
// steps and before the join, so nothing that the change's setup started reaches the
// session. remove is the run's removeSetupWork, the removal of the setup container that a
// read run makes too, and its error comes back unchanged. Then [emptyArtifactStore] empties
// the store of the checkout at root, the folder that the setup container wrote. The removal
// comes first: with no process of the setup left, no path in the store changes between its
// check and its removal. A run whose workflow does not declare before_session (declared is
// false) keeps both.
func closeSetup(declared bool, remove func() error, root string) error {
	if !declared {
		return nil
	}
	if err := remove(); err != nil {
		return err
	}
	return emptyArtifactStore(root)
}

// emptyArtifactStore removes everything in the store of the checkout at root,
// .qory/artifacts, see [artifactStore], and keeps the empty folder. A checkout with no store
// has nothing to empty. It opens .qory and then .qory/artifacts as an [os.Root] each, see
// [openStorePart], and removes each entry through the store's handle, so a link that takes
// the place of either folder later moves no removal elsewhere. A link inside the store is
// removed, never followed. Every error is a [*runLineError] whose lines show the checkout
// and the error printable.
func emptyArtifactStore(root string) error {
	r, err := os.OpenRoot(root)
	if err != nil {
		return storeStop(textStoreCheckout, "Opening it", root, err)
	}
	defer r.Close()
	qory, err := openStorePart(r, checkout.Dir, checkout.Dir, root)
	if qory == nil {
		return err
	}
	defer qory.Close()
	store, err := openStorePart(qory, artifactsDir, storePart, root)
	if store == nil {
		return err
	}
	defer store.Close()
	dir, err := store.Open(".")
	if err != nil {
		return storeStop(storeFix(err, false), "Listing "+storePart, root, err)
	}
	names, err := storeNames(dir)
	dir.Close()
	if err != nil {
		return storeStop(storeFix(err, false), "Listing "+storePart, root, err)
	}
	for _, name := range names {
		if err := store.RemoveAll(name); err != nil {
			return storeStop(storeFix(err, true), "Emptying "+storePart, root, err)
		}
	}
	return nil
}

// openStorePart opens the folder name of r, shown as part, as an [os.Root]. It checks the
// folder with Lstat first, since an os.Root follows a link that stays inside it, and then
// that the folder it opened is the folder it checked. It returns a nil root with a nil error
// when nothing is at name, and with the stop of [textStoreNotFolder] for a link or a file
// there.
func openStorePart(r *os.Root, name, part, root string) (*os.Root, error) {
	info, err := r.Lstat(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, storeStop(storeFix(err, false), "Checking "+part, root, err)
	case !info.IsDir():
		return nil, &runLineError{fmt.Errorf(textStoreNotFolder, part, preparation.ShownPath(root))}
	}
	storeChecked(part)
	sub, err := r.OpenRoot(name)
	if err != nil {
		return nil, storeStop(storeFix(err, false), "Opening "+part, root, err)
	}
	opened, err := sub.Stat(".")
	if err != nil {
		sub.Close()
		return nil, storeStop(storeFix(err, false), "Reading "+part, root, err)
	}
	if !os.SameFile(info, opened) {
		sub.Close()
		return nil, &runLineError{fmt.Errorf(textStoreNotFolder, part, preparation.ShownPath(root))}
	}
	return sub, nil
}

// storeFix is the fix of [storeStop] for err: [textStoreNotWritable] for a permission error
// while emptying, [textStoreNoAccess] for one before, and [textStoreCheck] for any other.
func storeFix(err error, emptying bool) string {
	switch {
	case errors.Is(err, fs.ErrPermission) && emptying:
		return textStoreNotWritable
	case errors.Is(err, fs.ErrPermission):
		return textStoreNoAccess
	}
	return textStoreCheck
}

// storeStop is the stop of a run whose store [emptyArtifactStore] could not empty: the fix,
// then the action that failed, the checkout at root and err, which can contain a name that
// the setup chose, each printable.
func storeStop(fix, action, root string, err error) error {
	return &runLineError{fmt.Errorf("%s\n  %s failed in the checkout %s: %s", fix, action, preparation.ShownPath(root), shownError(err))}
}
