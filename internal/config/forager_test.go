package config_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/forager/accesskey"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"

	"github.com/qoryai/qory/internal/config"
)

// serverKey is a server's signing key of the test's own, and the pin of it as
// forager.yaml writes one. A key whose public key contains qak_ or qrk_ in any case,
// about 1 in 27,000, is drawn again. accesskey.SecretInPinEntry, in Forager 1056b47d,
// refuses a pin's public key that starts with qak_ or qrk_ in any case, about 1 in
// 1,000,000 keys, as one that contains a secret, and no test that calls serverKey means
// to prove that refusal. The redraw is wider than that rule: SecretInPinEntry accepts a
// valid key that contains either text after its first character.
func serverKey(t *testing.T) (*accesskey.Key, string) {
	t.Helper()
	for {
		k, err := accesskey.Generate()
		if err != nil {
			t.Fatal(err)
		}
		if !accesskey.ContainsSecret(k.PublicKey().String()) {
			return k, "[{alg: ed25519, public_key: " + k.PublicKey().String() + "}]"
		}
	}
}

// foragerFile writes the machine's forager.yaml under the configuration directory. The
// test must set XDG_CONFIG_HOME first, as hermetic does, or the file would land in the
// package folder while Load reads another one.
func foragerFile(t *testing.T, body string) string {
	t.Helper()
	home := os.Getenv("XDG_CONFIG_HOME")
	if home == "" {
		t.Fatal("foragerFile: call hermetic(t) first, so the file is in a temporary configuration directory")
	}
	path := filepath.Join(home, "qory", config.ForagerFileName)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestForagerFileReadsBothSections reads gateway.egress, gateway.server and
// session.instance, lists them with the file as origin and the pin by its fingerprint,
// and carries them on the configuration a checkout loads.
func TestForagerFileReadsBothSections(t *testing.T) {
	hermetic(t)
	signer, pin := serverKey(t)
	path := foragerFile(t, "apiVersion: qory.dev/v1alpha1\ngateway:\n  egress:\n    mode: enforce\n    allow: [api.anthropic.com, \"*.github.com\"]\n    deny: [gist.github.com, \"*.ads.example\"]\n  server:\n    url: https://qory.example\n    access_key_id: ak_f1xt0re000000000\n    apiary_public_key: "+pin+"\nsession:\n  instance:\n    name: build-01\n")
	c, err := config.Load(t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	r := c.Forager
	if r == nil || r.File != path || r.Egress == nil || r.Egress.Mode != "enforce" || strings.Join(r.Egress.Allow, " ") != "api.anthropic.com *.github.com" || strings.Join(r.Egress.Deny, " ") != "gist.github.com *.ads.example" {
		t.Fatalf("egress read as %+v", r)
	}
	if r.Server == nil || r.Server.URL != "https://qory.example" || r.Server.AccessKeyID != "ak_f1xt0re000000000" || r.Server.AccessKeyIDFrom != path || len(r.Server.Pin) != 1 || r.Server.Pin[0].PublicKey != signer.PublicKey().String() || r.Server.PinFrom != path || r.InstanceName != "build-01" {
		t.Fatalf("server read as %+v", r.Server)
	}
	rows := map[string]config.Row{}
	for _, row := range c.Rows() {
		rows[row.Key] = row
	}
	for key, want := range map[string]string{"gateway.egress.mode": "enforce", "gateway.egress.allow": "api.anthropic.com, *.github.com", "gateway.egress.deny": "gist.github.com, *.ads.example", "gateway.server.url": "https://qory.example", "gateway.server.access_key_id": "ak_f1xt0re000000000",
		"gateway.server.apiary_public_key": "fingerprint " + signer.Fingerprint(), "session.instance.name": "build-01"} {
		if rows[key].Value != want || rows[key].Origin != path {
			t.Errorf("%s: %+v, want %q from %s", key, rows[key], want, path)
		}
	}
}

// TestForagerFileSectionsMapAsBefore is every section of forager.yaml read into the
// fields the run takes: gateway holds egress, server, credentials and integrations,
// session holds instance and run, and wall stays at the top. qory access-key enrol's
// reader of the instance's name alone reads session.instance.name too.
func TestForagerFileSectionsMapAsBefore(t *testing.T) {
	hermetic(t)
	path := foragerFile(t, `apiVersion: qory.dev/v1alpha1
gateway:
  egress:
    mode: enforce
    allow: [api.example.com]
    deny: [ads.example.com]
  server:
    url: https://apiary.example
    access_key_id: ak_0123456789abcdef
  credentials:
    model:
      env: MODEL_TOKEN
      hosts: [api.example.com]
  integrations:
    github:
      settings: {owner: example}
session:
  instance:
    name: build-01
  run:
    timeout: 2h
    stop_signal: SIGINT
    stop_grace: 20s
wall:
  adapter: docker
  image: example.com/agent:1
`)
	c, err := config.Load(t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	r := c.Forager
	switch {
	case r == nil || r.File != path:
		t.Fatalf("read as %+v", r)
	case r.Egress == nil || r.Egress.Mode != "enforce" || strings.Join(r.Egress.Allow, " ") != "api.example.com" || strings.Join(r.Egress.Deny, " ") != "ads.example.com":
		t.Errorf("gateway.egress read as %+v", r.Egress)
	case r.Server == nil || r.Server.URL != "https://apiary.example" || r.Server.AccessKeyID != "ak_0123456789abcdef":
		t.Errorf("gateway.server read as %+v", r.Server)
	case len(r.Credentials) != 1 || r.Credentials[0].Name != "model" || r.Credentials[0].Env != "MODEL_TOKEN":
		t.Errorf("gateway.credentials read as %+v", r.Credentials)
	case len(r.Integrations) != 1 || r.Integrations[0].Key != "github" || r.Integrations[0].Program != "qory-github" || string(r.Integrations[0].Settings) != `{"owner":"example"}`:
		t.Errorf("gateway.integrations read as %+v", r.Integrations)
	case r.InstanceName != "build-01":
		t.Errorf("session.instance.name read as %q", r.InstanceName)
	case r.Timeout != 2*time.Hour || r.StopSignal != "SIGINT" || r.StopGrace != 20*time.Second:
		t.Errorf("session.run read as %v, %q, %v", r.Timeout, r.StopSignal, r.StopGrace)
	case r.Wall == nil || r.Wall.Adapter != config.WallDocker || r.Wall.Image != "example.com/agent:1":
		t.Errorf("wall read as %+v", r.Wall)
	}
	in, err := config.LoadForagerInstance()
	if err != nil || in == nil || in.File != path || in.InstanceName != "build-01" {
		t.Errorf("the instance alone: %+v, %v", in, err)
	}
	foragerFile(t, "gateway: {server: {url: \"https://apiary.example\"}}\n")
	if in, err := config.LoadForagerInstance(); err != nil || in == nil || in.InstanceName != "" {
		t.Errorf("no session section: %+v, %v", in, err)
	}
}

// TestForagerFileReadsTheWall reads the wall section, lists it, and lists no wall as the
// default when the file names none.
func TestForagerFileReadsTheWall(t *testing.T) {
	hermetic(t)
	path := foragerFile(t, "wall:\n  adapter: docker\n  image: example.com/agent:1\n  command: podman\n  helper: /opt/qory/qory-linux\n  env: [ANTHROPIC_API_KEY, GH_TOKEN]\n  user: \"1000:1000\"\n  mounts: [/srv/data:ro, /srv/cache]\n  cpus: \"3.5\"\n  memory: 14g\n  pids_limit: 4096\n  shm_size: 2g\n  ca_env: [SSL_CERT_FILE, MY_TOOLS_CA]\n  setup: inside\nsession:\n  run:\n    timeout: 5h30m\n    stop_signal: SIGINT\n    stop_grace: 30s\ngateway:\n  credentials:\n    product:\n      adapter: [/opt/adapters/git-host, --repo, \"${argument}\"]\n      argument: \"[a-z0-9-]+/[a-z0-9-]+\"\n      hosts: [\"*.example.com\"]\n      placeholders: [GIT_HOST_TOKEN]\n    model:\n      env: MODEL_TOKEN\n      hosts: [api.model.example]\n      auth: {scheme: header, header: X-Api-Key}\n")
	c, err := config.Load(t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	w := c.Forager.Wall
	if w == nil || w.Adapter != config.WallDocker || w.Image != "example.com/agent:1" || w.Command != "podman" || w.Helper != "/opt/qory/qory-linux" || w.User != "1000:1000" || strings.Join(w.Env, " ") != "ANTHROPIC_API_KEY GH_TOKEN" {
		t.Fatalf("wall read as %+v", w)
	}
	rows := map[string]config.Row{}
	for _, row := range c.Rows() {
		rows[row.Key] = row
	}
	for key, want := range map[string]string{"wall.adapter": "docker", "wall.image": "example.com/agent:1 (a reference)", "wall.env": "ANTHROPIC_API_KEY, GH_TOKEN", "wall.command": "podman", "wall.helper": "/opt/qory/qory-linux",
		"wall.mounts": "/srv/data:ro, /srv/cache", "wall.cpus": "3.5", "wall.memory": "14g", "wall.pids_limit": "4096", "wall.shm_size": "2g",
		"session.run.timeout": "5h30m0s", "session.run.stop_grace": "30s", "session.run.stop_signal": "SIGINT", "wall.ca_env": "SSL_CERT_FILE, MY_TOOLS_CA",
		"wall.setup": "inside", "gateway.credentials.product": "adapter /opt/adapters/git-host", "gateway.credentials.model": "env MODEL_TOKEN"} {
		if rows[key].Value != want || rows[key].Origin != path {
			t.Errorf("%s: %+v, want %q from %s", key, rows[key], want, path)
		}
	}
	if w.Setup != config.SetupInside {
		t.Errorf("wall.setup read as %q, want inside", w.Setup)
	}
	foragerFile(t, "gateway: {egress: {mode: observe}}\n")
	c, err = config.Load(t.TempDir(), true)
	if err != nil || c.Forager.Wall != nil {
		t.Fatalf("no wall section: %+v, %v", c.Forager, err)
	}
	for _, row := range c.Rows() {
		if row.Key == "wall.adapter" && (row.Value != "(none)" || row.Origin != config.Default) {
			t.Errorf("no wall listed as %+v", row)
		}
	}
}

// TestWallSetupIsOutsideOrInside reads wall.setup: absent, it is empty, which a run reads
// as outside, and listed by no row; outside and inside are read as written; any other
// value is refused with the fix first and the value quoted.
func TestWallSetupIsOutsideOrInside(t *testing.T) {
	hermetic(t)
	foragerFile(t, "wall:\n  adapter: docker\n")
	r, err := config.LoadForager()
	if err != nil || r.Wall.Setup != "" {
		t.Fatalf("absent: %+v, %v", r, err)
	}
	for _, row := range r.Rows() {
		if row.Key == "wall.setup" {
			t.Errorf("absent: listed as %+v", row)
		}
	}
	for _, v := range []string{config.SetupOutside, config.SetupInside} {
		foragerFile(t, "wall:\n  adapter: docker\n  setup: "+v+"\n")
		if r, err := config.LoadForager(); err != nil || r.Wall.Setup != v {
			t.Errorf("%s: %+v, %v", v, r, err)
		}
	}
	path := foragerFile(t, "wall:\n  adapter: docker\n  setup: Outside\n")
	_, err = config.LoadForager()
	want := "Set wall.setup to outside or inside, or remove it.\n  The value is \"Outside\", and outside is the default.\n  wall.setup is in " + path + "."
	if err == nil || err.Error() != want {
		t.Errorf("Outside: %v, want %s", err, want)
	}
}

// TestMachineIsAnAdaptersName reads machine: absent, it is empty and listed by no row;
// aws-ec2, none and a name of 64 characters are read as written and listed with the file
// as origin; an empty value, one with a capital, one that starts with a digit, one with
// an underscore and one of 65 characters stop the load with the fix first and the value
// quoted.
func TestMachineIsAnAdaptersName(t *testing.T) {
	hermetic(t)
	foragerFile(t, "apiVersion: qory.dev/v1alpha1\n")
	r, err := config.LoadForager()
	if err != nil || r.Machine != "" {
		t.Fatalf("absent: %+v, %v", r, err)
	}
	for _, row := range r.Rows() {
		if row.Key == "machine" {
			t.Errorf("absent: listed as %+v", row)
		}
	}
	for _, v := range []string{"aws-ec2", "none", "a" + strings.Repeat("0", 63)} {
		path := foragerFile(t, "machine: "+v+"\n")
		r, err := config.LoadForager()
		if err != nil || r.Machine != v {
			t.Errorf("%s: %+v, %v", v, r, err)
			continue
		}
		if !slices.Contains(r.Rows(), config.Row{Key: "machine", Value: v, Origin: path}) {
			t.Errorf("%s: no machine row in %+v", v, r.Rows())
		}
	}
	for _, v := range []string{`""`, "AWS-ec2", "2cloud", "aws_ec2", "a" + strings.Repeat("0", 64)} {
		path := foragerFile(t, "machine: "+v+"\n")
		_, err := config.LoadForager()
		shown := v
		if v != `""` {
			shown = `"` + v + `"`
		}
		want := "Set machine to 1 to 64 of a-z, 0-9, and -, the first a letter, or remove it.\n  The value is " + shown + ". Examples are aws-ec2 and none.\n  machine is in " + path + "."
		if err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %s", v, err, want)
		}
	}
}

// TestWallEngineProxyFileIsAnAbsolutePath reads wall.engine_proxy_file: absent, it is
// empty and listed by no row; an absolute path is read as written, without the file
// being read, and listed as the path; a relative path and an empty one stop the load
// with the fix first and the value quoted.
func TestWallEngineProxyFileIsAnAbsolutePath(t *testing.T) {
	hermetic(t)
	foragerFile(t, "wall:\n  adapter: docker\n")
	r, err := config.LoadForager()
	if err != nil || r.Wall.EngineProxyFile != "" {
		t.Fatalf("absent: %+v, %v", r, err)
	}
	for _, row := range r.Rows() {
		if row.Key == "wall.engine_proxy_file" {
			t.Errorf("absent: listed as %+v", row)
		}
	}
	path := foragerFile(t, "wall:\n  adapter: docker\n  engine_proxy_file: /etc/qory/engine-proxy.json\n")
	if r, err = config.LoadForager(); err != nil || r.Wall.EngineProxyFile != "/etc/qory/engine-proxy.json" {
		t.Fatalf("absolute: %+v, %v", r, err)
	}
	if !slices.Contains(r.Rows(), config.Row{Key: "wall.engine_proxy_file", Value: "/etc/qory/engine-proxy.json", Origin: path}) {
		t.Errorf("no wall.engine_proxy_file row in %+v", r.Rows())
	}
	for v, shown := range map[string]string{"etc/qory/engine-proxy.json": `"etc/qory/engine-proxy.json"`, `""`: `""`} {
		path := foragerFile(t, "wall:\n  adapter: docker\n  engine_proxy_file: "+v+"\n")
		_, err := config.LoadForager()
		want := "Set wall.engine_proxy_file to an absolute path, or remove it.\n  The value is " + shown + ".\n  wall.engine_proxy_file is in " + path + "."
		if err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %s", v, err, want)
		}
	}
}

// TestForagerFileDefaults is no file, an empty file and a file with one section: what is
// absent is observe everything and files only, listed as defaults, and the secret may
// come from the environment.
func TestForagerFileDefaults(t *testing.T) {
	hermetic(t)
	c, err := config.Load(t.TempDir(), true)
	if err != nil || c.Forager != nil {
		t.Fatalf("no file: %+v, %v", c.Forager, err)
	}
	rows := map[string]config.Row{}
	for _, row := range c.Rows() {
		rows[row.Key] = row
	}
	if rows["gateway.egress.mode"].Value != "observe" || rows["gateway.egress.mode"].Origin != config.Default || rows["gateway.egress.deny"].Value != "(none)" || rows["gateway.server.url"].Value != "(none)" {
		t.Errorf("default rows %+v", rows)
	}
	foragerFile(t, "apiVersion: qory.dev/v1alpha1\n")
	if c, err = config.Load(t.TempDir(), true); err != nil || c.Forager == nil || c.Forager.Egress != nil || c.Forager.Server != nil {
		t.Errorf("empty file: %+v, %v", c.Forager, err)
	}
	signer, _ := serverKey(t)
	serverVariables(t, config.ServerVariables{AccessKeyID: "ak_0123456789abcdef", ApiaryPublicKey: `[{"alg":"ed25519","public_key":"` + signer.PublicKey().String() + `"}]`})
	foragerFile(t, "gateway:\n  server:\n    url: http://127.0.0.1:8787\n")
	c, err = config.Load(t.TempDir(), true)
	if err != nil || c.Forager.Server == nil || c.Forager.Server.AccessKeyID != "ak_0123456789abcdef" || c.Forager.Server.AccessKeyIDFrom != "$QORY_ACCESS_KEY_ID" || len(c.Forager.Server.Pin) != 1 || c.Forager.Server.PinFrom != "$QORY_APIARY_PUBLIC_KEY" || c.Forager.Egress != nil {
		t.Fatalf("the id and the pin from the environment: %+v, %v", c.Forager, err)
	}
	rows = map[string]config.Row{}
	for _, row := range c.Rows() {
		rows[row.Key] = row
	}
	if rows["gateway.server.access_key_id"].Origin != "$QORY_ACCESS_KEY_ID" || rows["gateway.server.apiary_public_key"].Value != "fingerprint "+signer.Fingerprint() || rows["session.instance.name"].Origin != config.Default {
		t.Errorf("rows from the environment: %+v", rows)
	}

	// Neither is required in the file, since enrolment writes them; both are required
	// of a run.
	serverVariables(t, config.ServerVariables{})
	if c, err = config.Load(t.TempDir(), true); err != nil || c.Forager.Server.AccessKeyID != "" || c.Forager.Server.Pin != nil {
		t.Fatalf("a server section with a url alone: %+v, %v", c.Forager.Server, err)
	}
}

// TestForagerFileRefusesTheIDAndThePinTwice is a forager.yaml that sets the access key's
// id or the pin while the environment sets it too, and values in the environment that
// are not one: each is refused, the variable named and no secret quoted.
func TestForagerFileRefusesTheIDAndThePinTwice(t *testing.T) {
	hermetic(t)
	signer, pin := serverKey(t)
	envPin := `[{"alg":"ed25519","public_key":"` + signer.PublicKey().String() + `"}]`
	path := foragerFile(t, "gateway:\n  server:\n    url: https://qory.example\n    access_key_id: ak_f1xt0re000000000\n    apiary_public_key: "+pin+"\n")
	serverVariables(t, config.ServerVariables{AccessKeyID: "ak_0123456789abcdef"})
	if _, err := config.Load(t.TempDir(), true); err == nil || err.Error() != "Set gateway.server.access_key_id or QORY_ACCESS_KEY_ID, not both.\n  Both are set.\n  gateway.server.access_key_id is in "+path+"." {
		t.Errorf("the id twice: %v", err)
	}
	serverVariables(t, config.ServerVariables{ApiaryPublicKey: envPin})
	if _, err := config.Load(t.TempDir(), true); err == nil || err.Error() != "Set gateway.server.apiary_public_key or QORY_APIARY_PUBLIC_KEY, not both.\n  Both are set.\n  gateway.server.apiary_public_key is in "+path+"." {
		t.Errorf("the pin twice: %v", err)
	}
	foragerFile(t, "gateway:\n  server:\n    url: https://qory.example\n")
	const secret = "qak_AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyA"
	for _, c := range []struct{ id, pin, want string }{
		{"AK_F1XT0RE000000000", "", "Set QORY_ACCESS_KEY_ID to an access key id.\n  The access key id \"AK_F1XT0RE000000000\" is not ak_"},
		{secret, "", "Set QORY_ACCESS_KEY_ID to an access key id.\n  The access key id (a value that contains an access key secret)"},
		{"", `{"alg":"ed25519"}`, "Pin your server's keys in QORY_APIARY_PUBLIC_KEY.\n  The pin is not a list"},
		{"", `[{"alg":"ed25519","public_key":"` + secret + `"}]`, "Pin your server's keys in QORY_APIARY_PUBLIC_KEY.\n  The document contains an access key secret"},
		{"", `[{"alg":"ed25519","public_key":"rcFAEfgtHFbZVqpPnXPYhYNhpgYEhSXg0Ixjjcdd2Mc"}]`, "Pin your server's keys in QORY_APIARY_PUBLIC_KEY.\n  It lists the Forager contract's published fixture key"},
	} {
		serverVariables(t, config.ServerVariables{AccessKeyID: c.id, ApiaryPublicKey: c.pin})
		_, err := config.Load(t.TempDir(), true)
		if err == nil || !strings.HasPrefix(err.Error(), c.want) || strings.Contains(err.Error(), "AQIDBAUG") {
			t.Errorf("%q %q: %v, want %q", c.id, c.pin, err, c.want)
		}
	}
}

// Two server public keys whose base64url contains qak_ and QRK_. A one-off program
// found them: it made Ed25519 keys from the seeds SHA-256("qory pin-exempt test key
// qak_" or "... QRK_", then a big-endian uint64 counter), and kept the first key that
// contains the text, that accesskey.ParsePublicKey reads and that PublicKey.Check
// passes, at counters 792413 and 298278.
const (
	pinKeyQak = "5SDoeW8KoXUu3HsttjTPTeJzn09DpiSRkf11Gqak_es"
	pinKeyQRK = "EhnhC_UcQRK_c9QsrBKFeNww1k3aYbp3rXFEz20Wf6k"
)

// TestForagerFileReadsAPinKeyThatContainsASecretPrefix is a pin whose public key is
// one valid key that contains qak_ or QRK_: forager.yaml and QORY_APIARY_PUBLIC_KEY
// read it.
func TestForagerFileReadsAPinKeyThatContainsASecretPrefix(t *testing.T) {
	hermetic(t)
	for _, key := range []string{pinKeyQak, pinKeyQRK} {
		t.Run("forager.yaml/"+key, func(t *testing.T) {
			path := foragerFile(t, "gateway:\n  server:\n    url: https://qory.example\n    apiary_public_key: [{alg: ed25519, public_key: "+key+"}]\n")
			c, err := config.Load(t.TempDir(), true)
			if err != nil {
				t.Fatal(err)
			}
			if s := c.Forager.Server; len(s.Pin) != 1 || s.Pin[0].PublicKey != key || s.PinFrom != path {
				t.Errorf("the pin read as %+v from %s", s.Pin, s.PinFrom)
			}
		})
		t.Run("QORY_APIARY_PUBLIC_KEY/"+key, func(t *testing.T) {
			foragerFile(t, "gateway:\n  server:\n    url: https://qory.example\n")
			serverVariables(t, config.ServerVariables{ApiaryPublicKey: `[{"alg":"ed25519","public_key":"` + key + `"}]`})
			c, err := config.Load(t.TempDir(), true)
			if err != nil {
				t.Fatal(err)
			}
			if s := c.Forager.Server; len(s.Pin) != 1 || s.Pin[0].PublicKey != key || s.PinFrom != config.EnvOrigin+accesskey.EnvPin {
				t.Errorf("the pin read as %+v from %s", s.Pin, s.PinFrom)
			}
		})
	}
}

// TestForagerFileRefusesASecretInAPinsAlg is a pin entry whose alg contains an access
// key secret or a run key, beside a valid public key that contains the other prefix:
// forager.yaml and QORY_APIARY_PUBLIC_KEY refuse it for the alg's prefix, and the
// refusal quotes neither. A scan of the key alone would return the other prefix's error.
func TestForagerFileRefusesASecretInAPinsAlg(t *testing.T) {
	hermetic(t)
	for _, c := range []struct{ alg, key, want string }{
		{"qrk_AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyA", pinKeyQak, "The document contains a run key"},
		{"qak_AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyA", pinKeyQRK, "The document contains an access key secret"},
	} {
		serverVariables(t, config.ServerVariables{})
		path := foragerFile(t, "gateway:\n  server:\n    url: https://qory.example\n    apiary_public_key: [{alg: "+c.alg+", public_key: "+c.key+"}]\n")
		_, err := config.Load(t.TempDir(), true)
		if want := "Remove the secret from gateway.server.apiary_public_key.\n  " + c.want; err == nil || !strings.HasPrefix(err.Error(), want) || !strings.HasSuffix(err.Error(), "gateway.server.apiary_public_key is in "+path+".") || strings.Contains(err.Error(), "AQIDBAUG") {
			t.Errorf("forager.yaml, alg %.4s: %v, want %q", c.alg, err, want)
		}
		foragerFile(t, "gateway:\n  server:\n    url: https://qory.example\n")
		serverVariables(t, config.ServerVariables{ApiaryPublicKey: `[{"alg":"` + c.alg + `","public_key":"` + c.key + `"}]`})
		_, err = config.Load(t.TempDir(), true)
		if want := "Pin your server's keys in QORY_APIARY_PUBLIC_KEY.\n  " + c.want; err == nil || !strings.HasPrefix(err.Error(), want) || strings.Contains(err.Error(), "AQIDBAUG") {
			t.Errorf("QORY_APIARY_PUBLIC_KEY, alg %.4s: %v, want %q", c.alg, err, want)
		}
	}
}

// pinKeyStartsQak is a server public key that starts with qaK_. A one-off program
// found it: it made Ed25519 keys from the seeds SHA-256("qory pin-exempt test key
// starts qak_", then a big-endian uint64 counter), and kept the first key that starts
// with qak_ in any letter case, that accesskey.ParsePublicKey reads and that
// PublicKey.Check passes, at counter 5143145.
const pinKeyStartsQak = "qaK_juvG8Q7hwpuGkJe1opX7YF993TJbZMf-wnnoYG0"

// TestForagerFileRefusesAPinKeyThatStartsWithASecretPrefix is a pin whose public key is
// one valid key that starts with qak_ in some letter case, as an access key secret cut
// to 43 characters does: forager.yaml and QORY_APIARY_PUBLIC_KEY refuse it as one that
// contains an access key secret, and the refusal does not contain the key.
func TestForagerFileRefusesAPinKeyThatStartsWithASecretPrefix(t *testing.T) {
	hermetic(t)
	const refusal = "The document contains an access key secret, which belongs in access-key-secret or QORY_ACCESS_KEY_SECRET and nowhere else."
	path := foragerFile(t, "gateway:\n  server:\n    url: https://qory.example\n    apiary_public_key: [{alg: ed25519, public_key: "+pinKeyStartsQak+"}]\n")
	_, err := config.Load(t.TempDir(), true)
	if want := "Remove the secret from gateway.server.apiary_public_key.\n  " + refusal + "\n  gateway.server.apiary_public_key is in " + path + "."; err == nil || err.Error() != want {
		t.Errorf("forager.yaml: %v, want %q", err, want)
	}
	foragerFile(t, "gateway:\n  server:\n    url: https://qory.example\n")
	serverVariables(t, config.ServerVariables{ApiaryPublicKey: `[{"alg":"ed25519","public_key":"` + pinKeyStartsQak + `"}]`})
	_, err = config.Load(t.TempDir(), true)
	if want := "Pin your server's keys in QORY_APIARY_PUBLIC_KEY.\n  " + refusal; err == nil || err.Error() != want {
		t.Errorf("QORY_APIARY_PUBLIC_KEY: %v, want %q", err, want)
	}
}

// TestForagerFileRefusesTheWorkspaceSecretVariable is QORY_SERVER_SECRET, which held a
// workspace access key's secret: with a server section it is refused, the variable named
// and its value never quoted, and the message says to connect the machine as a node,
// with qory access-key enrol or a key generated on the node's page in Qory Apiary.
func TestForagerFileRefusesTheWorkspaceSecretVariable(t *testing.T) {
	hermetic(t)
	foragerFile(t, "gateway:\n  server:\n    url: https://qory.example\n")
	serverVariables(t, config.ServerVariables{WorkspaceSecret: "sixteen-characters-at-least"})
	_, err := config.Load(t.TempDir(), true)
	want := "Unset QORY_SERVER_SECRET.\n  QORY_SERVER_SECRET contains a workspace access key's secret, which servers no longer accept.\n  Then connect this machine as a node: run qory access-key enrol <server> <code>, or generate a key on the node's page in Qory Apiary and set the QORY_ variables it shows.\n  See https://github.com/qoryai/qory/blob/main/docs/run-server.md#the-access-key-and-the-instance."
	if err == nil || err.Error() != want {
		t.Errorf("QORY_SERVER_SECRET: %v, want %q", err, want)
	}
}

// TestForagerFileRefusesAMistake is every refusal, each naming the file and the key.
func TestForagerFileRefusesAMistake(t *testing.T) {
	hermetic(t)
	for _, c := range []struct{ body, want string }{
		{"gateway: {egres: {mode: observe}}\n", `Key "egres" is not one forager.yaml reads`},
		{"egress: {mode: observe}\n", `Key "egress" is not one forager.yaml reads`},
		{"server: {url: \"https://qory.example\"}\n", `Key "server" is not one forager.yaml reads`},
		{"credentials: {}\n", `Key "credentials" is not one forager.yaml reads`},
		{"integrations: {}\n", `Key "integrations" is not one forager.yaml reads`},
		{"instance: {name: build-01}\n", `Key "instance" is not one forager.yaml reads`},
		{"run: {timeout: 1h}\n", `Key "run" is not one forager.yaml reads`},
		{"gateway: {wall: {adapter: docker}}\n", `Key "wall" is not one forager.yaml reads`},
		{"session: {egress: {mode: observe}}\n", `Key "egress" is not one forager.yaml reads`},
		{"gateway: [egress]\n", "Set gateway to a mapping."},
		{"gateway: {egress: {allow: [a.example]}}\n", "gateway.egress.mode is required"},
		{"gateway: {egress: {mode: log}}\n", "Set gateway.egress.mode to observe or enforce."},
		{"gateway: {egress: {mode: enforce, allow: [\"api.example.com:443\"]}}\n", "Set gateway.egress.allow[0] to a lower-case host name or a *. suffix."},
		{"gateway: {egress: {mode: observe, deny: [\"tracker.example:443\"]}}\n", "Set gateway.egress.deny[0] to a lower-case host name or a *. suffix."},
		{"gateway: {server: {access_key_id: ak_f1xt0re000000000}}\n", "gateway.server.url is required"},
		{"gateway: {server: {url: \"ftp://x\"}}\n", "gateway.server.url for ftp://x is not https or http."},
		{"gateway: {server: {url: \"http://qory.example\"}}\n", "gateway.server.url for http://qory.example is http to a host that is not this machine."},
		{"gateway: {server: {url: \"https://qory.example/v1/events\"}}\n", "gateway.server.url for https://qory.example has a path."},
		{"gateway: {server: {url: \"https://qory.example/\"}}\n", "gateway.server.url for https://qory.example has a path."},
		{"gateway: {server: {url: \"https://qory.example/?qak_AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyA\"}}\n", "Remove the secret from gateway.server.url."},
		{"gateway: {server: {url: \"https://qory.example\", access_key_id: AK_F1XT0RE000000000}}\n", "Set gateway.server.access_key_id to ak_ and 16 lower-case Crockford base32 characters."},
		{"gateway: {server: {url: \"https://qory.example\", access_key_id: ak_f1xt0re0000000}}\n", "Set gateway.server.access_key_id to ak_ and 16 lower-case Crockford base32 characters."},
		{"gateway: {server: {url: \"https://qory.example\", access_key: ak_f1xt0re000000000}}\n", "Remove gateway.server.access_key and gateway.server.secret from forager.yaml.\n  gateway.server.access_key is a workspace access key, which servers no longer accept.\n  Then connect this machine as a node: run qory access-key enrol <server> <code>, or generate a key on the node's page in Qory Apiary and set the QORY_ variables it shows.\n  See https://github.com/qoryai/qory/blob/main/docs/run-server.md#the-access-key-and-the-instance."},
		{"gateway: {server: {url: \"https://qory.example\", secret: qak_AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyA}}\n", "Remove gateway.server.access_key and gateway.server.secret from forager.yaml.\n  gateway.server.secret is a workspace access key's secret, which servers no longer accept.\n  Then connect this machine as a node: run qory access-key enrol <server> <code>, or generate a key on the node's page in Qory Apiary and set the QORY_ variables it shows.\n  See https://github.com/qoryai/qory/blob/main/docs/run-server.md#the-access-key-and-the-instance."},
		{"gateway: {server: {url: \"https://qory.example\", apiary_public_key: [{alg: ed25519}]}}\n", "Add alg and public_key to gateway.server.apiary_public_key[0]."},
		{"gateway: {server: {url: \"https://qory.example\", apiary_public_key: [{alg: ed25519, public_key: abc}]}}\n", "Set gateway.server.apiary_public_key[0].public_key to 32 bytes in base64url without padding."},
		{"gateway: {server: {url: \"https://qory.example\", apiary_public_key: [{alg: rsa, public_key: rcFAEfgtHFbZVqpPnXPYhYNhpgYEhSXg0Ixjjcdd2Mc}]}}\n", "Set gateway.server.apiary_public_key[0].alg to ed25519."},
		{"gateway: {server: {url: \"https://qory.example\", apiary_public_key: [{alg: ed25519, public_key: rcFAEfgtHFbZVqpPnXPYhYNhpgYEhSXg0Ixjjcdd2Mc}]}}\n", "Pin your server's keys in gateway.server.apiary_public_key.\n  It lists the Forager contract's published fixture key, whose secret anyone can read"},
		{"gateway: {server: {url: \"https://qory.example\", apiary_public_key: [{alg: ed25519, public_key: rcFAEfgtHFbZVqpPnXPYhYNhpgYEhSXg0Ixjjcdd2Mc, kid: x}]}}\n", `Key "kid" is not one`},
		{"gateway: {server: {url: \"https://qory.example\", apiary_public_key: []}}\n", "Pin your server's keys in gateway.server.apiary_public_key."},
		{"gateway: {server: {url: \"https://qory.example\", events: [\"*\"]}}\n", `Key "events" is not one`},
		{"session: {instance: {name: \"-build\"}}\n", "Set session.instance.name to 1 to 64 of A-Z, a-z, 0-9, dot, underscore, and dash."},
		{"session: {instance: {name: build-01, id: i_x}}\n", `Key "id" is not one`},
		{"webhook: {url: \"https://example.com/e\", secret: sixteen-characters-at-least}\n", "Replace webhook with gateway.server.\n  qory 0.10.0 replaced the webhook section with gateway.server. The docs of forager.yaml describe it."},
		{"wall: {image: i}\n", "Set wall.adapter to docker."},
		{"wall: {adapter: bubblewrap}\n", "Set wall.adapter to docker."},
		{"wall: {adapter: docker, helper: qory-linux}\n", "Set wall.helper to an absolute path."},
		{"wall: {adapter: docker, env: [\"KEY=value\"]}\n", "Set wall.env[0] to a variable's name."},
		{"wall: {adapter: docker, network: host}\n", `Key "network" is not one`},
		{"wall: {adapter: docker, mounts: [srv]}\n", "Set wall.mounts[0] to an absolute path, with :ro after it for a read-only one."},
		{"wall: {adapter: docker, pids_limit: 0}\n", "Set wall.pids_limit to 1 or more."},
		{"wall: {adapter: docker, env: [QORY_ACCESS_KEY_SECRET]}\n", "Remove wall.env[0].\n  It is a variable that is Forager's and never the agent's."},
		{"wall: {adapter: docker, env: [QORY_ACCESS_KEY_ID]}\n", "Remove wall.env[0]."},
		{"wall: {adapter: docker, env: [QORY_APIARY_PUBLIC_KEY]}\n", "Remove wall.env[0]."},
		{"wall: {adapter: docker, env: [QORY_SERVER_SECRET]}\n", "Remove wall.env[0].\n  It is a variable that is Forager's and never the agent's."},
		{"wall: {adapter: docker, env: [QORY_RUN_KEY]}\n", "Remove wall.env[0].\n  It is a variable that is Forager's and never the agent's."},
		{"gateway: {credentials: {product: {adapter: [git-host]}}}\n", "Set gateway.credentials.product.adapter to a program's absolute path, then its arguments."},
		{"gateway: {credentials: {product: {command: [/x]}}}\n", `gateway.credentials.product: key "command" is not one`},
		{"gateway: {credentials: [product]}\n", "Set gateway.credentials to a mapping from a name to a credential."},
		{"gateway: {tools: [files]}\n", "Set gateway.tools to a mapping from a name to a tool."},
		{"gateway: {tools: {files: {command: [/opt/tools/files], adapter: [/x]}}}\n", `gateway.tools.files: key "adapter" is not one`},
		{"gateway: {tools: {files: {command: [files-tool], serves: [files.tools.internal]}}}\n", "Set gateway.tools.files.command to a program's absolute path, then its arguments."},
		{"gateway: {tools: {files: {command: [], serves: [files.tools.internal]}}}\n", "Set gateway.tools.files.command to a program's absolute path, then its arguments."},
		{"gateway: {tools: {files: {serves: [files.tools.internal]}}}\n", "Set gateway.tools.files.command to a program's absolute path, then its arguments."},
		{"session: {run: {timeout: soon}}\n", "Set session.run.timeout to a duration above zero, such as 5h30m or 30s."},
		{"session: {run: {stop_grace: 0s}}\n", "Set session.run.stop_grace to a duration above zero, such as 5h30m or 30s."},
		{"session: {run: {stop_signal: SIGKILL}}\n", "Set session.run.stop_signal to SIGTERM, SIGINT, SIGHUP, SIGQUIT, SIGUSR1, or SIGUSR2."},
		{"apiVersion: qory.dev/v9\n", "Set apiVersion to qory.dev/v1alpha1."},
	} {
		path := foragerFile(t, c.body)
		_, err := config.Load(t.TempDir(), true)
		if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), path) {
			t.Errorf("%q: error %v, want one naming the file and %q", c.body, err, c.want)
		}
	}
}

