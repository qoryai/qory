package prebuild

import (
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
