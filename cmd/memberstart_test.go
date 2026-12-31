package cmd_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/member/membertest"
	"github.com/qoryai/qory/internal/membersession"
	"github.com/qoryai/qory/internal/proxygit/proxygittest"
	"github.com/qoryai/qory/internal/source"
	"github.com/qoryai/qory/internal/testenv"
)

const (
	memberBranch  = "qory/wi_8Kx2mQ4vT9"
	memberSkill   = "---\nname: working-in-a-member-session\ndescription: Load it first.\n---\n\nFollow this.\n"
	stillPrepares = "Still running: "
	harnessOld    = "Ask an admin to update the harness, then take it again: it does not work on your computer yet."
)

// memberProject is the repository of a work item, the checkout of a member of it, and the harness
// of its workspace, each on a server for git.
type memberProject struct {
	*membertest.Server
	t    *testing.T
	git  *proxygittest.Server
	root string
	// harness is the repository of the harness's module.
	harness string
	// head is the target version, and pushed are the commits that the run pushed.
	head   string
	pushed []string
	// taken is the answer to the next takes, and change changes the run of it.
	taken  membertest.Reply
	change func(run, documents map[string]any)
	p      *program
	// ofProject has the documents leave the harness out, so it is that of the target version.
	ofProject bool
}

// workflowSkill is the text of the workflow name.
func workflowSkill(name string) string {
	return "---\nname: workflow-" + name + "\ndescription: Do " + name + ".\n---\n\nDo " + name + ".\n"
}

// newMemberProject starts the servers. The harness has the workflows build and verify, that
// write, and explore, that reads.
func newMemberProject(t *testing.T) *memberProject {
	t.Helper()
	emptyDir(t)
	m := &memberProject{t: t, git: proxygittest.Start(t), harness: "example-org/flow"}
	for _, name := range []string{"HTTPS_PROXY", "https_proxy"} {
		t.Setenv(name, m.git.Proxy.URL)
	}
	t.Setenv("GIT_SSL_CAINFO", m.git.Proxy.CABundle)
	t.Setenv("GIT_SSH_COMMAND", "false")
	m.git.Repository(t, m.harness, "main", map[string]string{
		"qory-module.yaml": "apiVersion: qory.dev/v1alpha1\nname: flow\n",
		"skills/working-in-a-member-session/SKILL.md": memberSkill,
		"skills/workflow-build/SKILL.md":              workflowSkill("build"),
		"skills/workflow-explore/SKILL.md":            workflowSkill("explore"),
		"skills/workflow-verify/SKILL.md":             workflowSkill("verify"),
		"agents/checker.md":                           "---\nname: checker\ndescription: Check.\n---\n\nCheck.\n",
	})
	m.head = m.git.Repository(t, "acme/app", "main", map[string]string{"app.txt": "one\n", "sub/a.txt": "a\n"})
	runGit(t, m.bare("acme/app"), "config", "uploadpack.allowFilter", "true")

	m.root = filepath.Join(tempDir(t), "app")
	runGit(t, tempDir(t), "clone", "--quiet", m.git.URL("acme/app"), m.root)
	runGit(t, m.root, "config", "user.name", "Test User")
	runGit(t, m.root, "config", "user.email", "test@example.com")
	t.Chdir(m.root)

	m.Server, _ = memberServer(t)
	t.Cleanup(cmd.SetMemberPrepare())
	m.Reply(http.MethodGet, runPath+"/findings", ok(200, `{"bases":[],"findings":[]}`))
	m.Reply(http.MethodGet, runPath+"/artifacts", ok(200, `{"version":1,"artifacts":[]}`))
	return m
}

// bare is the folder of the repository path of the server.
func (m *memberProject) bare(path string) string { return filepath.Join(m.git.Root, path+".git") }

// clone makes a clone of the repository path of the server, with an author for its commits: git makes
// up none on a machine whose name has no domain.
func (m *memberProject) clone(path string) (dir string) {
	m.t.Helper()
	dir = filepath.Join(tempDir(m.t), "clone")
	runGit(m.t, tempDir(m.t), "clone", "--quiet", "-c", "user.name=Example", "-c", "user.email=example@example.com", m.bare(path), dir)
	return dir
}

// colleague pushes a commit with files, a name and a content by turns, to the branch ref.
func (m *memberProject) colleague(ref string, files ...string) string {
	m.t.Helper()
	dir := m.clone("acme/app")
	if exec.Command("git", "-C", dir, "switch", "--quiet", ref).Run() != nil {
		runGit(m.t, dir, "switch", "--quiet", "-c", ref)
	}
	for i := 0; i < len(files); i += 2 {
		writeFile(m.t, filepath.Join(dir, files[i]), files[i+1])
	}
	return m.commitIn(dir, ref)
}

