package cmd

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/server"
	"github.com/spf13/cobra"

	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/foragerdir"
)

// The seams of the key commands a test replaces: the key's source, the clock, the
// HTTP client of the enrolment, nil for Forager's own, and what stops an enrolment
// after one of the steps that follow the server's answer, as a crash would.
var (
	generateKey = accesskey.Generate
	keyClock    = time.Now
	enrolClient *http.Client
	afterStep   = func(step string) error { return nil }
)

// newAccessKeyCommand builds the access-key group: enrol a new key with a code.
func newAccessKeyCommand() *cobra.Command {
	c := &cobra.Command{
		Use:   "access-key",
		Short: "Make this machine's access key for its server",
		Long: `Make the access key every run signs its requests to the server with.

The key is an Ed25519 key. Its secret stays on this machine, in access-key-secret beside
` + config.ForagerFileName + ` in ~/.config/qory, and the server keeps only its public key. A key is
never rotated: a new one is enrolled, and the old one revoked.

  enrol   enrol a new key with a code from the server

With --print, enrol writes no key or setting on this machine and prints the key for a
starter's settings instead, such as a CI's.

More: https://github.com/qoryai/qory/blob/main/docs/run.md`,
	}
	c.AddCommand(newAccessKeyEnrol())
	return c
}

// newAccessKeyEnrol builds the enrol verb.
func newAccessKeyEnrol() *cobra.Command {
	var print, replace bool
	var v enrolVia
	c := &cobra.Command{
		Use:   "enrol <server> <code>",
		Short: "Enrol a new access key with a code from the server",
		Long: `Enrol a new access key for this machine with an enrolment code an owner or
administrator in Qory Apiary created. The code is valid for 15 minutes and used once.

qory makes the key, keeps its secret in access-key-secret.new, prints its fingerprint
and sends the server the public key. The server's signed answer gives the key its id:
qory moves the secret to access-key-secret and writes the id into gateway.server of
` + config.ForagerFileName + `, with the server's URL and its public key where gateway.server has
none yet.
The key is active from that answer on: runs can start. qory keeps the answer in
enrolment-answer until the enrolment is finished: should the command stop after the
answer came, the same command finishes it on this machine, at any time, without asking
the server again. A refused enrolment moves aside only access-key-secret.new, never
access-key-secret; a key the server enrolled for something else is deleted instead.

When access-key-secret exists, enrol stops with an error, so it never replaces this
machine's access key unasked: use --replace to move this machine to a new key, or
--print for a key kept elsewhere. The one exception is a retry: run the same command
again within the code's 15 minutes, while access-key-secret still holds the key made
for it, and it retries with that key.

--replace moves this machine to a new key, and the old key stays in use until the new
one is active. qory makes the new key in access-key-secret.new and enrols it, leaving
access-key-secret and ` + config.ForagerFileName + ` as they are, so an enrolment that fails leaves the
old key working. Once the server's signed answer has come, the new secret takes the old
one's place, ` + config.ForagerFileName + ` names the new key, and the old secret is removed. The old
key still works on Qory Apiary until an owner or administrator revokes it on the node's
page, unless it is revoked already. Before the server's answer, the same command within
the code's 15 minutes retries; after it, the same command finishes the replacement on
this machine, at any time. On a machine without a key, --replace enrols as the command
does without it.

The key's name is session.instance.name of ` + config.ForagerFileName + `, else this machine's host name.

--print writes no key or setting and prints QORY_ACCESS_KEY_ID, QORY_ACCESS_KEY_SECRET
and QORY_APIARY_PUBLIC_KEY for a starter's settings, such as a CI's. Only the secret belongs
in its secret store. The key is for another machine, so the server and the pin of ` + config.ForagerFileName + ` do not
apply; the code is checked against QORY_APIARY_PUBLIC_KEY when it is set.

--verbose adds nothing here.

More: https://github.com/qoryai/qory/blob/main/docs/run.md`,
		Example: `  qory access-key enrol https://apiary.example qecn_F1XT-0RE0-0000-0000-0000-0000-00.uoES-kuj1vk0sq0qoGlmAg
  qory access-key enrol --replace https://apiary.example "$code"   # move this machine to a new key
  qory access-key enrol --print https://apiary.example "$code"   # for a starter's settings`,
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 2 {
				return input(fmt.Errorf("qory access-key enrol takes the server and the code"))
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if replace && print {
				return input(errors.New("--replace and --print do not go together: --print keeps nothing on this machine, so it replaces nothing"))
			}
			return enrol(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr(), args[0], args[1], print, replace, v)
		},
	}
	c.Flags().BoolVar(&print, "print", false, "write no key or setting; print the key's three settings for a starter")
	c.Flags().BoolVar(&replace, "replace", false, "move this machine to a new key; the old key stays in use until the new one is active")
	c.Flags().StringVar(&v.url, "via", "", "enrol through this gateway, and write it to gateway.server.via.url")
	c.Flags().StringVar(&v.caFile, "via-ca-file", "", "a PEM file of the authorities the gateway's certificate chains to, in place of the system's roots; written to gateway.server.via.ca_file")
	c.Flags().StringVar(&v.pin, "via-certificate-sha256", "", "the SHA-256 of the gateway certificate's public key, in standard base64; written to gateway.server.via.certificate_sha256")
	return c
}

