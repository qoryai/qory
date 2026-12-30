package preparation

import (
	"cmp"
	"context"
	"path/filepath"
	"strings"

	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/hostgit"
)

// MemberReview is a review of Commit, a commit of the repository at Path on System. Stored is the
// base of its diff that Qory Apiary stores, and Cut the commit where the branch meets its base, ""
// for none of either.
type MemberReview struct {
	System, Path        string
	Commit, Stored, Cut string
}

// ReviewAsMember fetches what the review r reads into the objects of the checkout of a member at
// place, and leaves the rest of the checkout as it is. source is the folder with the folder of
// objects, for [reviewcopy.Folder.Session], and base the newer of r.Stored and r.Cut, by the rules
// of [NewerBase]. The arguments are those of [SwitchAsMember].
func ReviewAsMember(ctx context.Context, place checkout.Place, from MemberRemote, dir, cache string, r MemberReview) (source, base string, err error) {
	ctx = hostgit.FromRoot(ctx)
	c, err := openMemberCheckout(ctx, place, from, dir, cache)
	if err != nil {
		return "", "", err
	}
	defer c.close()
	if _, _, err := c.connect(ctx, r.System, r.Path); err != nil {
		return "", "", err
	}
	if err := c.fetch(ctx, r.Commit, r.Stored, r.Cut); err != nil {
		return "", "", err
	}
	base = cmp.Or(r.Stored, r.Cut)
	if r.Stored != "" && r.Cut != "" && r.Stored != r.Cut {
		if base, err = c.history.newer(ctx, r.Stored, r.Cut, r.Commit); err != nil {
			return "", "", notSwitched(err)
		}
	}
	head, err := c.git(ctx, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil {
		return "", "", notSwitched(err)
	}
	if err := c.fetchFiles(ctx, strings.TrimSpace(head), r.Commit, base); err != nil {
		return "", "", err
	}
	return filepath.Dir(c.objects), base, nil
}