// commitIn commits what is in dir and pushes it to ref of the server.
func (m *memberProject) commitIn(dir, ref string) string {
	m.t.Helper()
	runGit(m.t, dir, "add", "-A")
	runGit(m.t, dir, "-c", "user.name=Example", "-c", "user.email=example@example.com", "commit", "--quiet", "-m", "change")
	runGit(m.t, dir, "push", "--quiet", m.bare("acme/app"), "HEAD:refs/heads/"+ref)
	return strings.TrimSpace(gitIn(m.t, dir, "rev-parse", "HEAD"))
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", slices.Concat(testenv.NoMaintenance, args)...)
	c.Dir = dir
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// takes has the next takes give the session number of workflow, whose stage has outputs.
func (m *memberProject) takes(number int, workflow string, outputs ...string) {
	m.t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(answer(m.t, "run").Body), &doc); err != nil {
		m.t.Fatal(err)
	}
	run := doc["run"].(map[string]any)
	documents := run["documents"].(map[string]any)
	address := map[string]any{"system": proxygittest.Host, "path": "acme/app"}
	target := map[string]any{"collection": "R_1001", "address": address}
	documents["target"], documents["target_version"], documents["write_place"] = target, m.head, map[string]any{"collection": "R_1001", "kind": "work_branch", "ref": memberBranch}
	inputs := documents["inputs"].(map[string]any)
	inputs["target"] = target
	delete(inputs, "destinations")
	first := workflow
	run["session"] = number
	if number > 1 {
		first = "build"
		run["next_session"] = map[string]any{"next": "session", "session": number, "workflow": workflow, "inputs": inputs}
	}
	documents["workflow"] = first
	pushed := []any{}
	for _, commit := range m.pushed {
		pushed = append(pushed, map[string]any{"system": proxygittest.Host, "path": "acme/app", "collection": "R_1001", "write_path": memberBranch,
			"commit": commit, "run_id": takenRun, "cancelled": false, "at": "2026-11-02T09:00:00Z"})
	}
	run["pushed_commits"] = pushed
	if m.change != nil {
		m.change(run, documents)
	}
	if m.ofProject {
		delete(documents, "harness")
	} else if documents["harness"] == nil {
		documents["harness"] = map[string]any{"harness": map[string]any{
			"modules": []any{map[string]any{"name": "flow", "source": map[string]any{"git": m.git.URL(m.harness), "ref": "main"}}},
			"workflows": map[string]any{"build": map[string]any{"name": "Build", "access": "write"}, "verify": map[string]any{"name": "Verify", "access": "write"},
				"explore": map[string]any{"name": "Explore", "access": "read"}},
		}}
	}
	body, err := json.Marshal(doc)
	if err != nil {
		m.t.Fatal(err)
	}
	m.taken = ok(200, string(body))
	m.Reply(http.MethodPost, takePath, m.taken)

	list := []any{}
	for _, o := range outputs {
		list = append(list, map[string]any{"type": o})
	}
	item, err := json.Marshal(map[string]any{"version": 1, "work_item": map[string]any{"id": "wi_8Kx2mQ4vT9", "number": 341},
		"run": map[string]any{"id": takenRun, "number": 57}, "stage": map[string]any{"id": "st_8w3k0q9t2v", "slug": "build", "round": 1, "rounds": 3},
		"inputs": []any{}, "outputs": list, "pushed_commits": []any{}, "stages": []any{}})
	if err != nil {
		m.t.Fatal(err)
	}
	m.Reply(http.MethodGet, runPath+"/work-item", ok(200, string(item)))
}

// open starts the program, in place of the one before.
func (m *memberProject) open(name string) {
	m.t.Helper()
	if m.p != nil {
		m.p.close()
		m.t.Cleanup(cmd.SetMemberClock(m.Later()))
	}
	m.p = openProgram(m.t, m.Server, name, "")
}

// take takes the work item, and waits for the end of what it starts.
func (m *memberProject) take() (text string, failed bool) {
	m.t.Helper()
	text, failed = m.p.call("take", take341)
	for strings.HasPrefix(text, stillPrepares) {
		text, failed = m.p.call("get_result", `{}`)
	}
	return text, failed
}

// cache is the folder of the run in the cache.
func (m *memberProject) cache() string {
	m.t.Helper()
	var found []string
	_ = filepath.WalkDir(os.Getenv("HOME"), func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Name() == takenRun {
			found = append(found, path)
			return fs.SkipDir
		}
		return nil
	})
	if len(found) != 1 {
		m.t.Fatalf("the folders of the run: %v", found)
	}
	return found[0]
}

// ready takes the work item and checks the text, and returns the inputs.
func (m *memberProject) ready(workflow, outputs, end string) map[string]any {
	m.t.Helper()
	text, failed := m.take()
	if failed {
		m.t.Fatal(text)
	}
	home := filepath.Join(m.cache(), "home")
	want := "Work item 341 is yours: https://control.example.com/work-items/wi_8Kx2mQ4vT9" +
		"\nRead this first: " + home + "/skills/working-in-a-member-session/SKILL.md" +
		"\nThen follow: " + home + "/skills/workflow-" + workflow + "/SKILL.md" +
		"\nInputs: " + home + "/inputs.json" +
		"\nStage: Build, round 1 of 3" + outputs + end
	if text != want {
		m.t.Fatalf("the text is\n%s\nwant\n%s", text, want)
	}
	wantFile(m.t, home+"/skills/working-in-a-member-session/SKILL.md", memberSkill)
	wantFile(m.t, home+"/skills/workflow-"+workflow+"/SKILL.md", workflowSkill(workflow))
	return m.inputs()
}

// inputs is what qory adds to the inputs of the session.
func (m *memberProject) inputs() map[string]any {
	m.t.Helper()
	b, err := os.ReadFile(filepath.Join(m.cache(), "home", "inputs.json"))
	if err != nil {
		m.t.Fatal(err)
	}
	var inputs struct{ Qory map[string]any }
	if err := json.Unmarshal(b, &inputs); err != nil {
		m.t.Fatal(err)
	}
	return inputs.Qory
}

// at checks the branch, "" for none, and the commit of the checkout.
func (m *memberProject) at(ref, commit string) {
	m.t.Helper()
	if on := strings.TrimSpace(gitIn(m.t, m.root, "branch", "--show-current")); on != ref {
		m.t.Errorf("the checkout is on %q, want %q", on, ref)
	}
	if head := strings.TrimSpace(gitIn(m.t, m.root, "rev-parse", "HEAD")); head != commit {
		m.t.Errorf("the checkout is at %s, want %s", head, commit)
	}
}

func has(t *testing.T, inputs map[string]any, want map[string]any) {
	t.Helper()
	for name, v := range want {
		got, _ := json.Marshal(inputs[name])
		if text, _ := json.Marshal(v); !bytes.Equal(got, text) {
			t.Errorf("qory.%s is %s, want %s", name, got, text)
		}
	}
}

const onBranch = "\nBranch: " + memberBranch