// enrolVia is the gateway an enrolment goes through, as enrol's flags give it: its URL,
// the CA file its certificate chains to and the pin of its public key, each empty when
// not given.
type enrolVia struct {
	url, caFile, pin string
}

// check refuses the flags of a gateway Forager cannot enrol through, before a key is
// made: --via-ca-file or --via-certificate-sha256 without --via, a URL that is not a
// gateway's, a CA file that is not there or holds no PEM certificate, and a pin not in its
// form. The CA file's path is made absolute, since forager.yaml's paths are relative to
// its own directory. Each refusal is input, and none quotes the URL; a refusal prints the
// CA file's path as [exports.Value] prints it.
func (v *enrolVia) check() error {
	if v.url == "" {
		for _, f := range []struct{ name, value string }{{"--via-ca-file", v.caFile}, {"--via-certificate-sha256", v.pin}} {
			if f.value != "" {
				return input(fmt.Errorf("%s needs --via, the gateway it is the trust of", f.name))
			}
		}
		return nil
	}
	if err := config.CheckViaURL("--via", v.url); err != nil {
		return input(err)
	}
	if v.caFile != "" {
		abs, err := filepath.Abs(v.caFile)
		if err != nil {
			return input(fmt.Errorf("--via-ca-file %s: %w", exports.Value(v.caFile, false), err))
		}
		v.caFile = abs
		b, err := os.ReadFile(abs)
		if err != nil {
			var pe *fs.PathError
			if errors.As(err, &pe) {
				err = pe.Err
			}
			return input(fmt.Errorf("--via-ca-file %s: %w", exports.Value(abs, false), err))
		}
		if !x509.NewCertPool().AppendCertsFromPEM(b) {
			return input(fmt.Errorf("--via-ca-file %s holds no PEM certificate", exports.Value(abs, false)))
		}
	}
	if v.pin != "" && !config.CertificatePin(v.pin) {
		return input(errors.New("--via-certificate-sha256 is not the SHA-256 of a public key in standard base64 with padding, 44 characters ending in ="))
	}
	if err := (server.Via{URL: v.url, CAFile: v.caFile, CertificateSHA256: v.pin}).Check(); err != nil {
		return input(fmt.Errorf("--via: %w", err))
	}
	return nil
}

// forager is the gateway as forager.yaml writes it; nil without --via.
func (v enrolVia) forager() *config.ForagerVia {
	if v.url == "" {
		return nil
	}
	return &config.ForagerVia{URL: v.url, CAFile: v.caFile, CertificateSHA256: v.pin}
}

// throughVia is the gateway an enrolment goes through, as Forager sends through it: the
// one --via names, else, for a key kept on this machine, gateway.server.via of r, its CA
// file resolved under forager.yaml's directory; nil for none, the server reached
// directly.
func throughVia(v enrolVia, r *config.Forager, print bool) *server.Via {
	if v.url != "" {
		return &server.Via{URL: v.url, CAFile: v.caFile, CertificateSHA256: v.pin}
	}
	if print {
		return nil
	}
	return foragerVia(r)
}

// keyEnv returns one of the access key's variables, QORY_ACCESS_KEY_ID,
// QORY_ACCESS_KEY_SECRET or QORY_APIARY_PUBLIC_KEY, as qory took it when it started:
// the one place the key commands read them.
func keyEnv(name string) string {
	v := config.TakenServerVariables()
	switch name {
	case accesskey.EnvID:
		return v.AccessKeyID
	case accesskey.EnvSecret:
		return v.AccessKeySecret
	case accesskey.EnvPin:
		return v.ApiaryPublicKey
	}
	return ""
}

