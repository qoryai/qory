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
// gateway refused, with a status or a coded refusal, names the refusal; one with no answer,
// or an answer that could not be read, says the build may have run; any other is a session
// that did not start behind the wall.
func TestAFailedBuildJoinSaysWhatHappened(t *testing.T) {
	const noAnswer = "build: take the work item in again in Qory Apiary: the gateway did not answer the start of the build, so qory cannot tell whether the build ran"
	for name, c := range map[string]struct {
		err  error
		want string
	}{
		"a status":        {&server.StatusError{What: "the join", Status: http.StatusConflict}, "build: take the work item in again in Qory Apiary: the gateway refused the start of the build: "},
		"a refusal":       {&accesskey.Refusal{Code: "build_join_used", Status: http.StatusConflict}, "build: take the work item in again in Qory Apiary: the gateway refused the start of the build: "},
		"no answer":       {&url.Error{Op: "Post", URL: "http://127.0.0.1:9/sessions", Err: io.EOF}, noAnswer},
		"a cut answer":    {io.ErrUnexpectedEOF, noAnswer},
		"a lost link":     {&net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection reset")}, noAnswer},
		"no proven key":   {&server.GatewayKeyError{Unproven: true}, noAnswer},
		"no start behind": {errors.New("the image prebuild of the wall could not start"), "build: check the wall and wall.prebuild_image in the run configuration's forager.yaml: the build's session behind the wall did not start: "},
	} {
		got := joinError(c.err).Error()
		if len(got) < len(c.want) || got[:len(c.want)] != c.want {
			t.Errorf("%s: %q, want it to start %q", name, got, c.want)
		}
	}
}