// TestAMembersFirstCodeStage is the take of a stage that writes code: the checkout is on the new
// branch, the read targets are beside it, and only the member can read the run's folder.
func TestAMembersFirstCodeStage(t *testing.T) {
	m := newMemberProject(t)
	docs := m.git.Repository(t, "acme/docs", "main", map[string]string{"README.md": "docs\n"})
	m.change = func(_, documents map[string]any) {
		documents["read_targets"] = []any{map[string]any{"collection": "R_2", "address": map[string]any{"system": proxygittest.Host, "path": "acme/docs"}}}
	}
	m.takes(1, "build", "notes", "report")
	m.open("claude-code")
	inputs := m.ready("build", "\nOutputs: notes, report", onBranch)
	m.at(memberBranch, m.head)
	has(t, inputs, map[string]any{"session": 1, "run_id": takenRun, "repositories": []string{"acme/app", "acme/docs"}, "runtime": "claude"})
	read := filepath.Join(m.root, ".qory", "repositories", "acme", "docs")
	has(t, inputs, map[string]any{"start_commits": []any{
		map[string]any{"path": m.root, "commit": m.head}, map[string]any{"path": read, "commit": docs, "read_only": true},
	}})
	wantFile(t, filepath.Join(read, "README.md"), "docs\n")
	if head := strings.TrimSpace(gitIn(t, read, "rev-parse", "HEAD")); head != docs {
		t.Errorf("the read target is at %s, want %s", head, docs)
	}
	if status := gitIn(t, m.root, "status", "--porcelain", "--ignored"); status != "!! .qory/\n" {
		t.Errorf("the status is %q", status)
	}
	wantFile(t, filepath.Join(m.root, ".qory", ".gitignore"), "*\n")
	// Another process of the program finds the home.
	if dir, home, err := membersession.LiveRun(m.root); err != nil || string(dir) != m.cache() || home != filepath.Join(m.cache(), "home") {
		t.Errorf("the live run is %s with the home %s, %v", dir, home, err)
	}
	for path, mode := range map[string]fs.FileMode{".": 0o700, "in": 0o700, "harness.yaml": 0o600, "home/inputs.json": 0o644} {
		if info, err := os.Stat(filepath.Join(m.cache(), path)); err != nil || info.Mode().Perm() != mode {
			t.Errorf("%s: %v, %v, want the mode %v", path, info, err, mode)
		}
	}
}

// TestAMembersExplore is a session that clones its destinations: it leaves the checkout alone.
func TestAMembersExplore(t *testing.T) {
	m := newMemberProject(t)
	m.change = func(_, documents map[string]any) {
		documents["access"] = "read"
		documents["inputs"].(map[string]any)["destinations"] = []any{destinationOf(webID, "acme/web")}
	}
	m.takes(1, "explore")
	m.open("codex-mcp-client")
	inputs := m.ready("explore", "", "")
	m.at("main", m.head)
	has(t, inputs, map[string]any{"session": 1, "repositories": []string{"acme/app"}, "runtime": "codex", "branch": nil})
}

// projectHarness commits a harness with the workflows build, that writes, and explore, that reads,
// into the main branch of the member's project.
func (m *memberProject) projectHarness() {
	m.t.Helper()
	m.ofProject = true
	m.head = m.colleague("main",
		"harness.yaml", "harness:\n  target: {runtime: claude}\n  modules: [{name: flow, source: {path: flow}}]\n"+
			"  workflows: {build: {name: Build, access: write}, explore: {name: Explore, access: read}}\n",
		"flow/qory-module.yaml", "apiVersion: qory.dev/v1alpha1\nname: flow\n",
		"flow/skills/working-in-a-member-session/SKILL.md", memberSkill,
		"flow/skills/workflow-build/SKILL.md", workflowSkill("build"),
		"flow/skills/workflow-explore/SKILL.md", workflowSkill("explore"))
}

// noFetches has each later take fail when it fetches the project.
func (m *memberProject) noFetches() {
	m.t.Helper()
	if err := os.Rename(m.bare("acme/app"), m.bare("acme/app")+".gone"); err != nil {
		m.t.Fatal(err)
	}
}

// TestAMembersExploreWithTheProjectsHarness has the harness in the project: it is that of the
// target version, and the checkout stays where it is, with its changes. The next take of the
// session fetches nothing.
func TestAMembersExploreWithTheProjectsHarness(t *testing.T) {
	m := newMemberProject(t)
	before := m.head
	m.projectHarness()
	m.change = func(_, documents map[string]any) {
		documents["access"] = "read"
		documents["inputs"].(map[string]any)["destinations"] = []any{destinationOf(webID, "acme/web")}
	}
	m.takes(1, "explore")
	m.open("claude-code")
	m.ready("explore", "", "")
	m.at("main", before)
	if got := gitIn(t, m.root, "reflog"); strings.Count(got, "\n") != 1 {
		t.Errorf("the checkout moved:\n%s", got)
	}
	wantFile(t, filepath.Join(m.cache(), "target", m.head, "flow", "qory-module.yaml"), "apiVersion: qory.dev/v1alpha1\nname: flow\n")
	writeFile(t, filepath.Join(m.root, "app.txt"), "mine\n")
	m.noFetches()
	m.open("claude-code")
	m.ready("explore", "", "")
	wantFile(t, filepath.Join(m.root, "app.txt"), "mine\n")
}

// TestAMembersStageWithoutABranch has a stage with no branch in a checkout on main: it says where
// the checkout is, and the next take fetches nothing and does not mind a changed file.
func TestAMembersStageWithoutABranch(t *testing.T) {
	for name, moves := range map[string]bool{"main is there": false, "main is older": true} {
		t.Run(name, func(t *testing.T) {
			m := newMemberProject(t)
			on := "main"
			if moves {
				m.head, on = m.colleague("main", "app.txt", "two\n"), ""
			}
			m.change = func(_, documents map[string]any) {
				documents["access"] = "read"
			}
			m.takes(1, "explore")
			m.open("claude-code")
			end := "\nCheckout: commit " + m.head[:12]
			m.ready("explore", "", end)
			m.at(on, m.head)
			writeFile(t, filepath.Join(m.root, "app.txt"), "mine\n")
			m.noFetches()
			m.open("claude-code")
			m.ready("explore", "", end)
			m.at(on, m.head)
			wantFile(t, filepath.Join(m.root, "app.txt"), "mine\n")
		})
	}
}

// TestAMembersBranchInAnotherDomain has a target that is a repository in a workspace of
// another type: the checkout is on the branch.
func TestAMembersBranchInAnotherDomain(t *testing.T) {
	m := newMemberProject(t)
	m.change = func(_, documents map[string]any) {
		documents["domain"] = "marketing"
		documents["inputs"].(map[string]any)["domain"] = "marketing"
	}
	m.takes(1, "build", "notes")
	m.open("claude-code")
	m.ready("build", "\nOutputs: notes", onBranch)
	m.at(memberBranch, m.head)
}