// userAgent is the User-Agent of every request to the server, the enrolment's included.
func userAgent() string { return accesskey.UserAgent(build().title()) }

// makeKey generates a new access key, refusing one of the contract's published fixture
// keys.
func makeKey() (*accesskey.Key, error) {
	k, err := generateKey()
	if err != nil {
		return nil, err
	}
	if k.PublicKey().Fixture() {
		return nil, errors.New("the new key is one of the Forager contract's published fixture keys, whose secret anyone can read; no key was kept")
	}
	return k, nil
}

// refuseKeyEnv refuses an enrolment that keeps its key on this machine while the
// environment sets the access key's id, its secret or the pin: the id and the pin in
// forager.yaml too would stop every run on a value set in both, and a secret in the
// environment would win over the one the command keeps.
func refuseKeyEnv() error {
	var set []string
	for _, name := range []string{accesskey.EnvID, accesskey.EnvSecret, accesskey.EnvPin} {
		if keyEnv(name) != "" {
			set = append(set, name)
		}
	}
	if len(set) == 0 {
		return nil
	}
	names, is, they, them := set[0], "is", "it", "it"
	if len(set) > 1 {
		names = strings.Join(set[:len(set)-1], ", ") + " and " + set[len(set)-1]
		is, they, them = "are", "they", "them"
	}
	return input(fmt.Errorf("%s %s set, and qory access-key enrol keeps the key in this machine's files, which %s would contradict: unset %s, or use --print", names, is, they, them))
}

// checkOrigin refuses a server the enrolment cannot reach, before a key is made: Forager's
// enrolment posts over https, or over http to localhost, 127.0.0.1 or [::1] alone.
func checkOrigin(server string) error {
	u, err := url.Parse(server)
	if err != nil {
		return err
	}
	if h := u.Hostname(); u.Scheme == "http" && h != "localhost" && h != "127.0.0.1" && h != "::1" {
		return fmt.Errorf("the server %s is http to a host other than localhost, 127.0.0.1 or [::1], which enrolment does not reach; use https", server)
	}
	return nil
}

// keyLock takes the key lock exclusively and refuses while a run without a wall is
// live. A directory that cannot be written is no key for a command that writes, and
// for --print no lock: no run can hold a lock file there either.
func keyLock(dir foragerdir.Dir, print bool) (*foragerdir.Lock, error) {
	lock, err := dir.LockKey(true)
	if errors.Is(err, foragerdir.ErrReadOnly) {
		if print {
			return nil, nil
		}
		return nil, fmt.Errorf("%s cannot be written, so no key can be kept there; use --print for a key kept elsewhere", dir)
	}
	if err != nil {
		return nil, fmt.Errorf("the key lock: %w", err)
	}
	unwalled, err := dir.Sweep()
	if err != nil {
		lock.Release()
		return nil, fmt.Errorf("the run locks: %w", err)
	}
	if len(unwalled) > 0 {
		lock.Release()
		return nil, input(fmt.Errorf("a run without a wall is running on this machine (%s): it must end before a key is made", strings.Join(unwalled, ", ")))
	}
	return lock, nil
}

// prepareDir makes the directory of forager.yaml mode 0700, saying so when it changes
// it, and writes the stored-secrets marker: a marker that cannot be written is no key.
func prepareDir(dir foragerdir.Dir, out io.Writer) error {
	changed, err := dir.Ensure()
	if err != nil {
		return err
	}
	if changed {
		fmt.Fprintf(out, "%s is now mode 0700: it holds the access key's secret\n", dir)
	}
	return nil
}

// effectivePin is the pin a code is checked against, nil when there is none: the
// pin of forager.yaml, else QORY_APIARY_PUBLIC_KEY. With --print the key is for another
// machine, so forager.yaml's is not, and the variable's alone is. A pin that lists a
// published fixture key is refused.
func effectivePin(r *config.Forager, print bool) (accesskey.Pin, error) {
	if !print && r != nil && r.Server != nil && len(r.Server.Pin) > 0 {
		return r.Server.Pin, nil
	}
	v := keyEnv(accesskey.EnvPin)
	if v == "" {
		return nil, nil
	}
	p, err := accesskey.ParsePin([]byte(v))
	if err == nil && p.Fixture() {
		err = errors.New("it lists the Forager contract's published fixture key, whose secret anyone can read; pin your server's key")
	}
	if err != nil {
		return nil, input(fmt.Errorf("%s: %w", accesskey.EnvPin, err))
	}
	return p, nil
}

