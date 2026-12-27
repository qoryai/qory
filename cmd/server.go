package cmd

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/gateway"
	"github.com/qoryai/forager/server"
	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/foragerdir"
	"github.com/qoryai/qory/internal/secretmask"
)

// machineDir is the directory of forager.yaml: everything qory keeps for its server. It
// is the refusal of [config.UserDir] when that refuses the configuration directory.
func machineDir() (foragerdir.Dir, error) {
	dir, err := config.UserDir()
	return foragerdir.Dir(dir), err
}

// keySource says where a run's access key secret came from.
type keySource int

const (
	// fromFile is access-key-secret in the directory of forager.yaml.
	fromFile keySource = iota + 1
	// fromEnv is QORY_ACCESS_KEY_SECRET.
	fromEnv
	// fromFD is the descriptor --access-key-secret-fd names.
	fromFD
)

// accessKey is the access key a command signs its requests with, and where its secret
// came from.
type accessKey struct {
	key    *accesskey.Key
	source keySource
}

// readAccessKey reads the access key's secret: the one read from the descriptor
// --access-key-secret-fd names, when fd is not nil, else QORY_ACCESS_KEY_SECRET, as qory
// took it when it started, else the file access-key-secret in forager.yaml's
// directory. A secret that is not one, a file the rules refuse and the published fixture
// key are errors that never contain the value. No secret anywhere is (nil, nil).
func readAccessKey(dir foragerdir.Dir, fd *accesskey.Key) (*accessKey, error) {
	if fd != nil {
		return &accessKey{key: fd, source: fromFD}, nil
	}
	if v := config.TakenServerVariables().AccessKeySecret; v != "" {
		k, err := foragerdir.ParseSecret([]byte(v))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", accesskey.EnvSecret, err)
		}
		return &accessKey{key: k, source: fromEnv}, nil
	}
	if dir == "" {
		return nil, nil
	}
	k, err := dir.ReadSecret()
	if errors.Is(err, foragerdir.ErrNoSecret) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &accessKey{key: k, source: fromFile}, nil
}

// maxSecretFD is the most read from the secret's descriptor: a secret is one line of 47
// characters.
const maxSecretFD = 4 << 10

// secretFDFlag is the flag that names the descriptor the access key's secret is read
// from.
const secretFDFlag = "access-key-secret-fd"

// secretFDUsage is the help of --access-key-secret-fd.
const secretFDUsage = "read the access key's secret from this file descriptor, 3 or above; it wins over " + accesskey.EnvSecret + " and the access-key-secret file"

// readSecretFD reads the access key's secret from file descriptor n, to its end, and
// closes the descriptor, so nothing qory starts inherits it. The standard input, output
// and error are refused. No error contains the value.
func readSecretFD(n int) (*accesskey.Key, error) {
	if n < 3 {
		return nil, input(fmt.Errorf("--%s %d: the standard input, output and error carry no secret; name a descriptor of 3 or above", secretFDFlag, n))
	}
	f := os.NewFile(uintptr(n), "--"+secretFDFlag)
	if f == nil {
		return nil, input(fmt.Errorf("--%s %d is not an open descriptor", secretFDFlag, n))
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxSecretFD+1))
	if err != nil {
		return nil, input(fmt.Errorf("--%s %d: %w", secretFDFlag, n, err))
	}
	defer clear(b)
	if len(b) > maxSecretFD {
		return nil, input(fmt.Errorf("--%s %d: more than an access key secret", secretFDFlag, n))
	}
	k, err := foragerdir.ParseSecret(b)
	if err != nil {
		return nil, input(fmt.Errorf("--%s %d: %w", secretFDFlag, n, err))
	}
	return k, nil
}

// serverIdentity is what a request to the server is signed and named with: the access
// key, the instance id and the instance's display name, and the server's URL.
type serverIdentity struct {
	key          *accessKey
	instanceID   string
	instanceName string
	server       string
}

