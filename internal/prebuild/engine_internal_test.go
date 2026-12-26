package prebuild

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// TestCarriesUser is a proxy URL with user information and one without, with a scheme
// or without.
func TestCarriesUser(t *testing.T) {
	for url, want := range map[string]bool{
		"http://proxy.example.com:3128":           false,
		"proxy.example.com:3128":                  false,
		"":                                        false,
		"http://user:password@proxy.example.com":  true,
		"http://user@proxy.example.com:3128":      true,
		"user:password@proxy.example.com:3128":    true,
		"socks5://user@proxy.example.com:1080/":   true,
		"http://:password@proxy.example.com:3128": true,
		"http:/user:pw@proxy.example.com:3128":    true,
		"http:\\/user:pw@proxy.example.com:3128":  true,
		"http://user:p/w@proxy.example.com:3128":  true,
		"http://proxy.example.com:3128/a@b":       true,
	} {
		if got := carriesUser(url); got != want {
			t.Errorf("carriesUser(%q) is %v, want %v", url, got, want)
		}
	}
}

// TestWithoutUser is a proxy value with user information, which comes out without it;
// one without, which comes out as it is; and one with an @ that does not read as a URL
// with a user, or keeps an @ without it, which is left out.
func TestWithoutUser(t *testing.T) {
	for value, want := range map[string]string{
		"http://proxy.example.com:3128":               "http://proxy.example.com:3128",
		"proxy.example.com:3128":                      "proxy.example.com:3128",
		"":                                            "",
		"localhost,.example.com":                      "localhost,.example.com",
		"http://user:password@proxy.example.com":      "http://proxy.example.com",
		"http://user@proxy.example.com:3128":          "http://proxy.example.com:3128",
		"http://user:pa%40ss@proxy.example.com:3128/": "http://proxy.example.com:3128/",
		"socks5://user@proxy.example.com:1080/":       "socks5://proxy.example.com:1080/",
		"http://:password@proxy.example.com:3128":     "http://proxy.example.com:3128",
		"http://user:p@ss@proxy.example.com:3128":     "http://proxy.example.com:3128",
		"http://qory:pw@[2001:db8::1]:3128":           "http://[2001:db8::1]:3128",
	} {
		if got, ok := withoutUser(value); !ok || got != want {
			t.Errorf("withoutUser(%q) is %q, %v, want %q", value, got, ok, want)
		}
	}
	for _, value := range []string{
		"user:password@proxy.example.com:3128",
		"http:/user:pw@proxy.example.com:3128",
		"http:\\/user:pw@proxy.example.com:3128",
		"http://user:p/w@proxy.example.com:3128",
		"http://user:p#w@proxy.example.com:3128",
		"http://proxy.example.com:3128/a@b",
		"http://user:pw@",
		"localhost,user@example.com",
	} {
		if got, ok := withoutUser(value); ok || got != "" {
			t.Errorf("withoutUser(%q) is %q, %v, want it left out", value, got, ok)
		}
	}
}

// TestAllowedStripsAProxysUser is the environment the programs get: the allowed
// variables, the proxies and authorities among them, and a certificate variable the
// deployment adds. Behind a wall, a proxy with a user
// comes without it, and a proxy that does not read as a URL with a user, or a NO_PROXY
// with an @, is left out and named once. Without a wall, every proxy with an @ is left
// out and named once.
func TestAllowedStripsAProxysUser(t *testing.T) {
	env := []string{
		"PATH=/usr/bin", "GITHUB_TOKEN=x", "HTTPS_PROXY=http://proxy.example.com:3128",
		"http_proxy=http://user:pw@proxy.example.com", "NO_PROXY=localhost,.example.com",
		"http_proxy=http://user:pw2@proxy.example.com:3128", "all_proxy=user:pw@proxy.example.com:1080",
		"all_proxy=http:/user:pw@proxy.example.com", "no_proxy=user@example.com", "SSL_CERT_FILE=/etc/ssl/ca.pem",
		"BUILDX_BUILDER=remote", "BUILDX_CONFIG=/etc/buildx", "MY_TOOLS_CA=/etc/ssl/ca.pem", "GIT_SSL_CAINFO=/etc/ssl/ca.pem",
	}
	out, withheld := allowed(env, true, []string{"MY_TOOLS_CA"})
	want := []string{
		"PATH=/usr/bin", "HTTPS_PROXY=http://proxy.example.com:3128", "http_proxy=http://proxy.example.com",
		"NO_PROXY=localhost,.example.com", "http_proxy=http://proxy.example.com:3128", "SSL_CERT_FILE=/etc/ssl/ca.pem",
		"MY_TOOLS_CA=/etc/ssl/ca.pem", "GIT_SSL_CAINFO=/etc/ssl/ca.pem",
	}
	if !reflect.DeepEqual(out, want) || !reflect.DeepEqual(withheld, []string{"all_proxy", "no_proxy"}) {
		t.Errorf("behind a wall, allowed is %v, withheld %v; want %v", out, withheld, want)
	}
	out, withheld = allowed(env, false, nil)
	want = []string{"PATH=/usr/bin", "HTTPS_PROXY=http://proxy.example.com:3128", "NO_PROXY=localhost,.example.com", "SSL_CERT_FILE=/etc/ssl/ca.pem", "GIT_SSL_CAINFO=/etc/ssl/ca.pem"}
	if !reflect.DeepEqual(out, want) || !reflect.DeepEqual(withheld, []string{"http_proxy", "all_proxy", "no_proxy"}) {
		t.Errorf("without a wall, allowed is %v, withheld %v; want %v", out, withheld, want)
	}
	for _, c := range []struct{ name, value string }{{"NO_PROXY", "http://user:pw@proxy.example.com"}, {"no_proxy", "a@b"}} {
		if v, ok := ProxyValue(c.name, c.value); ok || v != "" {
			t.Errorf("ProxyValue(%s, %q) is %q, %v", c.name, c.value, v, ok)
		}
	}
}

