package cmd

import (
	"encoding/json"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/qoryai/forager/accesskey"
)

// TestLoginDocuments compares each request of a log-in with the fixture of the member
// contract that has its values, and reads the contract's fixtures of the answers.
func TestLoginDocuments(t *testing.T) {
	const attempt = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"
	for fixture, doc := range map[string]any{
		`{"version":1,"email":"dana@example.com"}`:                                                                                                      loginCodeRequest{Version: 1, Email: "dana@example.com"},
		`{"version":1,"email":"dana@example.com","computer":"dana-macbook","password":"example-password"}`:                                              loginRequest{Version: 1, Email: "dana@example.com", Computer: "dana-macbook", Password: "example-password"},
		`{"version":1,"email":"dana@example.com","computer":"dana-macbook","attempt":"AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8","code":"K7QM-2XVD"}`: loginRequest{Version: 1, Email: "dana@example.com", Computer: "dana-macbook", Attempt: attempt, Code: "K7QM-2XVD"},
	} {
		if b, err := json.Marshal(doc); err != nil || string(b) != fixture {
			t.Errorf("the request is\n%s\nwant\n%s", b, fixture)
		}
	}
	for _, c := range []struct {
		fixture   string
		got, want any
	}{
		{`{"version":1,"attempt":"` + attempt + `"}`, &loginCodeAnswer{}, &loginCodeAnswer{1, attempt}},
		{`{"version":1,"enrolment_code":"qecm_01JB8Z3K5Q7R9T2V4W6X8Y0A1C.uoES-kuj1vk0sq0qoGlmAg","member":"dana"}`, &loginAnswer{}, &loginAnswer{1, "qecm_01JB8Z3K5Q7R9T2V4W6X8Y0A1C.uoES-kuj1vk0sq0qoGlmAg", "dana"}},
		{`{"version":1,"member":"dana","computer":"dana-macbook-2"}`, &memberAnswer{}, &memberAnswer{1, "dana", "dana-macbook-2"}},
	} {
		if err := json.Unmarshal([]byte(c.fixture), c.got); err != nil || !reflect.DeepEqual(c.got, c.want) {
			t.Errorf("%s reads as %+v: %v", c.fixture, c.got, err)
		}
	}
}

// TestApiaryEnrolRefusesAHostName has qory apiary enrol refuse a host name that does not
// fit a key's name: only the log-in makes one fit.
func TestApiaryEnrolRefusesAHostName(t *testing.T) {
	const code = "qecd_01JB8Z3K5Q7R9T2V4W6X8Y0A1C.uoES-kuj1vk0sq0qoGlmAg"
	err := apiaryEnrol(t.Context(), io.Discard, io.Discard, kindDiagnostics, "https://apiary.example", code, accesskey.DefaultName("Dana's MacBook"))
	if err == nil || ExitCode(err) != ExitInput || !strings.HasPrefix(err.Error(), "Give this computer a host name of letters, digits, dots, underscores and dashes: ") {
		t.Errorf("the error is %v", err)
	}
}

// TestFittingName makes a key's name of host names that fit and that do not.
func TestFittingName(t *testing.T) {
	for host, want := range map[string]string{
		"dana-macbook":            "dana-macbook",
		"dana-macbook.local":      "dana-macbook",
		"laptop.home.example":     "laptop",
		"10.0.0.5":                "10.0.0.5",
		".home.example":           "home.example",
		"Dana's MacBook":          "Dana-s-MacBook",
		"-dana_1-":                "dana_1",
		"計算機":                     "computer",
		"":                        "computer",
		strings.Repeat("é a", 60): "a" + strings.Repeat("-a", 31),
	} {
		got := fittingName(host)
		if got != want || accesskey.CheckName(got) != nil {
			t.Errorf("fittingName(%q) = %q, want %q", host, got, want)
		}
	}
}