// identify reads what a command that talks to forager.yaml's server signs with: the
// access key's id, which the server section or QORY_ACCESS_KEY_ID holds, its secret,
// the one read from --access-key-secret-fd when fd is not nil, and this instance's id
// and name. It prints a line when the instance id cannot be kept in the directory and
// lives for this process alone.
func identify(r *config.Forager, report io.Writer, verb string, fd *accesskey.Key) (*serverIdentity, error) {
	dir, err := machineDir()
	if err != nil {
		return nil, err
	}
	key, err := signingKey(r, fd)
	if err != nil {
		return nil, err
	}
	id := &serverIdentity{key: key, instanceName: r.InstanceNameOrDefault(), server: r.Server.URL}
	instance, kept, err := dir.InstanceID(foragerdir.MachineID())
	if err != nil {
		return nil, fmt.Errorf("the instance id: %w", err)
	}
	if !kept {
		fmt.Fprintf(report, "qory %s: instance %s, this process's alone: %s cannot be written\n", verb, instance, dir.Path(foragerdir.InstanceFile))
	}
	id.instanceID = instance
	return id, nil
}

// signingKey reads the access key a command signs its requests to forager.yaml's
// server, r's, with: its id, which the server section or QORY_ACCESS_KEY_ID holds, and
// its secret, the one read from --access-key-secret-fd when fd is not nil. The secret
// joins the process's mask list, [secretmask.Default]. Each refusal is input, and none
// contains the secret.
func signingKey(r *config.Forager, fd *accesskey.Key) (*accessKey, error) {
	dir, err := machineDir()
	if err != nil {
		return nil, err
	}
	key, err := readAccessKey(dir, fd)
	if err != nil {
		return nil, input(err)
	}
	if r.Server.AccessKeyID == "" {
		return nil, input(fmt.Errorf("%s: the server has no access_key_id: qory access-key enrol writes it, or set gateway.server.access_key_id or %s", config.ForagerFileName, accesskey.EnvID))
	}
	if key == nil {
		return nil, input(fmt.Errorf("no access key secret for the server %s: qory access-key enrol makes one, or set %s", r.Server.URL, accesskey.EnvSecret))
	}
	secretmask.Default().Add(key.key.Secret())
	return key, nil
}

// serverClient is Forager's client of r's server, which signs every request with key and
// names it the instance instance, of the name name: through gateway.server.via when r
// sets it, to the server itself otherwise.
func serverClient(r *config.Forager, key *accesskey.Key, instance, name string) *server.Client {
	return &server.Client{
		Config:       &server.Config{Version: 1, URL: r.Server.URL, AccessKeyID: r.Server.AccessKeyID, ApiaryPublicKey: r.Server.Pin, Via: foragerVia(r)},
		Key:          key,
		InstanceID:   instance,
		InstanceName: name,
		UserAgent:    userAgent(),
	}
}

// gatewayServer is the server document Forager's gateway takes; the caller adds the
// access key and the instance it signs and names every request with.
func gatewayServer(s *config.ForagerServer) *gateway.Server {
	return &gateway.Server{Version: 1, URL: s.URL, AccessKeyID: s.AccessKeyID, ApiaryPublicKey: s.Pin}
}

// checkVia refuses a gateway.server.via of r Forager cannot send through, before
// anything starts: a CA file that is not there or holds no PEM certificate, in qory's
// words, then whatever Forager's own check refuses. r has a server.
func checkVia(r *config.Forager) error {
	if err := r.CheckVia(); err != nil {
		return input(err)
	}
	if v := foragerVia(r); v != nil {
		if err := v.Check(); err != nil {
			return input(fmt.Errorf("%s: gateway.server.via: %w", r.File, err))
		}
	}
	return nil
}

// foragerVia is r's gateway.server.via as Forager's server document holds it, its CA
// file resolved under forager.yaml's directory; nil without one.
func foragerVia(r *config.Forager) *server.Via {
	if r == nil || r.Server == nil || r.Server.Via == nil {
		return nil
	}
	v := r.Server.Via
	return &server.Via{URL: v.URL, CAFile: r.Path(v.CAFile), CertificateSHA256: v.CertificateSHA256}
}

