//go:build !windows

package codereview

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

const testKey = `sk-test/key&with\odd*chars`

// fakePodman records its arguments and the content of the mounted copy, and
// then plays the agent as FAKE_MODE tells it.
const fakePodman = `#!/usr/bin/env bash
printf '%s\n' "$@" > "$FAKE_DIR/args"
src='' out=''
for arg in "$@"; do
  case $arg in
    *:/src|*:/src:*) src=${arg%%:/src*} ;;
    *:/out|*:/out:*) out=${arg%%:/out*} ;;
  esac
done
prompt=$(cat "$out/prompt.md")
step=single
case $prompt in
  *'Step: plan'*) step=plan ;;
  *'Step: area'*) step=area-$(printf '%s\n' "$prompt" | sed -n 's/^Step: area \([0-9]*\).*/\1/p') ;;
  *'Step: summary'*) step=summary ;;
esac
printf '%s\n' "$step" >> "$FAKE_DIR/steps"
printf '%s\n' "$prompt" > "$FAKE_DIR/prompt-$step"
printf '%s\n' "$src" > "$FAKE_DIR/src"
printf '%s\n' "$src" > "$FAKE_DIR/src-$step"
if [ "$step" = summary ]; then cp -R "$out/areas" "$FAKE_DIR/areas"; fi
ls -A "$src" > "$FAKE_DIR/files"
git -C "$src" log --all --format=%s > "$FAKE_DIR/log"
case ${FAKE_MODE:-ok}/$step in
  hang/area-*) echo $$ > "$FAKE_DIR/pid-$step"; exec sleep 60 ;;
  noareas/plan) echo 'nothing to do'; exit ;;
  badplan/plan) echo 'check one' > "$out/area-1.md"; exit 1 ;;
  emptyplan/plan) exit 1 ;;
  link/plan) ln -s "$FAKE_DIR/host-secret" "$out/area-1.md"; echo 'check two' > "$out/area-2.md"; echo planned; exit ;;
  many/plan) for i in 1 2 3 4 5 6 7; do echo "check $i" > "$out/area-$i.md"; done; echo planned; exit ;;
  */plan) echo 'check one' > "$out/area-1.md"; echo 'check two' > "$out/area-2.md"; echo "planned $LLM_API_KEY"; exit ;;
  badarea/area-2) echo 'half of two' > "$out/findings.md"; exit 1 ;;
  */area-*) echo "finding of $step $LLM_API_KEY" | tee "$out/findings.md"; exit ;;
  */summary) echo 'the summary'; exit ;;
esac
case ${FAKE_MODE:-ok} in
  ok) echo 'the review' ;;
  fail) echo '1. half a finding' > "$out/findings.md"; echo 'Error: max iterations' >&2; exit 1 ;;
  empty) ;;
  leak) echo "out $LLM_API_KEY"; echo "err $LLM_API_KEY" >&2; echo "file $LLM_API_KEY" > "$out/findings.md" ;;
  leakfail) echo "out $LLM_API_KEY"; echo "err $LLM_API_KEY" >&2; echo "file $LLM_API_KEY" > "$out/findings.md"; exit 1 ;;
esac
`

type fixture struct {
	t                *testing.T
	repo, fake, out  string
	env              []string
	base, head, last string
}

type result struct {
	code           int
	stdout, stderr string
}

// newFixture creates a repository with three commits: base, head and last.
// The branch "later" points to last, and HEAD is at head.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	f := &fixture{
		t:    t,
		repo: filepath.Join(dir, "project"),
		fake: filepath.Join(dir, "fake"),
		out:  filepath.Join(dir, "out"),
	}
	bin := filepath.Join(dir, "bin")
	for _, d := range []string{f.repo, f.fake, bin} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(bin, "podman"), []byte(fakePodman), 0o755); err != nil {
		t.Fatal(err)
	}
	f.env = append(os.Environ(),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"FAKE_DIR="+f.fake,
		"TMPDIR="+dir,
		"LLM_API_KEY="+testKey,
		"LLM_MODEL=test-model",
		"LLM_BASE_URL=http://127.0.0.1:1/v1",
		"GIT_CONFIG_GLOBAL=/dev/null",
	)

	f.git("init", "-q", "-b", "main")
	f.write(".gitignore", "private.txt\n")
	f.base = f.commit("base")
	f.git("checkout", "-q", "-b", "feature")
	f.write("changed.txt", "new\n")
	f.head = f.commit("head")
	f.git("checkout", "-q", "-b", "later")
	f.write("later.txt", "later\n")
	f.last = f.commit("last")
	f.git("checkout", "-q", "feature")
	f.write("private.txt", "private\n")
	return f
}