// TestForagerFileStopsOnGatewaySelects is a gateway.selects, which forager.yaml no
// longer has, in each form it may be written: the load stops with the fix first, and
// the error contains none of its values. A file with it fails forager.schema.json too.
func TestForagerFileStopsOnGatewaySelects(t *testing.T) {
	hermetic(t)
	schema, err := jsonschema.NewCompiler().Compile(filepath.Join("..", "..", "contracts", "harness", "v1", "forager.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		"gateway:\n  selects:\n    credentials:\n      - {name: secret-name-value, argument_label: secret-label-value, forge: github.com}\n",
		"gateway:\n  selects: {}\n",
		"gateway:\n  selects:\n",
		"gateway:\n  selects: [secret-list-value]\n",
	} {
		path := foragerFile(t, body)
		_, err := config.LoadForager()
		if want := "Remove gateway.selects.\n  A run's policy selects its credentials.\n  gateway.selects is in " + path + "."; err == nil || err.Error() != want {
			t.Errorf("%q: error %v, want %q", body, err, want)
		}
		var doc any
		if err := yaml.Unmarshal([]byte(body), &doc); err != nil {
			t.Fatal(err)
		}
		if schema.Validate(doc) == nil {
			t.Errorf("%q: the schema takes gateway.selects", body)
		}
	}
}

// TestTheForagerSchemaTakesTheServerSection holds forager.schema.json to what the reader
// takes of gateway.server and session.instance: url, access_key_id and the pin, each of the last two
// optional since the environment may hold it, and session.instance.name; the workspace access
// key's keys and a server with no url fail it.
func TestTheForagerSchemaTakesTheServerSection(t *testing.T) {
	schema, err := jsonschema.NewCompiler().Compile(filepath.Join("..", "..", "contracts", "harness", "v1", "forager.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	_, pin := serverKey(t)
	for _, c := range []struct {
		body  string
		valid bool
	}{
		{"gateway: {server: {url: \"https://qory.example\"}}\n", true},
		{"gateway: {server: {url: \"https://qory.example\", access_key_id: ak_0123456789abcdef, apiary_public_key: " + pin + "}}\n", true},
		{"session: {instance: {name: build-01}}\n", true},
		{"gateway: {server: {access_key_id: ak_0123456789abcdef}}\n", false},
		{"gateway: {server: {url: \"https://qory.example\", access_key_id: AK_0123456789ABCDEF}}\n", false},
		{"gateway: {server: {url: \"https://qory.example\", apiary_public_key: []}}\n", false},
		{"gateway: {server: {url: \"https://qory.example\", apiary_public_key: [{alg: rsa, public_key: abc}]}}\n", false},
		{"gateway: {server: {url: \"https://qory.example\", access_key: ak_0123456789abcdef}}\n", false},
		{"gateway: {server: {url: \"https://qory.example\", secret: sixteen-characters-at-least}}\n", false},
		{"session: {instance: {name: \"-build\"}}\n", false},
		{"session: {instance: {id: i_x}}\n", false},
		{"server: {url: \"https://qory.example\"}\n", false},
		{"instance: {name: build-01}\n", false},
		{"gateway: {instance: {name: build-01}}\n", false},
		{"session: {server: {url: \"https://qory.example\"}}\n", false},
	} {
		var doc any
		if err := yaml.Unmarshal([]byte("apiVersion: qory.dev/v1alpha1\n"+c.body), &doc); err != nil {
			t.Fatal(err)
		}
		if err := schema.Validate(doc); (err == nil) != c.valid {
			t.Errorf("%q: %v, want valid %v", c.body, err, c.valid)
		}
	}
}

// TestForagerFileReadsTheTools reads gateway.tools in the file's order, each tool's
// command, argument, hosts and placeholders, and lists each tool by its program and the
// hosts it serves.
func TestForagerFileReadsTheTools(t *testing.T) {
	hermetic(t)
	path := foragerFile(t, "gateway:\n  tools:\n    files:\n      command: [/opt/tools/files, --prefix, \"${argument}\"]\n      argument: \"[a-z0-9-]+/[a-z0-9-]+\"\n      serves: [files.tools.internal, media.tools.internal]\n      placeholders: [FILES_TOKEN]\n    search:\n      command: [/opt/tools/search]\n      serves: [search.tools.internal]\n")
	c, err := config.Load(t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	tools := c.Forager.Tools
	if len(tools) != 2 || tools[0].Name != "files" || strings.Join(tools[0].Command, " ") != "/opt/tools/files --prefix ${argument}" || tools[0].Argument != "[a-z0-9-]+/[a-z0-9-]+" ||
		strings.Join(tools[0].Serves, " ") != "files.tools.internal media.tools.internal" || strings.Join(tools[0].Placeholders, " ") != "FILES_TOKEN" ||
		tools[1].Name != "search" || strings.Join(tools[1].Command, " ") != "/opt/tools/search" || tools[1].Argument != "" || strings.Join(tools[1].Serves, " ") != "search.tools.internal" {
		t.Fatalf("gateway.tools read as %+v", tools)
	}
	rows := map[string]config.Row{}
	for _, row := range c.Rows() {
		rows[row.Key] = row
	}
	for key, want := range map[string]string{
		"gateway.tools.files":  "/opt/tools/files, serves files.tools.internal, media.tools.internal",
		"gateway.tools.search": "/opt/tools/search, serves search.tools.internal",
	} {
		if rows[key].Value != want || rows[key].Origin != path {
			t.Errorf("%s: %+v, want %q from %s", key, rows[key], want, path)
		}
	}
}

// TestTheForagerSchemaTakesTheTools holds forager.schema.json to what Forager takes of a
// tool: a command whose program is an absolute path, at least one host it serves, an
// optional argument and placeholders, and no other key.
func TestTheForagerSchemaTakesTheTools(t *testing.T) {
	schema, err := jsonschema.NewCompiler().Compile(filepath.Join("..", "..", "contracts", "harness", "v1", "forager.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		body  string
		valid bool
	}{
		{"gateway: {tools: {files: {command: [/opt/tools/files], serves: [files.tools.internal]}}}\n", true},
		{"gateway: {tools: {files: {command: [/opt/tools/files, \"${argument}\"], argument: \"[a-z/]+\", serves: [\"*.tools.internal\"], placeholders: [FILES_TOKEN]}}}\n", true},
		{"gateway: {tools: {files: {command: [files-tool], serves: [files.tools.internal]}}}\n", false},
		{"gateway: {tools: {files: {command: [], serves: [files.tools.internal]}}}\n", false},
		{"gateway: {tools: {files: {serves: [files.tools.internal]}}}\n", false},
		{"gateway: {tools: {files: {command: [/opt/tools/files]}}}\n", false},
		{"gateway: {tools: {files: {command: [/opt/tools/files], serves: []}}}\n", false},
		{"gateway: {tools: {files: {command: [/opt/tools/files], serves: [\"files.tools.internal:443\"]}}}\n", false},
		{"gateway: {tools: {files: {command: [/opt/tools/files], serves: [files.tools.internal], placeholders: [\"FILES-TOKEN\"]}}}\n", false},
		{"gateway: {tools: {files: {command: [/opt/tools/files], serves: [files.tools.internal], hosts: [files.tools.internal]}}}\n", false},
		{"gateway: {tools: {Files: {command: [/opt/tools/files], serves: [files.tools.internal]}}}\n", false},
		{"gateway: {tools: [files]}\n", false},
		{"tools: {files: {command: [/opt/tools/files], serves: [files.tools.internal]}}\n", false},
	} {
		var doc any
		if err := yaml.Unmarshal([]byte("apiVersion: qory.dev/v1alpha1\n"+c.body), &doc); err != nil {
			t.Fatal(err)
		}
		if err := schema.Validate(doc); (err == nil) != c.valid {
			t.Errorf("%q: %v, want valid %v", c.body, err, c.valid)
		}
	}
}

// TestTheDocsExampleServerReads is gateway.server of the forager.yaml docs/run-settings.md shows:
// it reads, its access key id is one, and its pin is a key the gateway verifies under
// that is no published fixture's.
func TestTheDocsExampleServerReads(t *testing.T) {
	hermetic(t)
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "run-settings.md"))
	if err != nil {
		t.Fatal(err)
	}
	const start = "```yaml\n# ~/.config/qory/forager.yaml\n"
	doc := string(data)
	i := strings.Index(doc, start)
	if i < 0 {
		t.Fatal("docs/run-settings.md shows no forager.yaml")
	}
	example, _, _ := strings.Cut(doc[i+len(start):], "```")
	// The lines of gateway.server: "  server:" under gateway, and every line below it
	// indented further.
	var section []string
	gateway := false
	for _, line := range strings.SplitAfter(example, "\n") {
		if len(section) > 0 && !strings.HasPrefix(line, "    ") {
			break
		}
		switch {
		case !strings.HasPrefix(line, " "):
			gateway = strings.HasPrefix(line, "gateway:")
		case gateway && (strings.HasPrefix(line, "  server:") || len(section) > 0):
			section = append(section, line)
		}
	}
	if len(section) == 0 {
		t.Fatal("the forager.yaml of docs/run-settings.md has no gateway.server")
	}
	foragerFile(t, "apiVersion: qory.dev/v1alpha1\ngateway:\n"+strings.Join(section, ""))
	c, err := config.Load(t.TempDir(), true)
	if err != nil {
		t.Fatalf("the docs' gateway.server: %v\n%s", err, strings.Join(section, ""))
	}
	s := c.Forager.Server
	if s == nil || accesskey.CheckID(s.AccessKeyID) != nil || len(s.Pin) == 0 || s.Pin.Check() != nil || s.Pin.Fixture() {
		t.Errorf("the docs' gateway.server: %+v", s)
	}
}

// TestTheDocsMachineImageForagerLoads is the forager.yaml that docs/run.md shows for
// images/machine: with a runtime in place of <runtime>, qory reads it, it has what a run
// that builds its target's image needs, and its user is the uid and gid that the
// Dockerfile gives qory.
func TestTheDocsMachineImageForagerLoads(t *testing.T) {
	hermetic(t)
	docs, err := os.ReadFile(filepath.Join("..", "..", "docs", "run.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, section, _ := strings.Cut(string(docs), "\n## The machine image\n")
	_, example, _ := strings.Cut(section, "```yaml\n")
	example, _, ok := strings.Cut(example, "```\n")
	if !ok {
		t.Fatal("The machine image in docs/run.md shows no forager.yaml")
	}
	foragerFile(t, strings.ReplaceAll(example, "<runtime>", "example-runtime"))
	f, err := config.LoadForager()
	if err != nil {
		t.Fatal(err)
	}
	w := f.Wall
	if w == nil || w.Image != "agent-docker" || w.PrebuildImage != "prebuild" || len(w.AllowedPrefixes()) != 1 {
		t.Fatalf("the wall is %+v", w)
	}
	dockerfile, err := os.ReadFile(filepath.Join("..", "..", "images", "machine", "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	uid, gid, _ := strings.Cut(w.User, ":")
	if want := "useradd --uid " + uid + " --gid " + gid + " "; !strings.Contains(string(dockerfile), want) {
		t.Errorf("wall.user is %q, and images/machine/Dockerfile has no %q", w.User, want)
	}
}