// refusedError is a refusal of Forager's, said for the person: what it means and what
// to do, then Forager's own words with the code. It unwraps to the refusal.
type refusedError struct {
	text string
	err  error
}

func (e *refusedError) Error() string { return e.text + " (" + e.err.Error() + ")" }

func (e *refusedError) Unwrap() error { return e.err }

// explain words a refusal of the server's or Forager's for the person, with the
// access key's fingerprint and the instance id where they help. An error that is no
// refusal is returned as it is.
func explain(err error, id *serverIdentity) error {
	var ref *session.Refusal
	if !errors.As(err, &ref) {
		return err
	}
	fingerprint, instance := "", ""
	if id != nil {
		fingerprint, instance = id.key.key.Fingerprint(), id.instanceID
	}
	var text string
	switch ref.Code {
	case accesskey.CodeApiaryPublicKeyMissing:
		text = fmt.Sprintf("the server has no pinned apiary_public_key, so no answer of it could be verified: qory access-key enrol writes it, or set gateway.server.apiary_public_key in %s or %s", config.ForagerFileName, accesskey.EnvPin)
	case accesskey.CodeUnauthorized:
		text = fmt.Sprintf("the server refused a request signed with the access key %s: it does not know the key, has revoked it, or this machine's clock is more than five minutes off; check the clock, else enrol a new key with qory access-key enrol", fingerprint)
		// A key of this machine's access-key-secret is one enrol --replace moves from.
		if id != nil && id.key.source == fromFile {
			server := id.server
			if server == "" {
				server = "<server>"
			}
			text = fmt.Sprintf("the server refused a request signed with the access key %s: it does not know the key, has revoked it, or this machine's clock is more than five minutes off; check the clock, else move this machine to a new key: qory access-key enrol --replace %s <code>", fingerprint, server)
		}
	case accesskey.CodeAnswerUnsigned:
		text = "an answer of the server does not verify under the pinned apiary_public_key, so the run does not start: check gateway.server.url and the pin"
	case accesskey.CodeInstanceLimit:
		text = fmt.Sprintf("the node's live instances have reached its limit, so the instance %s does not start: wait for a run of another instance to end, or have an owner or administrator in Qory Apiary clear that instance", instance)
	case codeNodeUsesGateway:
		text = `this machine's node goes through a gateway, and gateway.server.via is not set: set gateway.server.via.url to the gateway's address, or set the node to "Direct" in Qory Apiary`
	default:
		return err
	}
	return &refusedError{text: text, err: err}
}

// codeNodeUsesGateway is the server's refusal of a run a machine registered itself,
// whose node goes through a gateway.
const codeNodeUsesGateway = "node_uses_gateway"

// codeKeyNeedsWall is the refusal of an unwalled run on a machine that holds an access
// key: an agent without a wall could read the key.
const codeKeyNeedsWall = "key_needs_wall"

// keyNeedsWall is the key_needs_wall refusal, saying where the access key is: the
// descriptor --access-key-secret-fd names, QORY_ACCESS_KEY_SECRET, or the file path, one
// that holds a secret in forager.yaml's directory. Its texts are here alone.
func keyNeedsWall(source keySource, path string) error {
	var why string
	switch source {
	case fromFD:
		why = "--" + secretFDFlag + " gives an access key"
	case fromEnv:
		why = accesskey.EnvSecret + " holds an access key"
	default:
		why = path + " holds this machine's access key"
	}
	return &refusedError{
		text: fmt.Sprintf("%s, so qory needs a wall: --wall %s, or wall in %s; or keep the key with a starter, and run this machine without it, behind a gateway", why, config.WallDocker, config.ForagerFileName),
		err:  &session.Refusal{Code: codeKeyNeedsWall},
	}
}

