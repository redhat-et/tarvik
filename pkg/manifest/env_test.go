package manifest

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestParse_Env(t *testing.T) {
	m, err := Parse([]byte(`metadata: {name: a}
spec:
  base: {image: i}
  prompt: {text: hi}
  env:
    LLM_MODEL: my-model
    LLM_MAX_TOKENS: 4096
    DEBUG: true
`))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"LLM_MODEL": "my-model", "LLM_MAX_TOKENS": "4096", "DEBUG": "true",
	} {
		if got := m.Spec.Env[name]; got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

func TestValidateEnv_Rejects(t *testing.T) {
	secrets := []SecretDecl{{Name: "LLM_MODEL", Required: true}}
	tests := map[string]struct{ name, value, want string }{
		"bad name":         {"LLM-MODEL", "x", "not a valid environment variable"},
		"line break":       {"A", "x\nPodmanArgs=--privileged", "control characters"},
		"null byte":        {"A", "x\x00", "control characters"},
		"invalid UTF-8":    {"A", "x\xff", "UTF-8"},
		"empty":            {"LLM_BASE_URL", "", "has no value"},
		"also a secret":    {"LLM_MODEL", "x", "both spec.env and spec.secrets"},
		"API key":          {"LLM_API_KEY", "hunter2", "spec.secrets"},
		"token":            {"GITHUB_TOKEN", "hunter2", "spec.secrets"},
		"plain password":   {"PASSWORD", "hunter2", "spec.secrets"},
		"small letters":    {"db_password", "hunter2", "spec.secrets"},
		"AWS secret key":   {"AWS_SECRET_ACCESS_KEY", "hunter2", "spec.secrets"},
		"URL with a login": {"LLM_BASE_URL", "https://me:hunter2@h.example/v1", "must not contain credentials"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			err := validateEnv(map[string]string{tt.name: tt.value}, secrets)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
			if strings.Contains(err.Error(), "hunter2") {
				t.Errorf("the error shows the value: %v", err)
			}
		})
	}
}

func TestValidateEnv_Accepts(t *testing.T) {
	env := map[string]string{
		"LLM_BASE_URL":   "https://h.example:8443/v1",
		"LLM_MAX_TOKENS": "4096",
		"MONKEY":         "x",
		"GREETING":       "Hello Zoë, write to me@h.example",
	}
	if err := validateEnv(env, nil); err != nil {
		t.Error(err)
	}
}

func TestValidate_ChecksEnv(t *testing.T) {
	m := testManifest()
	m.Spec.Env = map[string]string{"LLM_BASE_URL": ""}
	if err := Validate(*m); err == nil {
		t.Error("no error for an empty variable")
	}
}

// The expected lines were tested with Podman 6.1.4: the container gets exactly
// the value from the manifest.
func TestGenerateQuadlets_Env(t *testing.T) {
	out := generate(t, source(t, "finance-anna", func(m *AgentManifest) {
		m.Spec.Env = map[string]string{
			"LLM_MODEL": "my-model",
			"B_TEXT":    `say "hi" it's c:\new`,
			"A_EXPAND":  "100% ${HOME} $x",
		}
	}))
	want := `Secret=finance-llm-key,type=env,target=LLM_API_KEY
Environment="A_EXPAND=100%% $${HOME} $$x"
Environment="B_TEXT=say \"hi\" it's c:\\new"
Environment="LLM_MODEL=my-model"
Memory=`
	if unit := out.Files["finance-anna.container"]; !strings.Contains(unit, want) {
		t.Errorf("unit doesn't contain:\n%s\ngot:\n%s", want, unit)
	}
}

func TestGenerateK8s_Env(t *testing.T) {
	env := map[string]string{
		"LLM_MODEL": "my-model",
		"NUMBER":    "4096",
		"TEXT":      `say "hi": c:\new Zoë #1`,
		"EXPAND":    "$(HOME) $$x",
		"true":      "a name that YAML reads as a Boolean",
	}
	m := testManifest()
	m.Spec.Env = env
	out, err := GenerateK8s(m, map[string]string{"NPS_API_KEY": "x"})
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		Spec struct {
			Template struct {
				Spec struct {
					Containers []struct {
						Env []struct {
							Name  any
							Value any
						}
						EnvFrom []any `yaml:"envFrom"`
					}
				}
			}
		}
	}
	if err := yaml.Unmarshal([]byte(out.Deployment), &d); err != nil {
		t.Fatalf("%v\n%s", err, out.Deployment)
	}
	c := d.Spec.Template.Spec.Containers[0]
	if len(c.Env) != len(env) || len(c.EnvFrom) != 1 {
		t.Fatalf("got %d variables and %d envFrom, want %d and 1", len(c.Env), len(c.EnvFrom), len(env))
	}
	for _, e := range c.Env {
		name, nameOK := e.Name.(string)
		value, valueOK := e.Value.(string)
		if !nameOK || !valueOK {
			t.Errorf("%v: %v is a %T: %T, Kubernetes needs strings", e.Name, e.Value, e.Name, e.Value)
			continue
		}
		// Kubernetes turns $$ into $ and replaces $(NAME).
		if got := strings.ReplaceAll(value, "$$", "$"); got != env[name] {
			t.Errorf("%s = %q, want %q", name, got, env[name])
		}
	}
	if strings.Contains(out.Deployment, `"$(HOME)`) {
		t.Error("Kubernetes would replace $(HOME)")
	}
}

func TestGenerateK8s_NotesAboutPossibleSecrets(t *testing.T) {
	m := testManifest()
	m.Spec.MCPServers = []MCPServer{{
		Name: "github", Transport: "stdio", Command: "server",
		Env: map[string]string{"GITHUB_TOKEN": "hunter2"},
	}}
	out, err := GenerateK8s(m, nil)
	if err != nil {
		t.Fatal(err)
	}
	notes := strings.Join(out.Notes, "\n")
	if !strings.Contains(notes, `env of MCP server "github"`) || strings.Contains(notes, "hunter2") {
		t.Errorf("notes = %q", notes)
	}
}