func (f *fixture) git(args ...string) string {
	f.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", f.repo}, args...)...)
	cmd.Env = f.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		f.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (f *fixture) commit(message string) string {
	f.t.Helper()
	f.git("add", "-A")
	f.git("-c", "user.name=Test", "-c", "user.email=test@example.com",
		"-c", "commit.gpgsign=false", "commit", "-q", "-m", message)
	return f.git("rev-parse", "HEAD")
}

func (f *fixture) write(name, content string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.repo, name), []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) run(extraEnv []string, args ...string) result {
	f.t.Helper()
	script, err := filepath.Abs("review.sh")
	if err != nil {
		f.t.Fatal(err)
	}
	args = append([]string{script, "--repo", f.repo, "--out", f.out}, args...)
	cmd := exec.Command("/bin/bash", args...)
	cmd.Env = append(append([]string{}, f.env...), extraEnv...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		f.t.Fatal(err)
	}
	return result{cmd.ProcessState.ExitCode(), stdout.String(), stderr.String()}
}

func (f *fixture) read(path string) string {
	f.t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		f.t.Fatal(err)
	}
	return string(content)
}

func (f *fixture) podmanCalled() bool {
	_, err := os.Stat(filepath.Join(f.fake, "args"))
	return err == nil
}

func wantCode(t *testing.T, r result, want int) {
	t.Helper()
	if r.code != want {
		t.Fatalf("exit code %d, want %d\nstdout: %s\nstderr: %s", r.code, want, r.stdout, r.stderr)
	}
}

func wantContains(t *testing.T, what, text, want string) {
	t.Helper()
	if !strings.Contains(text, want) {
		t.Errorf("%s doesn't contain %q:\n%s", what, want, text)
	}
}

func TestReview_Success(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	r := f.run(nil)
	wantCode(t, r, 0)
	path := strings.TrimSuffix(r.stdout, "\n")
	if strings.Contains(path, "\n") || !filepath.IsAbs(path) {
		t.Fatalf("stdout is not one absolute path: %q", r.stdout)
	}
	if got := f.read(path); got != "the review\n" {
		t.Errorf("review.md = %q", got)
	}
	args := f.read(filepath.Join(f.fake, "args"))
	for _, want := range []string{"--rm", "--init", "--cap-drop=all",
		"--security-opt=no-new-privileges", "--timeout", "tarvik", "ask", "--trace"} {
		wantContains(t, "podman arguments", args, want+"\n")
	}
}

func TestReview_CopyIsIsolated(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	refs, status := f.git("show-ref"), f.git("status", "--porcelain")
	wantCode(t, f.run(nil), 0)

	src := strings.TrimSpace(f.read(filepath.Join(f.fake, "src")))
	if src == "" || src == f.repo {
		t.Errorf("mounted directory is %q", src)
	}
	files := f.read(filepath.Join(f.fake, "files"))
	wantContains(t, "copy", files, "changed.txt")
	for _, name := range []string{"private.txt", "later.txt"} {
		if strings.Contains(files, name) {
			t.Errorf("the copy contains %s", name)
		}
	}
	if log := f.read(filepath.Join(f.fake, "log")); log != "head\nbase\n" {
		t.Errorf("history of the copy = %q", log)
	}
	if got := f.git("show-ref"); got != refs {
		t.Errorf("refs changed:\n%s", got)
	}
	if got := f.git("status", "--porcelain"); got != status {
		t.Errorf("status changed: %s", got)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Errorf("the copy still exists: %v", err)
	}
}

