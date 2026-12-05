package prebuild

import (
	"encoding/json"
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
// variables, the proxies and authorities among them, a proxy with a user without it,
// and not a proxy that does not read as a URL, which is named once.
func TestAllowedStripsAProxysUser(t *testing.T) {
	env := []string{
		"PATH=/usr/bin", "GITHUB_TOKEN=x", "HTTPS_PROXY=http://proxy.example.com:3128",
		"http_proxy=http://user:pw@proxy.example.com", "NO_PROXY=localhost,.example.com",
		"http_proxy=http://user:pw2@proxy.example.com:3128", "all_proxy=user:pw@proxy.example.com:1080",
		"all_proxy=http:/user:pw@proxy.example.com", "SSL_CERT_FILE=/etc/ssl/ca.pem", "BUILDX_BUILDER=remote", "BUILDX_CONFIG=/etc/buildx",
	}
	out, withheld := allowed(env)
	want := []string{
		"PATH=/usr/bin", "HTTPS_PROXY=http://proxy.example.com:3128", "http_proxy=http://proxy.example.com",
		"NO_PROXY=localhost,.example.com", "http_proxy=http://proxy.example.com:3128", "SSL_CERT_FILE=/etc/ssl/ca.pem",
	}
	if !reflect.DeepEqual(out, want) {
		t.Errorf("allowed is %v, want %v", out, want)
	}
	if !reflect.DeepEqual(withheld, []string{"all_proxy"}) {
		t.Errorf("withheld is %v", withheld)
	}
}

// TestWallProxiesStripTheUser is the proxies of a docker configuration as the seed
// step's entries and the build's docker configuration have them: a value with a user
// without it, a value without one as it is, and a value with an @ that is not such a
// URL left out, of the entries with its name.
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
	entries, withheld, _ = proxyEntries(json.RawMessage(`{"default":{"httpProxy":"http:/qory:pw@proxy.example.com:3128"}}`))
	if entries != nil || !reflect.DeepEqual(withheld, []string{"HTTP_PROXY"}) {
		t.Errorf("the entries are %v, withheld %v", entries, withheld)
	}
	dir := t.TempDir()
	folder := filepath.Join(dir, "docker")
	if err := writeDockerConfig(folder, map[string]json.RawMessage{"auths": json.RawMessage(`{}`)}, ""); err != nil {
		t.Fatal(err)
	}
	out, err := buildConfig(dir, folder, "", proxies)
	if err != nil {
		t.Fatal(err)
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
