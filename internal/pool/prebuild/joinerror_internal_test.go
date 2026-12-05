package prebuild

import (
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"testing"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/server"
)

// TestAFailedBuildJoinSaysWhatHappened is the line of a build join that failed: one the
// gateway returned an error for, with a status or a coded refusal with a status, names
// the error; one whose gateway did not prove its key names that; one with no response, or
// a response that could not be read, says the build may have run; any other, a refusal
// with no status included, is a session that did not start behind the wall. Each wraps
// the join's error.
func TestAFailedBuildJoinSaysWhatHappened(t *testing.T) {
	const (
		noAnswer = "build: take the work item in again in Qory Apiary: the start of the build got no response from the gateway, so qory cannot tell whether the build ran"
		notStart = "build: check the wall and wall.prebuild_image in the run configuration's forager.yaml: the build's session behind the wall did not start: "
		returned = "build: take the work item in again in Qory Apiary: the gateway returned an error for the start of the build: "
	)
	for name, c := range map[string]struct {
		err  error
		want string
	}{
		"a status":          {&server.StatusError{What: "the join", Status: http.StatusConflict}, returned},
		"a refusal":         {&accesskey.Refusal{Code: "build_join_used", Status: http.StatusConflict}, returned},
		"a session refusal": {&accesskey.Refusal{Code: "image_not_pinned", Text: "pin the image"}, notStart},
		"no answer":         {&url.Error{Op: "Post", URL: "http://127.0.0.1:9/sessions", Err: io.EOF}, noAnswer},
		"a cut answer":      {io.ErrUnexpectedEOF, noAnswer},
		"a lost link":       {&net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection reset")}, noAnswer},
		"no proven key": {&server.GatewayKeyError{URL: "https://gateway.example:8443", Unproven: true},
			"build: ask Qory Apiary's instance admin to check the run's gateway: the gateway at https://gateway.example:8443 could not prove it holds a key the run key names, so qory cannot tell whether the build ran"},
		"no start behind": {errors.New("the image prebuild of the wall could not start"), notStart},
	} {
		err := joinError(c.err)
		if got := err.Error(); len(got) < len(c.want) || got[:len(c.want)] != c.want {
			t.Errorf("%s: %q, want it to start %q", name, got, c.want)
		}
		if !errors.Is(err, c.err) {
			t.Errorf("%s: the line does not wrap the join's error", name)
		}
	}
}