func TestReview_Prompt(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	task := filepath.Join(f.fake, "task.md")
	if err := os.WriteFile(task, []byte("Rule 21 was relaxed.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The base moved on: only the changes of the branch count.
	f.git("checkout", "-q", "main")
	f.write("other.txt", "other\n")
	f.commit("main moved")
	f.git("checkout", "-q", "feature")

	wantCode(t, f.run(nil, "--task", task), 0)
	prompt := f.read(filepath.Join(f.out, "prompt.md"))
	for _, want := range []string{"git diff " + f.base + "..." + f.head, "changed.txt",
		"Notes from the caller", "Rule 21 was relaxed."} {
		wantContains(t, "prompt", prompt, want)
	}
	if strings.Contains(prompt, "other.txt") {
		t.Error("the prompt has a change from the base branch")
	}
	// Agents stop their own test programs by name. If the task were on the
	// command line, the name of a changed file could match the agent itself.
	args := f.read(filepath.Join(f.fake, "args"))
	for _, name := range []string{"changed.txt", "Rule 21"} {
		if strings.Contains(args, name) {
			t.Errorf("the command line of the agent contains %q", name)
		}
	}
	wantContains(t, "podman arguments", args, "/out/prompt.md")
}

func TestReview_KeyNotOnCommandLine(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	wantCode(t, f.run(nil), 0)
	args := f.read(filepath.Join(f.fake, "args"))
	if strings.Contains(args, testKey) {
		t.Error("the key is on the command line")
	}
	wantContains(t, "podman arguments", args, "LLM_API_KEY\n")
}

func TestReview_KeyRemovedFromResults(t *testing.T) {
	t.Parallel()
	for mode, code := range map[string]int{"leak": 0, "leakfail": 1} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			r := f.run([]string{"FAKE_MODE=" + mode})
			wantCode(t, r, code)
			for _, name := range []string{"review.md", "findings.md", "trace.log"} {
				content := f.read(filepath.Join(f.out, name))
				if strings.Contains(content, testKey) {
					t.Errorf("%s contains the key", name)
				}
				wantContains(t, name, content, "[key]")
			}
			if strings.Contains(r.stdout+r.stderr, testKey) {
				t.Error("the output contains the key")
			}
		})
	}
}

func TestReview_Incomplete(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"fail", "empty"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			r := f.run([]string{"FAKE_MODE=" + mode})
			wantCode(t, r, 1)
			if r.stdout != "" {
				t.Errorf("stdout = %q", r.stdout)
			}
			wantContains(t, "stderr", r.stderr, "review incomplete")
			if mode == "fail" {
				wantContains(t, "stderr", r.stderr, filepath.Join(f.out, "findings.md"))
				wantContains(t, "findings.md", f.read(filepath.Join(f.out, "findings.md")), "half a finding")
			}
		})
	}
}

func TestReview_DirtyTree(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.write("changed.txt", "edited\n")
	r := f.run(nil)
	wantCode(t, r, 0)
	wantContains(t, "stderr", r.stderr, "uncommitted changes are not reviewed")
}

func TestReview_NoChanges(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	r := f.run(nil, "--base", "feature")
	wantCode(t, r, 2)
	wantContains(t, "stderr", r.stderr, "no changes")
	if f.podmanCalled() {
		t.Error("podman was called")
	}
}

func TestReview_EnvFile(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	file := filepath.Join(f.fake, "llm.env")
	content := "export LLM_MODEL=\"from file\"\nLLM_API_KEY='file key'\n"
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	wantCode(t, f.run([]string{"FAKE_MODE=leak"}, "--env-file", file), 0)
	if got := f.read(filepath.Join(f.out, "review.md")); got != "out [key]\n" {
		t.Errorf("review.md = %q", got)
	}
}