// enrol is qory access-key enrol: it makes a key, or for a retry of the same code takes
// the one made for it, posts the enrolment and acts on the signed answer. Any other
// secret already here stops it, unless replace is set: then the new key is made in
// access-key-secret.new, and takes the place of the secret here only once the server's
// signed answer has come, see [replaceKey].
func enrol(ctx context.Context, out, errOut io.Writer, rawServer, rawCode string, print, replace bool, flagVia enrolVia) error {
	server := strings.TrimSuffix(rawServer, "/")
	if err := config.CheckServerURL(server); err != nil {
		return input(err)
	}
	if err := checkOrigin(server); err != nil {
		return input(err)
	}
	code, err := accesskey.NormaliseCode(rawCode)
	if err != nil {
		return input(err)
	}
	// The code's prefix shows the kind of key it enrols. At an integration's code, a
	// diagnostics code or a member code, enrol stops with an input error before it makes a
	// key, writes a file or sends a request: the server would enrol the key for the
	// integration, as a diagnostics key or as a member key, active until revoked.
	kind, err := accesskey.CodeKind(code)
	if err != nil {
		return input(err)
	}
	if kind == "adapter" {
		return input(errors.New("this code is for an integration: use a code made for this machine or its pool"))
	}
	if kind == kindDiagnostics {
		return input(errors.New("Run `qory apiary enrol <server> <code>` with this code: it is a diagnostics enrolment code (qecd_), for a diagnostics key, which qory apiary enrol makes and stores apart from this machine's access key."))
	}
	if kind == kindMember {
		return input(errors.New("This is a member code: run `qory apiary enrol <server> <code>`."))
	}
	if err := flagVia.check(); err != nil {
		return err
	}
	if !print {
		if err := refuseKeyEnv(); err != nil {
			return err
		}
	}
	// With --print the key is for another machine: its server section does not apply,
	// so neither stops the command, and session.instance.name alone is read.
	load := config.LoadForager
	if print {
		load = config.LoadForagerInstance
	}
	r, err := load()
	if err != nil {
		return input(err)
	}
	if err := maskAddedShapes(r); err != nil {
		return err
	}
	if !print && r != nil && r.Server != nil && r.Server.URL != server {
		return input(fmt.Errorf("%s names the server %s, and this command %s: enrol with the server %s names, or change its gateway.server.url first", r.File, r.Server.URL, server, config.ForagerFileName))
	}
	pin, err := effectivePin(r, print)
	if err != nil {
		return err
	}
	// The gateway the enrolment goes through: --via, else forager.yaml's.
	via := throughVia(flagVia, r, print)
	if via != nil && flagVia.url == "" {
		if err := checkVia(r); err != nil {
			return err
		}
	}
	written := flagVia.forager()
	if err := pin.CheckCode(code); err != nil {
		return input(err)
	}
	name := r.InstanceNameOrDefault()
	if name == "" {
		return input(fmt.Errorf("this machine's host name does not fit an access key's name: set session.instance.name in %s", config.ForagerFileName))
	}
	if err := accesskey.CheckName(name); err != nil {
		return input(fmt.Errorf("session.instance.name: %w", err))
	}
	dir, err := machineDir()
	if err != nil {
		return err
	}
	if dir == "" {
		return fmt.Errorf("no configuration directory: set HOME or XDG_CONFIG_HOME")
	}
	// info is where the lines for a person go, stderr, so stdout carries the printed
	// settings alone.
	info := errOut
	if !print {
		if err := prepareDir(dir, info); err != nil {
			return err
		}
	}
	lock, err := keyLock(dir, print)
	if err != nil {
		return err
	}
	defer lock.Release()
	now := keyClock()
	// An enrolment the server has answered already is finished on this machine: the
	// server refuses a code it used and a key it enrolled, so nothing posts it again. A
	// kept answer for a kind this machine does not take finishes nothing, see [refuseKind].
	if !print {
		k, ans, err := answerKept(dir, server, code)
		var kindErr *accesskey.KindError
		if errors.As(err, &kindErr) {
			return refuseKind(dir, k, false, true, kindErr.Kind, kindErr.AccessKeyID)
		}
		if err != nil {
			return err
		}
		if k != nil {
			if !takesKind(ans) {
				return refuseKind(dir, k, false, true, ans.NodeKind, ans.AccessKeyID)
			}
			if err := dir.WriteMarker(); err != nil {
				return err
			}
			fmt.Fprintf(info, "access key fingerprint %s\n", k.Fingerprint())
			printEnrolled(info, ans)
			return finishEnrolment(dir, info, r, server, pin, written, k, ans)
		}
	}
	// retry is the same code again within its 15 minutes while access-key-secret holds
	// the key made for it, as a swap that stopped and lost its kept answer leaves it:
	// the retry takes that key, and a refusal leaves it where it is. Any other secret
	// here is this machine's access key, which enrol replaces only with replace set.
	var key *accesskey.Key
	var retry bool
	if !print {
		if dir.HasSecret() {
			held, err := dir.ReadSecret()
			switch {
			case err == nil && dir.Pending(code, held.PublicKey(), now):
				key, retry = held, true
			case !replace:
				return input(fmt.Errorf("%s already holds this machine's access key secret: to move this machine to a new key, run qory access-key enrol --replace %s <code>; for a key kept elsewhere, use --print", dir.Path(foragerdir.SecretFile), server))
			}
		}
		if err := dir.WriteMarker(); err != nil {
			return fmt.Errorf("%w; no key was made", err)
		}
	}
	switch {
	case print:
		if key, err = makeKey(); err != nil {
			return err
		}
	case retry:
		fmt.Fprintln(info, "this code was tried within the last 15 minutes: retrying with the key made for it")
	default:
		// Every new key waits in access-key-secret.new until the server's signed answer,
		// with or without --replace, so a refusal never touches access-key-secret. The
		// same code again within its 15 minutes retries with the new key made for it.
		// Any other new key here is one an earlier enrolment made for another code, or
		// longer ago, and did not put in place: it is moved aside, as a key a refused
		// enrolment made is.
		if staged, err := dir.ReadNewSecret(); err == nil && dir.Pending(code, staged.PublicKey(), now) {
			key = staged
			fmt.Fprintln(info, "this code was tried within the last 15 minutes: retrying with the key made for it")
			break
		}
		if dir.HasNewSecret() {
			// A key the server answered for another code may be active: it stays.
			if staged, err := dir.ReadNewSecret(); err == nil && answeredFor(dir, staged.PublicKey()) {
				return fmt.Errorf("%s holds the new key of an enrolment the server returned for another code: run that command again to finish it", dir.Path(foragerdir.NewSecretFile))
			}
			moved, err := dir.MoveNewAside(now)
			if err != nil {
				return fmt.Errorf("%w; no key was made", err)
			}
			fmt.Fprintf(info, "moved the new key of an earlier enrolment, made for another code or more than 15 minutes ago, aside to %s\n", moved)
		}
		if key, err = makeKey(); err != nil {
			return err
		}
		if err := dir.WriteNewSecret(key); err != nil {
			return err
		}
		if err := dir.WritePending(code, key.PublicKey(), now); err != nil {
			return err
		}
	}
	fingerprint := key.Fingerprint()
	fmt.Fprintf(info, "access key fingerprint %s\n", fingerprint)
	req, err := accesskey.NewEnrolmentRequest(key, code, name, now)
	if err != nil {
		return input(err)
	}
	client, recorder, err := recordingClient(via)
	if err != nil {
		return input(err)
	}
	var ans *accesskey.EnrolmentAnswer
	if via != nil {
		ans, err = req.PostVia(ctx, client, server, via.URL, userAgent())
	} else {
		ans, err = req.Post(ctx, client, server, userAgent())
	}
	// A verified 201 for another kind than the code's is a [accesskey.KindError]: the
	// server enrolled the key, so it is refused as [refuseKind] refuses, never retried.
	var kindErr *accesskey.KindError
	if errors.As(err, &kindErr) {
		return refuseKind(dir, key, print, false, kindErr.Kind, kindErr.AccessKeyID)
	}
	if err != nil {
		return enrolFailed(dir, err, key, print, now)
	}
	if !takesKind(ans) {
		return refuseKind(dir, key, print, false, ans.NodeKind, ans.AccessKeyID)
	}
	if ans.Pin.Fixture() {
		return refuseFixturePin(dir, key, print, now)
	}
	printEnrolled(info, ans)
	if print {
		pinJSON, err := json.Marshal(ans.Pin)
		if err != nil {
			return err
		}
		fmt.Fprintf(info, "Only %s belongs in the starter's secret store; %s and %s are plain settings. No key or setting was written on this machine.\n", accesskey.EnvSecret, accesskey.EnvID, accesskey.EnvPin)
		fmt.Fprintf(out, "%s=%s\n%s=%s\n%s=%s\n", accesskey.EnvID, ans.AccessKeyID, accesskey.EnvSecret, key.Secret(), accesskey.EnvPin, pinJSON)
		return nil
	}
	// The answer is kept before anything here changes, so the same command finishes
	// the enrolment from it after a stop. An answer that cannot be kept stops nothing:
	// the steps that follow then run without it.
	if record, err := recorder.record(server, req); err == nil && keepAnswer(dir, record) == nil {
		if err := afterStep("answer"); err != nil {
			return err
		}
	}
	return finishEnrolment(dir, info, r, server, pin, written, key, ans)
}

