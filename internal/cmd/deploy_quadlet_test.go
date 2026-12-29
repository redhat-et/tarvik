package cmd

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/redhat-et/tarvik/pkg/manifest"
)

const annaManifest = "../../testdata/manifest/quadlet/finance-anna.yaml"

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func anna(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(annaManifest)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestValidateDeployFlags(t *testing.T) {
	secret := []string{"LLM_API_KEY=do-not-show-me"}
	tests := []struct {
		name, target, output, root string
		secrets                    []string
		want                       string // empty: valid
	}{
		{"default", "kubernetes", "", "", secret, ""},
		{"short form", "k8s", "", "", nil, ""},
		{"quadlet", "quadlet", "out", "/srv/x", nil, ""},
		{"unknown target", "docker", "", "", nil, "--target"},
		{"no output", "quadlet", "", "", nil, "--output"},
		{"secret value", "quadlet", "out", "", secret, "--secret"},
		{"config root", "kubernetes", "", "/srv/x", nil, "--config-root"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateDeployFlags(tt.target, tt.output, manifest.QuadletOptions{ConfigRoot: tt.root}, tt.secrets)
			if tt.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
			if strings.Contains(err.Error(), "do-not-show-me") {
				t.Error("error shows the secret")
			}
		})
	}
}

func TestLoadManifests(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"b.yaml": anna(t), "finance/anna.yml": anna(t), "README.md": "text", ".git/x.yaml": "broken: [",
	})
	sources, err := loadManifests(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, s := range sources {
		paths = append(paths, s.Path)
	}
	want := []string{filepath.Join(dir, "b.yaml"), filepath.Join(dir, "finance/anna.yml")}
	if !slices.Equal(paths, want) {
		t.Errorf("paths = %v, want %v", paths, want)
	}

	if sources, err = loadManifests(annaManifest, ""); err != nil || len(sources) != 1 {
		t.Errorf("one file: %d manifests, error %v", len(sources), err)
	}
	if _, err = loadManifests(t.TempDir(), ""); err == nil || !strings.Contains(err.Error(), "no manifests") {
		t.Errorf("empty folder: error = %v", err)
	}
	if _, err = loadManifests(filepath.Join(dir, "missing"), ""); err == nil {
		t.Error("missing path: no error")
	}

	writeFiles(t, dir, map[string]string{"x.yaml": "broken: [", "y.yaml": "kind: other\n"})
	_, err = loadManifests(dir, "")
	if err == nil || !strings.Contains(err.Error(), "x.yaml") || !strings.Contains(err.Error(), "y.yaml") {
		t.Errorf("two broken files: error = %v", err)
	}
}

