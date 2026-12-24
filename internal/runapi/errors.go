package runapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/qoryai/qory/internal/sourcetext"
)

// The codes of the run API's errors that a caller may act on, as [Error.Code] has them.
const (
	CodeInvalidRequest  = "invalid_request"
	CodeUnauthorized    = "unauthorized"
	CodeNotFound        = "not_found"
	CodeRunEnded        = "run_ended"
	CodeInputsInvalid   = "inputs_invalid"
	CodeTicketGone      = "ticket_gone"
	CodePayloadTooLarge = "payload_too_large"
	CodeRateLimited     = "rate_limited"
	CodeUnknownType     = "unknown_type"
	CodeTooManyFiles    = "too_many_files"
	CodeTooLarge        = "too_large"
	CodeInvalidArtifact = "invalid_artifact"
	CodeUnavailable     = "unavailable"
	// CodeUnknownDecision is a push whose decision is not the id of a person's note on
	// the run's work item.
	CodeUnknownDecision = "unknown_decision"
	// The refusals of a withdrawal.
	CodeTypeNotWithdrawable = "type_not_withdrawable"
	CodeWithdrawalWithFiles = "withdrawal_with_files"
	CodeNoVersion           = "no_version"
	CodeAlreadyWithdrawn    = "already_withdrawn"
	CodePersonVersion       = "person_version"
	// CodeAnswerUnverified is the gateway's error for a response of Qory Apiary whose
	// signature failed its check.
	CodeAnswerUnverified = "answer_unverified"
	// CodePushCheckFailed is a walled run's error for a push whose push check did not
	// pass, with the check's findings, and CodePushCheckUnavailable for a push whose
	// check did not finish. Neither push reached Qory Apiary.
	CodePushCheckFailed      = "push_check_failed"
	CodePushCheckUnavailable = "push_check_unavailable"
)

// Error is an error status of the run API or of the gateway's route to it, or, with
// Status 0, a version too large to send.
type Error struct {
	// Status is the HTTP status, 0 for a request that was not sent.
	Status int
	// Code is the response's `error`, empty for a response that has none, such as the
	// error page of a server without the run API.
	Code string
	// Type is the artifact type, where the error has one.
	Type string
	// Limit is the limit that the push is over, in files or bytes.
	Limit int64
	// Names has the members or files that failed, such as `files[0].filename`.
	Names []string
	// Findings are the lines of a push check that did not pass, [CodePushCheckFailed];
	// nil for none.
	Findings []string
	// Message is the response's `message`, written for a person. Where a fix exists, the
	// message starts with it. A `run_ended` response has a message too, with no fix, since
	// the run has ended.
	Message string
	// RetryAfter is the `Retry-After` header in seconds, 0 for none.
	RetryAfter int
	// Request is the method and path, relative to the base URL.
	Request string
}

// Error returns one line for a person or a log: Message when the response has one, else
// a line made from the code, with the fix first. A POST with the code [CodeUnavailable]
// always gets the line below, in place of the gateway's retry line: the POST may have
// stored the version. Each of the error's Findings follows Message on a separate line.
func (e *Error) Error() string {
	if e.Code == CodeUnavailable && strings.HasPrefix(e.Request, http.MethodPost) {
		return fmt.Sprintf("Read the artifact index, and try again if the version is not there. "+
			"%s may have stored it (%d %s).", e.Request, e.Status, e.Code)
	}

	if e.Message != "" {
		if len(e.Findings) > 0 {
			return e.Message + "\n" + strings.Join(e.Findings, "\n")
		}

		return e.Message
	}

	status := strings.TrimSpace(strconv.Itoa(e.Status) + " " + sourcetext.Escape(e.Code))

	switch e.Code {
	case CodeInvalidRequest:
		return fmt.Sprintf("Fix %s in the request. %s returned %s.", strings.Join(e.Names, ", "), e.Request, status)
	case CodeUnauthorized:
		return fmt.Sprintf("Check the access key of the run's gateway in Qory Apiary, and the clock of the gateway's host. "+
			"%s did not verify (%s).", e.Request, status)
	case CodeNotFound:
		if strings.Contains(e.Request, "/files/") {
			return fmt.Sprintf("Pull the artifact index again, and use a version id and a filename from it. %s returned %s.",
				e.Request, status)
		}

		return fmt.Sprintf("Check the run id in the run API's base URL. %s returned %s: the run is unknown, "+
			"goes through another gateway, or has no work item.", e.Request, status)
	case CodeInputsInvalid:
		return fmt.Sprintf("Fix the ticket or the work item. One of its values breaks the rules for a run's inputs "+
			"(%s returned %s).", e.Request, status)
	case CodeTicketGone:
		return fmt.Sprintf("Take the ticket in again. The ticket of this work item is no longer in Qory Apiary "+
			"(%s returned %s).", e.Request, status)
	case CodePayloadTooLarge:
		limit := MaxBody
		if strings.HasSuffix(e.Request, "/verdict") {
			limit = maxVerdictBody
		}

		return fmt.Sprintf("Shrink the request to at most %d bytes encoded. %s returned %s.", limit, e.Request, status)
	case CodeRateLimited:
		wait := "a minute"

		switch {
		case e.RetryAfter == 1:
			wait = "1 second"
		case e.RetryAfter > 1:
			wait = fmt.Sprintf("%d seconds", e.RetryAfter)
		}

		return fmt.Sprintf("Try again in %s. The gateway's access key is over its rate limit (%s returned %s).",
			wait, e.Request, status)
	case CodeUnavailable:
		return fmt.Sprintf("Try again. Qory Apiary could not complete %s (%s).", e.Request, status)
	case "":
		if e.Status == http.StatusNotFound {
			return fmt.Sprintf("Turn on the feature workflow_model in Qory Apiary, and check that the run's gateway "+
				"forwards the run API. %s returned 404 with no error code.", e.Request)
		}
	}

	return fmt.Sprintf("Check the logs of the run's gateway. %s returned %s.", e.Request, status)
}