// heldSecret is the first file of dir that holds an access key's secret, an unwalled
// agent being able to read each: access-key-secret, access-key-secret.new, the secret
// --replace replaced, or a secret moved aside. It is "" for none. A file that cannot be
// looked at counts as one, and a directory that cannot be listed is an error: neither
// is taken for no secret.
func heldSecret(dir foragerdir.Dir) (string, error) {
	for _, name := range []string{foragerdir.SecretFile, foragerdir.NewSecretFile, foragerdir.ReplacedFile} {
		if _, err := os.Lstat(dir.Path(name)); !errors.Is(err, fs.ErrNotExist) {
			return dir.Path(name), nil
		}
	}
	old, err := dir.OldSecrets()
	if err != nil {
		return "", err
	}
	if len(old) > 0 {
		return dir.Path(old[0]), nil
	}
	return "", nil
}

// refuseUnwalled is the refusal of an unwalled run, nil for none: key_needs_wall for a
// run against the server, id not nil, which signs with the access key it names;
// for any other run while QORY_ACCESS_KEY_SECRET held an access key when qory started,
// since an unwalled agent can read qory's starting environment, on macOS from qory and on
// Linux from the program that started qory, even once qory unset it; and while
// dir holds an access key's secret. The descriptor --access-key-secret-fd names is read
// and closed, so a run that contacts no server may have it. Without a directory there
// is no secret file. The stored-secrets marker stops no run. Stored secrets reach only
// a run that signs with this machine's access key, and on a machine that holds that
// key, qory starts no run without a wall.
func refuseUnwalled(dir foragerdir.Dir, id *serverIdentity) error {
	source, path, err := unwalledKey(dir, id)
	if err != nil || source == 0 {
		return err
	}
	return keyNeedsWall(source, path)
}

// unwalledKey is where the access key is for which [refuseUnwalled] stops an unwalled
// run: its source, and for fromFile the file's path; source 0 for none.
func unwalledKey(dir foragerdir.Dir, id *serverIdentity) (keySource, string, error) {
	switch {
	case id != nil:
		return id.key.source, dir.Path(foragerdir.SecretFile), nil
	case config.TakenServerVariables().AccessKeySecret != "":
		return fromEnv, "", nil
	case dir == "":
		return 0, "", nil
	}
	held, err := heldSecret(dir)
	if err != nil || held == "" {
		return 0, "", err
	}
	return fromFile, held, nil
}

// startRun is the start of every run, before anything is started: under the key lock
// held shared, it refuses an unwalled run by [refuseUnwalled], --local and one without a
// server included. Then it creates and holds the run's own lock file, naming whether it is
// walled, and drops the key lock. A key command, which holds the key lock exclusively,
// so waits for starting runs, and they for it. In a directory that cannot be written no
// key command can work either, and the run goes on without the locks. Without a
// directory there is no forager.yaml, so no server, and no lock.
func startRun(dir foragerdir.Dir, runID string, walled bool, id *serverIdentity) (*foragerdir.Lock, error) {
	if dir == "" {
		if walled {
			return nil, nil
		}
		return nil, refuseUnwalled(dir, id)
	}
	key, err := dir.LockKey(false)
	if err != nil && !errors.Is(err, foragerdir.ErrReadOnly) {
		return nil, fmt.Errorf("the key lock: %w", err)
	}
	defer key.Release()
	if !walled {
		if err := refuseUnwalled(dir, id); err != nil {
			return nil, err
		}
	}
	if key == nil {
		return nil, nil
	}
	return dir.LockRun(runID, walled)
}

// discovered is what a run against the server does once the server's signed discovery
// is read, before the run's registration: it prints the node, after "qory <verb>:", and
// refuses qory run under a gateway's access key, whose node is a gateway's. When the run's secret is the one in
// access-key-secret, still there, it then, under the key lock held exclusively, deletes
// every secret moved aside, since the key's signed discovery succeeded; writes the
// stored-secrets marker when discovery lists secrets, a marker it cannot write being no
// run; and removes it when discovery lists none and that secret is the directory's only
// one. Only qory gateway and a walled run get here: [startRun] refuses an unwalled run
// against the server.
func discovered(dir foragerdir.Dir, id *serverIdentity, verb string, report io.Writer) func(gateway.Discovery) error {
	return func(d gateway.Discovery) error {
		return onDiscovery(dir, id.key, id.instanceID, verb, report, d)
	}
}