func TestDeployQuadlets_Writes(t *testing.T) {
	t.Setenv("LLM_API_KEY", "do-not-write-me")
	out := filepath.Join(t.TempDir(), "quadlets")
	var log bytes.Buffer
	if err := deployQuadlets(annaManifest, out, manifest.QuadletOptions{}, &log); err != nil {
		t.Fatal(err)
	}

	var files []string
	err := filepath.WalkDir(out, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(out, path)
		files = append(files, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Mode().Perm() != 0o644 {
			t.Errorf("%s has mode %v", rel, info.Mode())
		}
		content, err := os.ReadFile(path)
		if strings.Contains(string(content), "do-not-write-me") {
			t.Errorf("%s has the secret value", rel)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"finance-anna/agent-config.yaml", "finance-anna/system-prompt.txt",
		"finance-anna.container", "tarvik.network"}
	slices.Sort(files)
	slices.Sort(want)
	if !slices.Equal(files, want) {
		t.Errorf("files = %v, want %v", files, want)
	}
	if !strings.Contains(log.String(), "finance-llm-key") || strings.Contains(log.String(), "do-not-write-me") {
		t.Errorf("log = %s", log.String())
	}
}

func TestDeployQuadlets_NothingOnError(t *testing.T) {
	dir, out := t.TempDir(), filepath.Join(t.TempDir(), "quadlets")
	writeFiles(t, dir, map[string]string{"a.yaml": anna(t),
		"b.yaml": strings.Replace(anna(t), "name: finance-anna", "name: Bad Name", 1)})
	if err := deployQuadlets(dir, out, manifest.QuadletOptions{}, &bytes.Buffer{}); err == nil {
		t.Fatal("no error")
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Errorf("output folder exists: %v", err)
	}
}

func TestDeployQuadlets_Leftover(t *testing.T) {
	out := t.TempDir()
	writeFiles(t, out, map[string]string{"hr-bob.container": "old", "README.md": "text",
		"hr-eve/system-prompt.txt": "old", "docs/x.md": "text"})
	var log bytes.Buffer
	if err := deployQuadlets(annaManifest, out, manifest.QuadletOptions{}, &log); err != nil {
		t.Fatal(err)
	}
	if content, _ := os.ReadFile(filepath.Join(out, "hr-bob.container")); string(content) != "old" {
		t.Error("the leftover unit was changed")
	}
	for _, want := range []string{"hr-bob.container", "hr-eve/"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("log doesn't name %s: %s", want, log.String())
		}
	}
	for _, name := range []string{"finance-anna", "README.md", "docs"} {
		if strings.Contains(log.String(), name) {
			t.Errorf("log names %s: %s", name, log.String())
		}
	}
}

func TestDeployKubernetes_Folder(t *testing.T) {
	err := deployKubernetes(t.TempDir(), "", nil)
	if err == nil || !strings.Contains(err.Error(), "must be a file") {
		t.Errorf("error = %v", err)
	}
}

func TestLoadManifests_NothingIsSkippedSilently(t *testing.T) {
	real, dir := t.TempDir(), t.TempDir()
	writeFiles(t, real, map[string]string{"anna.yaml": anna(t)})
	writeFiles(t, dir, map[string]string{"a.YAML": anna(t)})

	sources, err := loadManifests(dir, "")
	if err != nil || len(sources) != 1 {
		t.Errorf("upper case extension: %d manifests, error %v", len(sources), err)
	}

	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if sources, err = loadManifests(link, ""); err != nil || len(sources) != 1 {
		t.Errorf("link to a folder: %d manifests, error %v", len(sources), err)
	}

	if err := os.Symlink(real, filepath.Join(dir, "finance")); err != nil {
		t.Fatal(err)
	}
	if _, err = loadManifests(dir, ""); err == nil || !strings.Contains(err.Error(), "finance") {
		t.Errorf("link in the folder: error = %v", err)
	}
}

func TestDeployQuadlets_OutputInManifestFolder(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"anna.yaml": anna(t)})
	for range 2 {
		if err := deployQuadlets(dir, filepath.Join(dir, "quadlets"), manifest.QuadletOptions{}, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
	}
	err := deployQuadlets(dir, dir, manifest.QuadletOptions{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "--output") {
		t.Errorf("same folder: error = %v", err)
	}
}

func TestValidateDeployFlags_IdentityOnlyForQuadlets(t *testing.T) {
	for flag, id := range map[string]manifest.IdentityOptions{
		"--trust-domain":     {TrustDomain: "x"},
		"--svid-audience":    {Audience: "x"},
		"--spire-socket-dir": {SocketDir: "/x"},
		"--spire-parent-id":  {ParentID: "x"},
	} {
		err := validateDeployFlags("kubernetes", "", manifest.QuadletOptions{Identity: id}, nil)
		if err == nil || !strings.Contains(err.Error(), flag) {
			t.Errorf("error = %v, want one about %s", err, flag)
		}
	}
}

// The generated config must give the runtime the identity: a wrong key would
// be ignored, and the agent would fail only on the server.
func TestDeployQuadlets_IdentityIsReadBack(t *testing.T) {
	dir, out := t.TempDir(), t.TempDir()
	withID := strings.Replace(anna(t), "mcp\n", "mcp\n      auth: spiffe\n", 1) +
		"  identity: {user: anna, capabilities: [finance]}\n"
	writeFiles(t, dir, map[string]string{"anna.yaml": withID})
	opts := manifest.QuadletOptions{Identity: manifest.IdentityOptions{
		TrustDomain: "lean.example", Audience: "https://issuer", SocketDir: "/srv/spire"}}
	if err := deployQuadlets(dir, out, opts, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadAgentConfig(filepath.Join(out, "finance-anna"))
	if err != nil {
		t.Fatal(err)
	}
	if want := (IdentityCfg{Socket: "unix:///run/spire/agent.sock", Audience: "https://issuer"}); cfg.Identity != want {
		t.Errorf("identity = %+v, want %+v", cfg.Identity, want)
	}
	if cfg.Tools.MCP[0].Auth != "spiffe" {
		t.Errorf("auth = %q", cfg.Tools.MCP[0].Auth)
	}

	// Without identities, old files with rights must not stay unnoticed.
	writeFiles(t, dir, map[string]string{"anna.yaml": anna(t)})
	var log bytes.Buffer
	if err := deployQuadlets(dir, out, manifest.QuadletOptions{}, &log); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), "identity/") {
		t.Errorf("no message about the old identity files:\n%s", log.String())
	}
}