// TestWallProxiesStripTheUser is the proxies of a docker configuration as the seed
// step's entries and the build's docker configuration have them: a value with a user
// without it, a value without one as it is, and a value with an @ that is not such a
// URL, or a NO_PROXY with an @, left out, with its name.
func TestWallProxiesStripTheUser(t *testing.T) {
	proxies := json.RawMessage(`{"default":{"httpProxy":"http://proxy.example.com:3128","httpsProxy":"http://qory:pw@proxy.example.com:3128",` +
		`"noProxy":"localhost","allProxy":"http:/qory:pw@proxy.example.com:3128"}}`)
	entries, withheld, err := proxyEntries(proxies)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"HTTP_PROXY=http://proxy.example.com:3128", "http_proxy=http://proxy.example.com:3128",
		"HTTPS_PROXY=http://proxy.example.com:3128", "https_proxy=http://proxy.example.com:3128",
		"NO_PROXY=localhost", "no_proxy=localhost",
	}
	if !reflect.DeepEqual(entries, want) || withheld != nil {
		t.Errorf("the entries are %v, withheld %v; want %v", entries, withheld, want)
	}
	entries, withheld, _ = proxyEntries(json.RawMessage(`{"default":{"httpProxy":"http:/qory:pw@proxy.example.com:3128","noProxy":"qory@example.com"}}`))
	if entries != nil || !reflect.DeepEqual(withheld, []string{"HTTP_PROXY", "NO_PROXY"}) {
		t.Errorf("the entries are %v, withheld %v", entries, withheld)
	}
	dir := t.TempDir()
	folder := filepath.Join(dir, "docker")
	if err := writeDockerConfig(folder, map[string]json.RawMessage{"auths": json.RawMessage(`{}`)}, ""); err != nil {
		t.Fatal(err)
	}
	out, left, err := buildConfig(dir, folder, "", proxies)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(left, []string{"ALL_PROXY"}) {
		t.Errorf("the build's docker configuration leaves out %v, want ALL_PROXY", left)
	}
	data, err := os.ReadFile(filepath.Join(out, dockerConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Auths   map[string]any               `json:"auths"`
		Proxies map[string]map[string]string `json:"proxies"`
	}
	if err := json.Unmarshal(data, &got); err != nil || got.Auths == nil {
		t.Fatalf("the build's docker configuration is %s: %v", data, err)
	}
	wantProxies := map[string]map[string]string{"default": {
		"httpProxy": "http://proxy.example.com:3128", "httpsProxy": "http://proxy.example.com:3128", "noProxy": "localhost",
	}}
	if !reflect.DeepEqual(got.Proxies, wantProxies) {
		t.Errorf("the build's proxies are %v, want %v", got.Proxies, wantProxies)
	}
}

// TestBuildConfigNamesWhatItLeavesOut is the build's docker configuration of proxies
// that it leaves out, under every host and in any case: a noProxy with an @, an
// allProxy, an ftpProxy and an httpsProxy that have an @ but are not such a URL, and a
// member that is none of the proxies, which docker does not read. Each proxy's variable
// is named once, in the order of [proxyNames]; the other member is not named. A proxy
// that is not a string, under any host, refuses the configuration.
func TestBuildConfigNamesWhatItLeavesOut(t *testing.T) {
	proxies := json.RawMessage(`{"default":{"httpProxy":"http://proxy.example.com:3128","noProxy":"localhost,qory@example.com",` +
		`"FTPProxy":"ftp:/qory:pw@proxy.example.com:21","allProxy":"socks5:/qory:pw@proxy.example.com:1080","extraProxy":"http://proxy.example.com:3128"},` +
		`"tcp://docker.example:2376":{"httpsProxy":"http:/qory:pw@proxy.example.com:3128","NoProxy":"a@b","httpProxy":"http://qory:pw@proxy.example.com:3128"}}`)
	dir := t.TempDir()
	folder := filepath.Join(dir, "docker")
	if err := writeDockerConfig(folder, map[string]json.RawMessage{}, ""); err != nil {
		t.Fatal(err)
	}
	out, left, err := buildConfig(dir, folder, "", proxies)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"HTTPS_PROXY", "NO_PROXY", "ALL_PROXY", "FTP_PROXY"}; !reflect.DeepEqual(left, want) {
		t.Errorf("the build's docker configuration leaves out %v, want %v", left, want)
	}
	data, err := os.ReadFile(filepath.Join(out, dockerConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Proxies map[string]map[string]string `json:"proxies"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("the build's docker configuration is %s: %v", data, err)
	}
	want := map[string]map[string]string{
		"default":                   {"httpProxy": "http://proxy.example.com:3128"},
		"tcp://docker.example:2376": {"httpProxy": "http://proxy.example.com:3128"},
	}
	if !reflect.DeepEqual(got.Proxies, want) {
		t.Errorf("the build's proxies are %v, want %v", got.Proxies, want)
	}
	for _, p := range []string{`{"default":{"ftpProxy":5}}`, `{"tcp://docker.example:2376":{"HTTPProxy":["http://proxy.example.com:3128"]}}`} {
		var refusal *RefusedError
		if _, _, err := buildConfig(t.TempDir(), folder, "", json.RawMessage(p)); !errors.As(err, &refusal) || err.Error() != textProxiesUnread {
			t.Errorf("%s: %v, want %q", p, err, textProxiesUnread)
		}
	}
}