func TestReview_BadSettings(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		env  []string
		args []string
		want string
	}{
		{"unknown option", nil, []string{"--nope"}, "--nope"},
		{"option without value", nil, []string{"--base"}, "--base"},
		{"unknown base", nil, []string{"--base", "nope"}, "nope"},
		{"unknown head", nil, []string{"--head", "nope"}, "nope"},
		{"missing task file", nil, []string{"--task", "/nonexistent/task.md"}, "/nonexistent/task.md"},
		{"missing env file", nil, []string{"--env-file", "/nonexistent/llm.env"}, "/nonexistent/llm.env"},
		{"no model", []string{"LLM_MODEL="}, nil, "LLM_MODEL"},
		{"no key", []string{"LLM_API_KEY="}, nil, "LLM_API_KEY"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			r := f.run(tt.env, tt.args...)
			wantCode(t, r, 2)
			wantContains(t, "stderr", r.stderr, tt.want)
			if f.podmanCalled() {
				t.Error("podman was called")
			}
		})
	}
}

func TestConfig_Limits(t *testing.T) {
	t.Parallel()
	content, err := os.ReadFile("config/agent-config.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Tools struct {
			Allowed   []string
			Workspace string
			Exec      struct {
				Timeout   int
				MaxOutput int `yaml:"max_output"`
			}
		}
		Loop struct {
			MaxIterations  int `yaml:"max_iterations"`
			MaxResultBytes int `yaml:"max_result_bytes"`
		}
	}
	if err := yaml.Unmarshal(content, &cfg); err != nil {
		t.Fatal(err)
	}
	if want := []string{"exec", "read_file"}; !slices.Equal(cfg.Tools.Allowed, want) {
		t.Errorf("allowed tools = %v, want %v", cfg.Tools.Allowed, want)
	}
	if cfg.Tools.Workspace != "/src" {
		t.Errorf("workspace = %q", cfg.Tools.Workspace)
	}
	got := []int{cfg.Tools.Exec.Timeout, cfg.Tools.Exec.MaxOutput, cfg.Loop.MaxIterations, cfg.Loop.MaxResultBytes}
	if want := []int{600, 60000, 250, 65536}; !slices.Equal(got, want) {
		t.Errorf("limits = %v, want %v", got, want)
	}
}

func (f *fixture) steps() []string {
	f.t.Helper()
	steps := strings.Fields(f.read(filepath.Join(f.fake, "steps")))
	slices.Sort(steps)
	return steps
}