// printEnrolled prints what the server's verified 201 says.
func printEnrolled(info io.Writer, ans *accesskey.EnrolmentAnswer) {
	kind, active := "node", "runs can start"
	switch ans.NodeKind {
	case "pool":
		kind = "node pool"
	case "gateway":
		kind, active = "gateway", "the gateway can serve runs"
	}
	fmt.Fprintf(info, "enrolled as %s in the %s %s\n", ans.AccessKeyID, kind, ans.NodeID)
	fmt.Fprintf(info, "stored secrets: %s\n", yesNo(ans.StoredSecrets))
	fmt.Fprintf(info, "the key is active: %s\n", active)
}

// finishEnrolment is what follows the server's verified 201 for key on this machine,
// the first time or from the answer enrolment-answer keeps: the new key, still in
// access-key-secret.new, takes the place of access-key-secret, see [placeKey]; then
// forager.yaml is written, with via, the gateway --via named, when not nil;
// access-key-secret.replaced, the pending enrolment and the kept answer are removed, in
// that order.
func finishEnrolment(dir foragerdir.Dir, info io.Writer, r *config.Forager, server string, pin accesskey.Pin, via *config.ForagerVia, key *accesskey.Key, ans *accesskey.EnrolmentAnswer) error {
	e := config.Enrolment{URL: server, AccessKeyID: ans.AccessKeyID, Via: via}
	if len(pin) == 0 {
		e.Pin = ans.Pin
	}
	path := filepath.Join(string(dir), config.ForagerFileName)
	if dir.SameNewSecret(key) {
		if err := placeKey(dir); err != nil {
			return err
		}
	}
	if err := config.WriteEnrolment(path, e); err != nil {
		return fmt.Errorf("the key is enrolled, and %s could not be written: %w; run the same command again", path, err)
	}
	if err := afterStep("forager"); err != nil {
		return err
	}
	// The secret a replacement put aside: what the old key is named by, then removed.
	var old string
	if dir.HasReplaced() {
		old = oldKeyName(dir, r, ans.AccessKeyID)
		if err := dir.RemoveReplaced(); err != nil {
			return fmt.Errorf("the new key is in place, and %w; run the same command again", err)
		}
		if err := afterStep("unlinked"); err != nil {
			return err
		}
	}
	if err := dir.RemovePending(); err != nil {
		return err
	}
	if err := afterStep("pending"); err != nil {
		return err
	}
	if err := dir.RemoveAnswer(); err != nil {
		return err
	}
	fmt.Fprintf(info, "wrote %s to %s\n", joinAnd(enrolmentWritten(r, e)), path)
	if old != "" {
		fmt.Fprintf(info, "revoke the old key %s on the node's page, unless it is revoked already: until then it still works on Qory Apiary\n", old)
	}
	return nil
}