// onDiscovery is what a command against the server does once the server's signed
// discovery d is read under key, signing as the instance instance: see [discovered].
// Besides qory run, it refuses as input qory run register and qory run end under a
// gateway's access key, which registers no run and gives no run's outcome. Those two
// write nothing on this machine: the marker is a run's to settle.
func onDiscovery(dir foragerdir.Dir, key *accessKey, instance, verb string, report io.Writer, d gateway.Discovery) error {
	fmt.Fprintf(report, "qory %s: node %s, instance %s\n", verb, d.NodeID, instance)
	starter := verb == verbRegister || verb == verbEnd
	if strings.HasPrefix(d.NodeID, gatewayNodePrefix) {
		switch verb {
		case "run":
			return &saidError{text: gatewayRunsNoSessions}
		case verbRegister:
			return input(errors.New("this access key is a gateway's, and a gateway registers no runs: register with the key of the node pool the run belongs to"))
		case verbEnd:
			return input(errors.New("this access key is a gateway's, and a gateway gives no run's outcome: use the key of the node pool that registered the run"))
		}
	} else if verb == verbGateway {
		return input(gatewayNeedsGatewayKey(d.NodeID))
	}
	if key.source == fromFile && !starter {
		return settleMarker(dir, key.key, d.Secrets)
	}
	return nil
}

// verbGateway is qory gateway's verb, which signs with a gateway's access key alone.
const verbGateway = "gateway"

// gatewayNeedsGatewayKey is qory gateway's refusal, at its start, of an access key
// whose node, node, discovery names, is not a gateway's.
func gatewayNeedsGatewayKey(node string) error {
	return fmt.Errorf("qory gateway needs a gateway's access key, and this one is node %s's: enrol a key with a code from the gateway's page in Qory Apiary", node)
}

// gatewayNodePrefix is the prefix of a gateway's node id: discovery naming one says the
// access key is a gateway's.
const gatewayNodePrefix = "ng_"

// gatewayRunsNoSessions is the refusal of qory run under a gateway's access key, which
// discovery tells by its node, before the run registers.
const gatewayRunsNoSessions = "this machine's gateway serves other machines and runs no sessions; give this machine a separate node"

// settleMarker is the marker rule of a signed discovery under the secret of
// access-key-secret, under the key lock held exclusively.
func settleMarker(dir foragerdir.Dir, key *accesskey.Key, secrets bool) error {
	lock, err := dir.LockKey(true)
	if errors.Is(err, foragerdir.ErrReadOnly) {
		if secrets {
			if err := dir.WriteMarker(); err != nil {
				return err
			}
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("the key lock: %w", err)
	}
	defer lock.Release()
	if !dir.SameSecret(key) {
		return nil
	}
	if err := dir.DeleteOldSecrets(); err != nil {
		return fmt.Errorf("delete the secrets moved aside: %w", err)
	}
	if secrets {
		return dir.WriteMarker()
	}
	if old, err := dir.OldSecrets(); err == nil && len(old) == 0 {
		return dir.RemoveMarker()
	}
	return nil
}

// newRunID returns a new run id, so the run's lock file is named before Forager starts.
func newRunID() string { return newUUID() }

// newUUID returns a new UUID version 7 in the canonical lower-case form.
func newUUID() string {
	var b [16]byte
	binary.BigEndian.PutUint64(b[:8], uint64(time.Now().UnixMilli())<<16)
	if _, err := rand.Read(b[6:]); err != nil {
		panic(err)
	}
	b[6] = b[6]&0x0f | 0x70
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}