// TestAMembersTargetThatIsNoRepository is taken in a checkout, whose address the target has:
// the checkout stays where it is.
func TestAMembersTargetThatIsNoRepository(t *testing.T) {
	m := newMemberProject(t)
	m.change = func(_, documents map[string]any) {
		delete(documents, "target_version")
		documents["write_place"].(map[string]any)["kind"] = "campaign"
	}
	m.takes(1, "build", "notes")
	m.open("claude-code")
	inputs := m.ready("build", "\nOutputs: notes", "")
	m.at("main", m.head)
	if v, there := inputs["repositories"]; there {
		t.Errorf("the inputs have the repositories %v", v)
	}
}

// applicationRun makes documents those of a run that an application started, in a workspace
// with no target and no destination: the inputs have the application in place of a ticket,
// and an instruction of no person.
func applicationRun(t *testing.T, documents map[string]any) {
	t.Helper()
	b, err := fs.ReadFile(contracts.ExploreFS, "fixtures/inputs/application.json")
	if err != nil {
		t.Fatal(err)
	}
	var inputs map[string]any
	if err := json.Unmarshal(b, &inputs); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"target", "target_version", "access", "write_place"} {
		delete(documents, name)
	}
	inputs["work_item"] = documents["inputs"].(map[string]any)["work_item"]
	documents["domain"], inputs["domain"] = "qory.marketing", "qory.marketing"
	documents["trigger"], documents["inputs"] = contracts.TriggerApplication, inputs
}

// TestAMembersWorkOfAnApplication is a run that an application started, in a folder outside a
// checkout.
func TestAMembersWorkOfAnApplication(t *testing.T) {
	m := newMemberProject(t)
	m.root = tempDir(t)
	t.Chdir(m.root)
	m.change = func(_, documents map[string]any) { applicationRun(t, documents) }
	m.takes(1, "build", "notes")
	m.open("claude-code")
	has(t, m.ready("build", "\nOutputs: notes", ""), map[string]any{"trigger": "application"})
}

// TestAMembersWorkWithoutARepository has a workspace whose targets are no repositories.
func TestAMembersWorkWithoutARepository(t *testing.T) {
	m := newMemberProject(t)
	m.root = tempDir(t)
	t.Chdir(m.root)
	m.change = func(_, documents map[string]any) {
		documents["domain"] = "marketing"
		documents["target"] = map[string]any{"collection": "campaign-7"}
		delete(documents, "target_version")
		delete(documents, "write_place")
		inputs := documents["inputs"].(map[string]any)
		inputs["domain"] = "marketing"
		delete(inputs, "target")
	}
	m.takes(1, "build", "notes")
	m.open("claude-code")
	inputs := m.ready("build", "\nOutputs: notes", "")
	if v, there := inputs["repositories"]; there {
		t.Errorf("the inputs have the repositories %v", v)
	}
	if _, err := os.Stat(filepath.Join(m.root, ".qory", ".gitignore")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a folder outside a checkout has a .gitignore: %v", err)
	}
}

// TestAMembersSecondWorkflow has two workflows of one run. The second starts at what the first
// pushed, and nothing of the first one's harness is left.
func TestAMembersSecondWorkflow(t *testing.T) {
	m := newMemberProject(t)
	m.takes(1, "build", "notes")
	m.open("claude-code")
	m.ready("build", "\nOutputs: notes", onBranch)
	home := filepath.Join(m.cache(), "home")
	writeFile(t, filepath.Join(m.root, "app.txt"), "two\n")
	outbox := filepath.Join(m.root, ".qory", "outbox", "notes", "notes.md")
	writeFile(t, outbox, "notes\n")
	second := m.commitIn(m.root, memberBranch)
	m.pushed = []string{second}
	writeFile(t, filepath.Join(home, "left.txt"), "of the first\n")

	m.takes(2, "verify", "notes")
	inputs := m.ready("verify", "\nOutputs: notes", onBranch)
	m.at(memberBranch, second)
	has(t, inputs, map[string]any{"session": 2, "start_commits": []any{map[string]any{"path": m.root, "commit": second}}})
	for _, gone := range []string{filepath.Join(home, "left.txt"), outbox} {
		if _, err := os.Stat(gone); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s is left: %v", gone, err)
		}
	}
}

// TestAMembersTakeGoesOn has the program closed after each step, and taken again. A session that
// was ready keeps the commits, the open merge and the outputs that are not sent yet.
func TestAMembersTakeGoesOn(t *testing.T) {
	stop := errors.New("closed")
	for _, step := range []membersession.Step{membersession.StepFolder, membersession.StepCheckout, membersession.StepReady} {
		t.Run(string(step), func(t *testing.T) {
			m := newMemberProject(t)
			first := m.colleague(memberBranch, "app.txt", "two\n")
			m.pushed = []string{first}
			m.takes(1, "build", "notes")
			m.open("claude-code")
			done := false
			restore := cmd.SetMemberStop(func(s membersession.Step) error {
				if s == step && !done {
					done = true
					return stop
				}
				return nil
			})
			t.Cleanup(restore)
			if text, failed := m.take(); !failed || text != "closed"+stillYours {
				t.Fatalf("failed is %v: %s", failed, text)
			}
			m.at(memberBranch, first)
			head, end := first, onBranch
			outbox := filepath.Join(m.root, ".qory", "outbox", "notes", "notes.md")
			if step == membersession.StepReady {
				// The workflow resolve-conflicts has the merge of the base open.
				m.colleague("main", "app.txt", "base\n")
				writeFile(t, filepath.Join(m.root, "sub", "b.txt"), "b\n")
				runGit(t, m.root, "add", "-A")
				runGit(t, m.root, "commit", "--quiet", "-m", "work")
				head = strings.TrimSpace(gitIn(t, m.root, "rev-parse", "HEAD"))
				runGit(t, m.root, "fetch", "--quiet", "origin", "main")
				if err := exec.Command("git", "-C", m.root, "merge", "--quiet", "FETCH_HEAD").Run(); err == nil {
					t.Fatal("the merge has no conflict")
				}
				writeFile(t, outbox, "notes\n")
			}
			m.open("claude-code")
			inputs := m.ready("build", "\nOutputs: notes", end)
			m.at(memberBranch, head)
			has(t, inputs, map[string]any{"session": 1})
			if step == membersession.StepReady {
				wantFile(t, outbox, "notes\n")
				gitIn(t, m.root, "rev-parse", "--verify", "MERGE_HEAD")
			}
			if takes := takes(t, m.Server); len(takes) != 2 {
				t.Errorf("%d takes", len(takes))
			}
		})
	}
}