// enrolmentWritten names the keys of forager.yaml an enrolment e writes, in the order
// they are written, where r is forager.yaml as it was read: gateway.server.url when the
// file had no server section, gateway.server.access_key_id, gateway.server.apiary_public_key
// when e carries the pin, and each key of gateway.server.via e sets.
func enrolmentWritten(r *config.Forager, e config.Enrolment) []string {
	var written []string
	if r == nil || r.Server == nil {
		written = append(written, "gateway.server.url")
	}
	written = append(written, "gateway.server.access_key_id")
	if e.Pin != nil {
		written = append(written, "gateway.server.apiary_public_key")
	}
	if e.Via != nil {
		written = append(written, "gateway.server.via.url")
		if e.Via.CAFile != "" {
			written = append(written, "gateway.server.via.ca_file")
		}
		if e.Via.CertificateSHA256 != "" {
			written = append(written, "gateway.server.via.certificate_sha256")
		}
	}
	return written
}

// joinAnd joins names as a sentence lists them: commas, and "and" before the last.
func joinAnd(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// placeKey puts the new key in access-key-secret.new in place of access-key-secret,
// once the server's signed answer has made it active and enrolment-answer keeps that
// answer; the caller then writes forager.yaml and removes access-key-secret.replaced,
// the pending enrolment and the kept answer. Every step is one rename, link or unlink,
// and the directory is synced after each, so a crash between two leaves one of these
// states, each of which the same command finishes from the kept answer, at any time and
// without asking the server, which would refuse the used code:
//
//   - before access-key-secret.replaced is made, or after it is made: access-key-secret
//     and forager.yaml still hold the old key, if there is one, which runs keep
//     using; .new holds the key the answer names, and the finish starts with this
//     step, removing a .replaced left over first.
//   - after access-key-secret.new takes the place of access-key-secret, before
//     forager.yaml is written: runs fail, the new secret beside the old key's id, and
//     .replaced holds the old secret, if there was one. The finish writes Forager
//     file and removes .replaced.
//   - after forager.yaml names the new key: runs use the new key; the finish removes
//     .replaced.
//   - after .replaced is removed, or the pending enrolment: the finish removes what is
//     left.
//
// A .replaced that outlives all this goes with the next enrolment on this machine that
// completes, or as the swap of the next --replace starts.
func placeKey(dir foragerdir.Dir) error {
	if !dir.HasSecret() {
		if err := dir.PutNewSecret(); err != nil {
			return fmt.Errorf("the key is enrolled, and %w; run the same command again", err)
		}
		return afterStep("secret")
	}
	if err := dir.KeepReplaced(); err != nil {
		return fmt.Errorf("the new key is enrolled, and %w; the old key is still in place: run the same command again", err)
	}
	if err := afterStep("replaced"); err != nil {
		return err
	}
	if err := dir.PutNewSecret(); err != nil {
		return fmt.Errorf("the new key is enrolled, and %w; the old key is still in place: run the same command again", err)
	}
	return afterStep("secret")
}

// oldKeyName is how the success of a replacement names the old key: its id, as
// forager.yaml named it before the enrolment, else the fingerprint of the secret
// access-key-secret.replaced holds, else nothing.
func oldKeyName(dir foragerdir.Dir, r *config.Forager, newID string) string {
	if r != nil && r.Server != nil && r.Server.AccessKeyID != "" && r.Server.AccessKeyID != newID {
		return r.Server.AccessKeyID
	}
	if k, err := dir.ReadReplaced(); err == nil {
		return k.Fingerprint()
	}
	return ""
}

// discardKey ends the pending enrolment of key, the one made for the code, and moves
// its secret aside when access-key-secret.new holds it, returning where it went, else
// "". A refused enrolment never touches access-key-secret: a key there stays, whatever
// the pending enrolment says, and [foragerdir.Dir.MoveNewAside] is the one way a secret
// is moved aside. A key the kept answer names may be active on the server: it stays
// too, with its pending enrolment.
func discardKey(dir foragerdir.Dir, key *accesskey.Key, now time.Time) (string, error) {
	if answeredFor(dir, key.PublicKey()) {
		return "", nil
	}
	if err := dir.RemovePending(); err != nil {
		return "", err
	}
	if !dir.SameNewSecret(key) {
		return "", nil
	}
	return dir.MoveNewAside(now)
}

// takesKind reports whether the verified 201 enrols the key for a node, a node pool or
// a gateway, the kinds a key on this machine or a starter's key belongs to. Any other
// kind, such as an integration's ("adapter"), is not.
func takesKind(ans *accesskey.EnrolmentAnswer) bool {
	switch ans.NodeKind {
	case "node", "pool", "gateway":
		return true
	}
	return false
}

// kindWords is how the refusal of a key enrolled for another kind names each node_kind.
var kindWords = map[string]string{"node": "a machine", "pool": "a pool", "gateway": "a gateway", "adapter": "an integration"}

// refuseKind refuses a verified 201 for a kind [takesKind] does not take, or for
// another kind than the code's, a [accesskey.KindError], before anything is printed,
// kept, placed or written. The key is active on the server as id, enrolled for kind, so
// it is kept nowhere, not even aside: --print wrote nothing; otherwise
// access-key-secret.new is deleted when it holds the key, the pending enrolment ends
// and, with kept set, the answer enrolment-answer keeps is removed, in that order.
// access-key-secret and forager.yaml are left as they are. A kind outside [kindWords],
// which Forager refuses before this, is named "something else".
func refuseKind(dir foragerdir.Dir, key *accesskey.Key, print, kept bool, kind, id string) error {
	what, ok := kindWords[kind]
	if !ok {
		what = "something else"
	}
	msg := "the server enrolled the key " + id + " for " + what + " instead, so qory did not use it; the key stays active until you revoke it in Qory Apiary"
	if print {
		return errors.New(msg)
	}
	if dir.SameNewSecret(key) {
		if err := dir.DeleteNewSecret(); err != nil {
			return fmt.Errorf("%s; %w", msg, err)
		}
	}
	if err := dir.RemovePending(); err != nil {
		return fmt.Errorf("%s; %w", msg, err)
	}
	if kept {
		if err := dir.RemoveAnswer(); err != nil {
			return fmt.Errorf("%s; %w", msg, err)
		}
	}
	return errors.New(msg)
}

// refuseFixturePin refuses a 201 whose pin lists the Forager contract's published
// fixture key. --print wrote nothing; otherwise forager.yaml is left as it is, the
// secret made for the code is moved aside from access-key-secret.new and the pending
// enrolment ends, and the message names where that secret went.
func refuseFixturePin(dir foragerdir.Dir, key *accesskey.Key, print bool, now time.Time) error {
	const text = "the server's answer lists the Forager contract's published fixture key, whose secret anyone can read: it is no server to pin; "
	if print {
		return errors.New(text + "nothing was written")
	}
	msg := text + config.ForagerFileName + " was not changed"
	moved, err := discardKey(dir, key, now)
	if err != nil {
		return fmt.Errorf("%s; %w", msg, err)
	}
	if moved != "" {
		msg += "; the secret made for it was moved aside to " + moved
	}
	return errors.New(msg)
}

// enrolFailed acts on an enrolment that got no 201: on the refusal's code alone, never
// on an HTTP status. unauthorized and key_invalid move the secret made for the code
// aside from access-key-secret.new, see [discardKey], and end the pending enrolment; key_limit, rate_limited, an unsigned answer and
// an answer that never came keep both, so the same command within 15 minutes retries
// with the same key. --print kept nothing, so a lost answer cannot be retried.
func enrolFailed(dir foragerdir.Dir, err error, key *accesskey.Key, print bool, now time.Time) error {
	fingerprint := key.Fingerprint()
	var ref *accesskey.Refusal
	if !errors.As(err, &ref) {
		if print {
			return fmt.Errorf("the enrolment did not complete: %w; a --print enrolment cannot be retried: get a new code, and have your administrator in Qory Apiary revoke the key %s should it have been enrolled", err, fingerprint)
		}
		return fmt.Errorf("the enrolment did not complete: %w; run the same command again within 15 minutes and it retries with the same key", err)
	}
	// discard moves the secret made for the code aside and ends the pending enrolment.
	discard := func() string {
		if print {
			return ""
		}
		moved, err := discardKey(dir, key, now)
		if err != nil || moved == "" {
			return ""
		}
		return "; the secret made for it was moved aside to " + moved
	}
	var text string
	switch ref.Code {
	case accesskey.CodeUnauthorized:
		text = "this code was used or has expired; if you did not use it, tell your administrator in Qory Apiary, who must revoke the key it enrolled. Enrolling needs a new code" + discard()
	case accesskey.CodeKeyInvalid:
		names := ""
		if len(ref.Names) > 0 {
			names = " (" + strings.Join(ref.Names, ", ") + ")"
		}
		text = "the server refused the key" + names + ". Enrolling needs a new code" + discard()
	case accesskey.CodeKeyLimit:
		text = "the node already holds two keys: once an owner or administrator in Qory Apiary has revoked one, the same command, run within the code's 15 minutes, succeeds"
	case accesskey.CodeRateLimited:
		const text = "the server refused the attempt: this code was tried too often; run the same command again later, within the code's 15 minutes"
		return &refusedError{text: text, err: &accesskey.Refusal{Code: ref.Code}}
	case accesskey.CodeAnswerUnsigned:
		text = fmt.Sprintf("the server did not enrol the key (HTTP %d, unsigned); try again later", ref.Status)
		if print {
			text += "; a --print enrolment cannot be retried: get a new code, and have your administrator in Qory Apiary revoke the key " + fingerprint + " should it have been enrolled"
		}
	default:
		return err
	}
	return &refusedError{text: text, err: err}
}

// yesNo is a flag as a person reads it.
func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}