func TestDeep_Success(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	task := filepath.Join(f.fake, "task.md")
	if err := os.WriteFile(task, []byte("Rule 21 was relaxed.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := f.run(nil, "--deep", "--task", task)
	wantCode(t, r, 0)
	if got, want := f.steps(), []string{"area-1", "area-2", "plan", "summary"}; !slices.Equal(got, want) {
		t.Fatalf("steps = %v, want %v", got, want)
	}
	if got := f.read(strings.TrimSpace(r.stdout)); got != "the summary\n" {
		t.Errorf("review = %q", got)
	}

	// Each area gets its own task, the common facts and its own copy.
	one := f.read(filepath.Join(f.fake, "prompt-area-1"))
	for _, want := range []string{"check one", "Rule 21 was relaxed.", f.base + "..." + f.head} {
		wantContains(t, "prompt of area 1", one, want)
	}
	if strings.Contains(one, "check two") {
		t.Error("area 1 got the task of area 2")
	}
	copies := map[string]bool{}
	for _, step := range []string{"plan", "area-1", "area-2", "summary"} {
		src := strings.TrimSpace(f.read(filepath.Join(f.fake, "src-"+step)))
		copies[src] = true
		if _, err := os.Stat(src); !os.IsNotExist(err) {
			t.Errorf("copy of %s still exists: %v", step, err)
		}
	}
	if len(copies) != 4 {
		t.Errorf("the four steps used %d copies", len(copies))
	}
	for area, want := range map[string]string{"area-1.md": "finding of area-1", "area-2.md": "finding of area-2"} {
		wantContains(t, area, f.read(filepath.Join(f.fake, "areas", area)), want)
	}
	wantContains(t, "findings.md", f.read(filepath.Join(f.out, "findings.md")), "finding of area-2")
}

func TestDeep_KeyRemovedFromResults(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	wantCode(t, f.run(nil, "--deep"), 0)
	files := 0
	for _, dir := range []string{f.out, filepath.Join(f.fake, "areas")} {
		err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			files++
			if strings.Contains(f.read(path), testKey) {
				t.Errorf("%s contains the key", path)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if files < 10 {
		t.Errorf("checked only %d files", files)
	}
}

func TestDeep_AreaFails(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	r := f.run([]string{"FAKE_MODE=badarea"}, "--deep")
	wantCode(t, r, 1)
	if r.stdout != "" {
		t.Errorf("stdout = %q", r.stdout)
	}
	wantContains(t, "stderr", r.stderr, "area 2 is incomplete")
	wantContains(t, "stderr", r.stderr, filepath.Join(f.out, "review.md"))
	if got := f.read(filepath.Join(f.out, "review.md")); got != "the summary\n" {
		t.Errorf("review = %q", got)
	}
	two := f.read(filepath.Join(f.fake, "areas", "area-2.md"))
	wantContains(t, "area 2", two, "incomplete")
	wantContains(t, "area 2", two, "half of two")
}

func TestDeep_NoAreas(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	r := f.run([]string{"FAKE_MODE=noareas"}, "--deep")
	wantCode(t, r, 1)
	wantContains(t, "stderr", r.stderr, "no areas")
	if got := f.steps(); !slices.Equal(got, []string{"plan"}) {
		t.Errorf("steps = %v", got)
	}
}

// The planner may run out of rounds after it wrote areas.
func TestDeep_PlanFails(t *testing.T) {
	t.Parallel()
	for mode, want := range map[string][]string{
		"badplan":   {"area-1", "plan", "summary"},
		"emptyplan": {"plan"},
	} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			r := f.run([]string{"FAKE_MODE=" + mode}, "--deep")
			wantCode(t, r, 1)
			if r.stdout != "" {
				t.Errorf("stdout = %q", r.stdout)
			}
			wantContains(t, "stderr", r.stderr, "the plan is incomplete")
			if got := f.steps(); !slices.Equal(got, want) {
				t.Errorf("steps = %v, want %v", got, want)
			}
		})
	}
}

func TestDeep_AtMostFiveAreas(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	r := f.run([]string{"FAKE_MODE=many"}, "--deep")
	wantCode(t, r, 0)
	if got := f.steps(); len(got) != 7 {
		t.Errorf("steps = %v, want plan, five areas and summary", got)
	}
	wantContains(t, "stderr", r.stderr, "more than 5 areas")
}

// The agent can write links into /out. The script must not follow them,
// because it reads the files outside of the container.
func TestDeep_IgnoresLinks(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if err := os.WriteFile(filepath.Join(f.fake, "host-secret"), []byte("host secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wantCode(t, f.run([]string{"FAKE_MODE=link"}, "--deep"), 0)
	if got := f.steps(); !slices.Equal(got, []string{"area-2", "plan", "summary"}) {
		t.Errorf("steps = %v", got)
	}
	for _, step := range []string{"area-2", "summary"} {
		if strings.Contains(f.read(filepath.Join(f.fake, "prompt-"+step)), "host secret") {
			t.Errorf("the prompt of %s has the content of a file of the host", step)
		}
	}
}

func TestDeep_StopsAllAgents(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	script, err := filepath.Abs("review.sh")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/bash", script, "--repo", f.repo, "--out", f.out, "--deep")
	cmd.Env = append(append([]string{}, f.env...), "FAKE_MODE=hang")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pidFiles := []string{filepath.Join(f.fake, "pid-area-1"), filepath.Join(f.fake, "pid-area-2")}
	waitFor(t, "both agents to start", func() bool {
		for _, file := range pidFiles {
			if content, err := os.ReadFile(file); err != nil || len(content) == 0 {
				return false
			}
		}
		return true
	})
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("the script doesn't stop")
	}
	if code := cmd.ProcessState.ExitCode(); code != 143 {
		t.Errorf("exit code = %d, want 143", code)
	}
	for _, file := range pidFiles {
		pid, err := strconv.Atoi(strings.TrimSpace(f.read(file)))
		if err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the agent to stop", func() bool { return syscall.Kill(pid, 0) != nil })
	}
	src := strings.TrimSpace(f.read(filepath.Join(f.fake, "src-area-1")))
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Errorf("the copy still exists: %v", err)
	}
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("waited too long for %s", what)
		}
	}
}