// TestAMemberLeftTheBranch has a session that was ready, and a member who then works on main:
// they go back to the branch, which has the commits of the agent. When the branch is gone, the
// session starts again, with an empty outbox.
func TestAMemberLeftTheBranch(t *testing.T) {
	m := newMemberProject(t)
	m.takes(1, "build", "notes")
	m.open("claude-code")
	m.ready("build", "\nOutputs: notes", onBranch)
	writeFile(t, filepath.Join(m.root, "app.txt"), "two\n")
	runGit(t, m.root, "commit", "--quiet", "-a", "-m", "work")
	work := strings.TrimSpace(gitIn(t, m.root, "rev-parse", "HEAD"))
	outbox := filepath.Join(m.root, ".qory", "outbox", "notes", "notes.md")
	writeFile(t, outbox, "notes\n")
	runGit(t, m.root, "switch", "--quiet", "main")
	writeFile(t, filepath.Join(m.root, "app.txt"), "mine\n")

	m.open("claude-code")
	if text, failed := m.take(); !failed || text != "Run git switch "+memberBranch+", then take it again."+stillYours {
		t.Errorf("failed is %v: %s", failed, text)
	}
	m.at("main", m.head)
	wantFile(t, filepath.Join(m.root, "app.txt"), "mine\n")
	if at := strings.TrimSpace(gitIn(t, m.root, "rev-parse", memberBranch)); at != work {
		t.Errorf("the branch is at %s, want %s", at, work)
	}

	runGit(t, m.root, "checkout", "--quiet", "app.txt")
	runGit(t, m.root, "switch", "--quiet", memberBranch)
	m.open("claude-code")
	m.ready("build", "\nOutputs: notes", onBranch)
	m.at(memberBranch, work)
	wantFile(t, outbox, "notes\n")

	runGit(t, m.root, "switch", "--quiet", "main")
	runGit(t, m.root, "branch", "--quiet", "-D", memberBranch)
	m.open("claude-code")
	inputs := m.ready("build", "\nOutputs: notes", onBranch)
	m.at(memberBranch, m.head)
	has(t, inputs, map[string]any{"start_commits": []any{map[string]any{"path": m.root, "commit": m.head}}})
	if _, err := os.Stat(outbox); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the outbox has the notes of before: %v", err)
	}
}

const harnessAccess = "Check your git's sign-in for the harness, or ask an admin for access, then take it again."