// CallError is the error of a request to the run API that was sent and failed: an error
// status ([*Error]), a request with no response, or a response that is not the run API's
// answer. Error returns the text of the cause unchanged. A request that the client never
// sent, such as a version over [MaxBody], is not a CallError.
type CallError struct{ err error }

// Error returns the text of the cause.
func (e *CallError) Error() string { return e.err.Error() }

// Unwrap returns the cause.
func (e *CallError) Unwrap() error { return e.err }

// HasCode reports whether err is an [Error] with code.
func HasCode(err error, code string) bool {
	var apiError *Error

	return errors.As(err, &apiError) && apiError.Code == code
}

// errorBody is the body of a response with a status that the request does not expect.
type errorBody struct {
	Error    string   `json:"error,case:strict"`
	Type     string   `json:"type,case:strict"`
	Limit    int64    `json:"limit,case:strict"`
	Names    []string `json:"names,case:strict"`
	Message  string   `json:"message,case:strict"`
	Findings []string `json:"findings,case:strict"`
}

// readError returns the [Error] of a response with a status the request does not expect.
// A body that is not the run API's JSON leaves the code and the other members empty. The
// type, the names, the message and the findings have each hidden character written as
// `<U+XXXX>` ([sourcetext.Escape]), since an agent reads them; the code stays as sent, and
// [Error.Error] escapes it where it prints it.
func readError(response *http.Response, request string) *Error {
	apiError := &Error{Status: response.StatusCode, Request: request, RetryAfter: retryAfter(response)}

	var body errorBody

	raw, err := io.ReadAll(io.LimitReader(response.Body, maxErrorResponse))
	if err == nil && json.Unmarshal(raw, &body) == nil {
		apiError.Code = body.Error
		apiError.Type = sourcetext.Escape(body.Type)
		apiError.Limit = body.Limit
		apiError.Names = escapeAll(body.Names)
		apiError.Message = sourcetext.Escape(body.Message)
		apiError.Findings = escapeAll(body.Findings)
	}

	return apiError
}

// retryAfter returns the `Retry-After` header of response in seconds, 0 for none.
func retryAfter(response *http.Response) int {
	seconds, err := strconv.Atoi(response.Header.Get("Retry-After"))
	if err != nil || seconds < 0 {
		return 0
	}

	return seconds
}

// escapeAll returns texts with [sourcetext.Escape] applied to each, nil for nil.
func escapeAll(texts []string) []string {
	if texts == nil {
		return nil
	}

	out := make([]string, len(texts))
	for i, text := range texts {
		out[i] = sourcetext.Escape(text)
	}

	return out
}

// versionTooLarge returns the error of a version of artifactType that is size bytes
// encoded, over [MaxBody], which the client does not send.
func versionTooLarge(artifactType string, size int64) *Error {
	return &Error{
		Code:  CodePayloadTooLarge,
		Type:  artifactType,
		Limit: MaxBody,
		Message: fmt.Sprintf("Shrink the files of this version of %s to about 24 MiB together. A request body is at "+
			"most %d bytes encoded, and this version is %d.", artifactType, MaxBody, size),
	}
}