// TestAMembersHarnessOverSSH has a private harness and a member whose git reads it over ssh alone.
func TestAMembersHarnessOverSSH(t *testing.T) {
	for _, hidden := range []bool{true, false} {
		t.Run(fmt.Sprintf("hidden is %v", hidden), func(t *testing.T) {
			m := newMemberProject(t)
			m.change = func(_, documents map[string]any) { documents["harness_hidden"] = hidden }
			served := tempDir(t)
			if err := os.MkdirAll(filepath.Join(served, "example-org"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(m.bare(m.harness), filepath.Join(served, m.harness+".git")); err != nil {
				t.Fatal(err)
			}
			overSSH(t, served)
			m.takes(1, "build", "notes")
			m.open("claude-code")
			m.ready("build", "\nOutputs: notes", onBranch)
		})
	}
}

// TestAMembersRunKeepsItsHarness has a harness that changes on its server during a run: the next
// workflow gets the commit that the first one had.
func TestAMembersRunKeepsItsHarness(t *testing.T) {
	m := newMemberProject(t)
	m.takes(1, "build", "notes")
	m.open("claude-code")
	m.ready("build", "\nOutputs: notes", onBranch)
	if err := os.Rename(m.bare(m.harness), m.bare(m.harness)+".old"); err != nil {
		t.Fatal(err)
	}
	m.git.Repository(t, m.harness, "main", map[string]string{"README.md": "no module any more\n"})
	m.takes(2, "verify", "notes")
	m.ready("verify", "\nOutputs: notes", onBranch)
}

// TestAMembersHarnessIsFixed has an admin who fixes the harness between two takes: the second one
// gets the fixed one. The first leaves the checkout alone, also in a run with no target version.
func TestAMembersHarnessIsFixed(t *testing.T) {
	m := newMemberProject(t)
	fixed, held := m.bare(m.harness), m.bare(m.harness)+".fixed"
	if err := os.Rename(fixed, held); err != nil {
		t.Fatal(err)
	}
	m.git.Repository(t, m.harness, "main", map[string]string{"qory-module.yaml": "apiVersion: qory.dev/v1alpha1\nname: flow\n",
		"skills/workflow-build/SKILL.md": workflowSkill("build"), "skills/workflow-explore/SKILL.md": workflowSkill("explore"), "skills/workflow-verify/SKILL.md": workflowSkill("verify")})
	// The run with no target version starts at it.
	m.colleague("main", "base.txt", "1\n")
	m.open("claude-code")
	for _, version := range []string{m.head, ""} {
		m.change = func(_, documents map[string]any) {
			if version == "" {
				delete(documents, "target_version")
			}
		}
		m.takes(1, "build", "notes")
		if text, failed := m.take(); !failed || !strings.HasPrefix(text, "Ask an admin to update the harness") {
			t.Fatalf("failed is %v: %s", failed, text)
		}
		m.at("main", m.head)
	}
	m.change = nil
	m.takes(1, "build", "notes")
	if err := errors.Join(os.Rename(fixed, fixed+".old"), os.Rename(held, fixed)); err != nil {
		t.Fatal(err)
	}
	m.open("claude-code")
	m.ready("build", "\nOutputs: notes", onBranch)
}

// sources is the folder of the clones of the harnesses.
func sources(t *testing.T) string {
	t.Helper()
	dir, err := source.CacheDir()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestAMembersSessionIsNotReady has a harness without the text for a session of a member, one
// without the workflow, and repositories that the member's git does not get.
func TestAMembersSessionIsNotReady(t *testing.T) {
	needsQory := func(versions string) func(*memberProject, map[string]any) {
		return func(m *memberProject, documents map[string]any) {
			release(m.t, "0.2.1")
			m.git.Repository(m.t, "example-org/base", "main", map[string]string{
				"stacks/software/qory-stack.yaml": "apiVersion: qory.dev/v1alpha1\nname: software\nqory: \"" + versions + "\"\nmodules: [{name: flow, source: {path: ../../flow}}]\nextending: {kinds: [skills]}\n",
				"flow/qory-module.yaml":           "apiVersion: qory.dev/v1alpha1\nname: flow\n"})
			documents["harness"] = map[string]any{"harness": map[string]any{"extends": map[string]any{"git": m.git.URL("example-org/base"), "ref": "main", "path": "stacks/software"}}}
		}
	}
	for name, tt := range map[string]struct {
		change func(*memberProject, map[string]any)
		text   string
	}{
		"no text": {func(m *memberProject, _ map[string]any) {
			m.git.Repository(m.t, "example-org/old", "main", map[string]string{"qory-module.yaml": "apiVersion: qory.dev/v1alpha1\nname: flow\n",
				"skills/workflow-build/SKILL.md": workflowSkill("build"), "skills/workflow-explore/SKILL.md": workflowSkill("explore"), "skills/workflow-verify/SKILL.md": workflowSkill("verify")})
			m.harness = "example-org/old"
		}, harnessOld},
		"no workflow": {func(_ *memberProject, documents map[string]any) { documents["workflow"] = "deploy" },
			"Ask an admin to fix the harness, then take it again:\n  It has no workflow deploy."},
		"no access": {func(m *memberProject, _ map[string]any) { m.harness = "example-org/gone" },
			harnessAccess},
		"no access to a harness that shows": {func(m *memberProject, documents map[string]any) {
			m.harness, documents["harness_hidden"] = "example-org/gone", false
		}, harnessAccess + "\n  https://" + proxygittest.Host + "/example-org/gone.git"},
		"a module of the harness that is no module": {func(m *memberProject, _ map[string]any) {
			m.git.Repository(m.t, "example-org/broken", "main", map[string]string{"README.md": "no module\n"})
			m.harness = "example-org/broken"
		}, "Ask an admin to fix the harness, then take it again:\n  the workspace's harness: the module flow has no qory-module.yaml and no .claude-plugin/plugin.json, and one of them defines the module's name"},
		"a harness without the branch": {func(_ *memberProject, documents map[string]any) {
			documents["harness_hidden"] = false
			documents["harness"] = map[string]any{"harness": map[string]any{"modules": []any{
				map[string]any{"name": "flow", "source": map[string]any{"git": "https://" + proxygittest.Host + "/example-org/flow.git", "ref": "gone"}}}}}
		}, "Ask an admin to fix the harness, then take it again:\n  https://" + proxygittest.Host + "/example-org/flow.git has no branch or tag gone"},
		"a harness for a newer qory":  {needsQory(">=0.3.0"), "Update qory, then take it again: the harness needs qory 0.3.0 or later."},
		"a harness for some versions": {needsQory(">=0.3.0 <0.4.0"), "Update qory, then take it again: the harness needs qory >=0.3.0 <0.4.0, and this is 0.2.1."},
		"a cache that qory cannot write": {func(m *memberProject, _ map[string]any) {
			writeFile(m.t, sources(m.t), "a file")
		}, "Check that qory can write its files, then try again: mkdir <sources>: not a directory"},
		"a read target on another host": {func(_ *memberProject, documents map[string]any) {
			documents["read_targets"] = []any{map[string]any{"collection": "R_2", "address": map[string]any{"system": "other.example.com", "path": "acme/api"}}}
		}, "Ask an admin to fix what runs of acme/app also read, then take it again:\n  The read target acme/api is on other.example.com, and the run's repositories are on " + proxygittest.Host + "."},
		"no access to a read target": {func(_ *memberProject, documents map[string]any) {
			documents["read_targets"] = []any{map[string]any{"collection": "R_2", "address": map[string]any{"system": proxygittest.Host, "path": "acme/gone"}}}
		}, "Check that your git can read this repository, then take it again:\n  https://" + proxygittest.Host + "/acme/gone"},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMemberProject(t)
			m.change = func(_, documents map[string]any) { tt.change(m, documents) }
			m.takes(1, "build", "notes")
			m.change = nil
			m.open("claude-code")
			text, failed := m.take()
			if text = strings.ReplaceAll(text, sources(t), "<sources>"); !failed || text != tt.text+stillYours {
				t.Errorf("failed is %v, and the text is %q, want %q", failed, text, tt.text+stillYours)
			}
			// Without the harness's checks nothing is sent.
			writeFile(t, briefToGet, "text")
			if out, err := run(t, "artifact", "push", "brief", briefToGet); err == nil {
				t.Errorf("the push passes: %s", out)
			}
			if n := len(m.Requests(http.MethodPost, runPath+"/artifacts")); n != 0 {
				t.Errorf("%d outputs are sent", n)
			}
		})
	}
}

// TestAMembersTakeIsSlow has a preparation that takes longer than a program waits: the take ends
// before, and get_result has the text.
func TestAMembersTakeIsSlow(t *testing.T) {
	m := newMemberProject(t)
	t.Cleanup(cmd.SetStartWait(time.Millisecond))
	m.takes(1, "build", "notes")
	m.open("claude-code")
	text, failed := m.p.call("take", take341)
	if failed || !strings.HasPrefix(text, stillPrepares) {
		t.Fatalf("failed is %v: %s", failed, text)
	}
	m.ready("build", "\nOutputs: notes", onBranch)
}

// TestAMembersSlowTakeFails has a preparation that fails after the take answered: the result of
// the job says that the work item is still the member's.
func TestAMembersSlowTakeFails(t *testing.T) {
	m := newMemberProject(t)
	t.Cleanup(cmd.SetStartWait(time.Millisecond))
	m.harness = "example-org/gone"
	m.takes(1, "build", "notes")
	m.open("claude-code")
	text, failed := m.p.call("take", take341)
	if failed || !strings.HasPrefix(text, stillPrepares) || strings.Contains(text, stillYours) {
		t.Fatalf("failed is %v: %s", failed, text)
	}
	for strings.HasPrefix(text, stillPrepares) {
		text, failed = m.p.call("get_result", `{}`)
	}
	if !failed || text != harnessAccess+stillYours {
		t.Errorf("failed is %v: %s", failed, text)
	}
}

// TestProgramsThatAreMissing has a computer without git and Node: nothing changes before the
// member has them.
func TestProgramsThatAreMissing(t *testing.T) {
	newCheckout(t)
	s, _ := memberServer(t)
	p := openProgram(t, s, "claude-code", "")
	t.Setenv("PATH", t.TempDir())
	p.fails("take", take341, "Install git and Node, then take it again.")
	if n := len(takes(t, s)); n != 0 {
		t.Errorf("%d takes are sent", n)
	}
}

// TestTheBaseComesInBeforeTheFirstWorkflow has the step between the switch and the harness: once
// in a run, again when it did not end, and with its commit as the start of the session.
func TestTheBaseComesInBeforeTheFirstWorkflow(t *testing.T) {
	m := newMemberProject(t)
	calls := 0
	merge := errors.New("closed")
	t.Cleanup(cmd.SetBringInBase(func(root, ref string) error {
		if calls++; root != m.root || ref != memberBranch {
			t.Errorf("the base goes to %s in %s", ref, root)
		}
		if merge == nil {
			writeFile(t, filepath.Join(root, "base.txt"), "base\n")
			m.pushed = []string{m.commitIn(root, memberBranch)}
		}
		return merge
	}))
	m.takes(1, "build", "notes")
	m.open("claude-code")
	if text, failed := m.take(); !failed || text != "closed"+stillYours {
		t.Fatalf("failed is %v: %s", failed, text)
	}
	merge = nil
	inputs := m.ready("build", "\nOutputs: notes", onBranch)
	m.at(memberBranch, m.pushed[0])
	has(t, inputs, map[string]any{"start_commits": []any{map[string]any{"path": m.root, "commit": m.pushed[0]}}})
	m.takes(1, "build", "notes")
	m.ready("build", "\nOutputs: notes", onBranch)
	m.takes(2, "explore", "notes")
	m.ready("explore", "\nOutputs: notes", onBranch)
	if calls != 2 {
		t.Errorf("the base came in %d times, want 2", calls)
	}
}

// TestASubmoduleThatMoved has a branch with another commit of a submodule: the member hears it
// before the work, once.
func TestASubmoduleThatMoved(t *testing.T) {
	m := newMemberProject(t)
	m.git.Repository(t, "acme/library", "main", map[string]string{"a.txt": "a\n"})
	runGit(t, m.root, "submodule", "--quiet", "add", m.git.URL("acme/library"), "library")
	m.head = m.commitIn(m.root, "main")
	runGit(t, m.root, "clone", "--quiet", m.bare("acme/library"), filepath.Join(m.root, ".git", "other"))
	next := filepath.Join(m.root, ".git", "other")
	writeFile(t, filepath.Join(next, "a.txt"), "b\n")
	runGit(t, next, "-c", "user.name=Example", "-c", "user.email=example@example.com", "commit", "--quiet", "-am", "next")
	runGit(t, next, "push", "--quiet", m.bare("acme/library"), "HEAD:main")
	moved := strings.TrimSpace(gitIn(t, next, "rev-parse", "HEAD"))
	runGit(t, m.root, "update-index", "--cacheinfo", "160000,"+moved+",library")
	runGit(t, m.root, "-c", "user.name=Example", "-c", "user.email=example@example.com", "commit", "--quiet", "-m", "library")
	runGit(t, m.root, "push", "--quiet", m.bare("acme/app"), "HEAD:refs/heads/"+memberBranch)
	m.pushed = []string{strings.TrimSpace(gitIn(t, m.root, "rev-parse", "HEAD"))}
	runGit(t, m.root, "reset", "--quiet", "--hard", m.head)

	m.takes(1, "build", "notes")
	m.open("claude-code")
	m.ready("build", "\nOutputs: notes", onBranch+"\nRun git submodule update first: library.")
	m.at(memberBranch, m.pushed[0])
	m.ready("build", "\nOutputs: notes", onBranch)
}

// TestAQoryIgnoreThatIsThere has a file in .qory that leaves out less than qory's: it stays,
// tracked or not, and still no commit has the outbox and the read targets.
func TestAQoryIgnoreThatIsThere(t *testing.T) {
	for _, tracked := range []bool{true, false} {
		t.Run(fmt.Sprintf("tracked is %v", tracked), func(t *testing.T) {
			m := newMemberProject(t)
			ignore := filepath.Join(m.root, ".qory", ".gitignore")
			if tracked {
				m.head = m.colleague("main", ".qory/.gitignore", "out/\n")
			} else {
				writeFile(t, ignore, "out/\n.gitignore\n")
			}
			want := map[bool]string{true: "out/\n", false: "out/\n.gitignore\n"}[tracked]
			m.takes(1, "build", "notes")
			m.open("claude-code")
			m.ready("build", "\nOutputs: notes", onBranch)
			wantFile(t, ignore, want)
			writeFile(t, filepath.Join(m.root, ".qory", "outbox", "notes", "notes.md"), "notes\n")
			writeFile(t, filepath.Join(m.root, ".qory", "repositories", "acme", "web", "index.html"), "web\n")
			if status := gitIn(t, m.root, "status", "--porcelain"); status != "" {
				t.Errorf("the status is %q", status)
			}
		})
	}
}

// TestAMembersReadTargetsStay has a file that the agent wrote in a read target, and a link in
// place of the folder of another: a new session keeps the first and follows no link.
func TestAMembersReadTargetsStay(t *testing.T) {
	m := newMemberProject(t)
	reads := []any{}
	for _, path := range []string{"acme/docs", "group/api"} {
		m.git.Repository(t, path, "main", map[string]string{"README.md": path + "\n"})
		reads = append(reads, map[string]any{"collection": path, "address": map[string]any{"system": proxygittest.Host, "path": path}})
	}
	m.change = func(_, documents map[string]any) { documents["read_targets"] = reads }
	outside := tempDir(t)
	writeFile(t, filepath.Join(outside, "api", "README.md"), "mine\n")
	folder := filepath.Join(m.root, ".qory", "repositories")
	if err := errors.Join(os.MkdirAll(folder, 0o755), os.Symlink(outside, filepath.Join(folder, "group"))); err != nil {
		t.Fatal(err)
	}
	m.takes(1, "build", "notes")
	m.open("claude-code")
	if text, failed := m.take(); !failed || !strings.Contains(text, "group") {
		t.Errorf("failed is %v: %s", failed, text)
	}
	wantFile(t, filepath.Join(outside, "api", "README.md"), "mine\n")
	if err := os.Remove(filepath.Join(folder, "group")); err != nil {
		t.Fatal(err)
	}
	m.ready("build", "\nOutputs: notes", onBranch)
	wantFile(t, filepath.Join(folder, "group", "api", "README.md"), "group/api\n")
	writeFile(t, filepath.Join(folder, "acme", "docs", "index.txt"), "an index\n")
	m.takes(2, "explore", "notes")
	m.ready("explore", "\nOutputs: notes", onBranch)
	wantFile(t, filepath.Join(folder, "acme", "docs", "index.txt"), "an index\n")
}

// needsRealHarness skips a test without a harness checkout at QORY_TEST_HARNESS, and puts a qory on
// the PATH, which its end check calls. Call it before the test changes its folder.
func needsRealHarness(t *testing.T) {
	t.Helper()
	if os.Getenv("QORY_TEST_HARNESS") == "" {
		t.Skip("QORY_TEST_HARNESS=<a harness checkout> runs it")
	}
	needsNode(t)
	own := tempDir(t)
	if out, err := exec.Command("go", "build", "-o", filepath.Join(own, "qory"), "..").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Setenv("PATH", own+string(filepath.ListSeparator)+os.Getenv("PATH"))
}

// realHarness has the documents name the harness checkout of [needsRealHarness].
func (m *memberProject) realHarness() {
	m.t.Helper()
	runGit(m.t, m.git.Root, "clone", "--quiet", "--bare", "--depth=1", "file://"+os.Getenv("QORY_TEST_HARNESS"), m.bare("example-org/harness"))
	ref := strings.TrimSpace(gitIn(m.t, m.bare("example-org/harness"), "branch", "--show-current"))
	m.change = func(_, documents map[string]any) {
		documents["harness"] = map[string]any{"harness": map[string]any{"extends": map[string]any{"git": m.git.URL("example-org/harness"), "ref": ref, "path": "stacks/software"}}}
	}
}

// TestTheRealHarness composes the harness checkout at QORY_TEST_HARNESS, and runs its checks
// script against the inputs that qory wrote. It is skipped without it and without Node.
func TestTheRealHarness(t *testing.T) {
	needsRealHarness(t)
	m := newMemberProject(t)
	m.realHarness()
	m.takes(1, "implement-plan", "pull-request")
	t.Cleanup(cmd.SetMemberPusher(cmd.TestPusher{
		CommitLeft: func(string, string) error { return nil },
		Push:       func(string, string) (string, error) { return "", nil },
	}))
	m.open("claude-code")
	start := time.Now()
	text, failed := m.take()
	t.Logf("the first take: %v\n%s", time.Since(start), text)
	if failed {
		t.Fatal("no session with the harness at QORY_TEST_HARNESS: it needs the skill working-in-a-member-session")
	}
	start = time.Now()
	m.take()
	t.Logf("the second take: %v", time.Since(start))
	// The script gives the qory that it calls the run and the session from the inputs of the home.
	bin := tempDir(t)
	calls := filepath.Join(bin, "calls")
	writeFile(t, filepath.Join(bin, "qory"), "#!/bin/sh\necho \"$QORY_RUN_ID $QORY_SESSION $1\" >> '"+calls+"'\nexit 1\n")
	if err := errors.Join(os.Chmod(filepath.Join(bin, "qory"), 0o755), os.MkdirAll(filepath.Join(m.root, ".qory", "artifacts"), 0o755)); err != nil {
		t.Fatal(err)
	}
	c := exec.Command("node", filepath.Join(m.cache(), "home", "skills", "running-a-workflow", "checks.cjs"), "resume")
	c.Dir = m.root
	c.Env = append(os.Environ(), "PATH="+bin+string(filepath.ListSeparator)+os.Getenv("PATH"))
	out, _ := c.CombinedOutput()
	b, _ := os.ReadFile(calls)
	if !strings.HasPrefix(string(b), takenRun+" 1 ") {
		t.Errorf("the script calls qory with %q, want the run and the session\n%s", b, out)
	}
	// The end check finds a broken output, and ends the run at its third try.
	writeFile(t, filepath.Join(m.root, ".qory", "outbox", "pull-request", "pull-request.json"), "{")
	// Before each check, qory asks with no push whether the run goes on.
	m.Reply(http.MethodPost, runPath+"/pushed-commits", ok(400, `{"error":"invalid_request","names":["repositories"]}`))
	m.Reply(http.MethodPost, runPath+"/end", ok(204, ""))
	for range 3 {
		if text, failed = m.p.call("done", `{}`); failed {
			t.Fatal(text)
		}
		for text = stillPrepares; strings.HasPrefix(text, stillPrepares); {
			text, failed = m.p.call("get_result", `{}`)
		}
		t.Logf("failed is %v: %s", failed, text)
	}
	if ends := m.Requests(http.MethodPost, runPath+"/end"); failed || len(ends) != 1 {
		t.Errorf("%d ends", len(ends))
	}
}

// TestTheReviewersOfAMembersWorkflow has a harness in the documents whose workflow names a role
// and an agent: the inputs have the agents.
func TestTheReviewersOfAMembersWorkflow(t *testing.T) {
	m := newMemberProject(t)
	m.takes(1, "build", "notes")
	m.open("claude-code")
	has(t, m.ready("build", "\nOutputs: notes", onBranch), map[string]any{"workflow": map[string]any{"judges": true, "name": "build", "module": "flow"}})
	m.change = func(_, documents map[string]any) {
		documents["harness"] = map[string]any{"harness": map[string]any{
			"modules":   []any{map[string]any{"name": "flow", "source": map[string]any{"git": m.git.URL(m.harness), "ref": "main"}}},
			"bind":      map[string]any{"agents": map[string]any{"lead": "checker"}},
			"workflows": map[string]any{"build": map[string]any{"name": "Build", "access": "write", "reviewers": []any{"lead"}}},
		}}
	}
	m.takes(1, "build", "notes")
	has(t, m.ready("build", "\nOutputs: notes", onBranch), map[string]any{"workflow": map[string]any{
		"judges": true, "module": "flow", "name": "build", "reviewers": []string{"checker"},
	}})
}
