package manifest

import (
	"strings"
	"testing"
)

func TestValidateQuadlets_Rejects(t *testing.T) {
	name := func(n string) func(*AgentManifest) { return func(m *AgentManifest) { m.Metadata.Name = n } }
	skillImage := func(i string) func(*AgentManifest) { return func(m *AgentManifest) { m.Spec.Skills[0].Image = i } }
	secret := func(n, p string) func(*AgentManifest) {
		return func(m *AgentManifest) { m.Spec.Secrets = []SecretDecl{{Name: n, PodmanSecret: p, Required: true}} }
	}
	skillsDir := func(d string) func(*AgentManifest) {
		return func(m *AgentManifest) { m.Spec.Runtime.SkillsDir = d }
	}
	port := func(p int) func(*AgentManifest) { return func(m *AgentManifest) { m.Spec.Deploy.HostPort = p } }

	tests := []struct {
		name   string
		change func(*AgentManifest)
		want   string
	}{
		{"upper case name", name("Finance"), "metadata.name"},
		{"space in name", name("a b"), "metadata.name"},
		{"path in name", name("../x"), "metadata.name"},
		{"dash at start", name("-a"), "metadata.name"},
		{"percent in name", name("a%h"), "metadata.name"},
		{"line break in name", name("a\nb"), "metadata.name"},
		{"line break at end", name("a\n"), "metadata.name"},
		{"long name", name(strings.Repeat("a", 64)), "metadata.name"},
		{"network unit", name("tarvik-network"), "reserved"},
		{"orches unit", name("orches"), "reserved"},
		{"podman unit", name("podman"), "reserved"},
		{"podman helper unit", name("podman-restart"), "reserved"},
		{"low port", port(80), "between 1024 and 65535"},
		{"negative port", port(-1), "between 1024 and 65535"},
		{"high port", port(70000), "between 1024 and 65535"},
		{"duplicate skill", func(m *AgentManifest) { m.Spec.Skills = append(m.Spec.Skills, m.Spec.Skills[0]) }, "duplicate skill"},
		{"path in skill", func(m *AgentManifest) { m.Spec.Skills[0].Name = "../x" }, "skill name"},
		{"no skill image", skillImage(""), "image"},
		{"space in image", skillImage("a b"), "image"},
		{"image unit", skillImage("skill.image"), "image"},
		{"build unit", skillImage("skill.build"), "image"},
		{"comma in image", skillImage("a,b"), "image"},
		{"percent in image", skillImage("a%b"), "image"},
		{"line break in image", skillImage("a\nb"), "image"},
		{"agent image", func(m *AgentManifest) { m.Spec.Base.Image = "a\nExec=x" }, "image"},
		{"deploy image", func(m *AgentManifest) { m.Spec.Deploy.Image = "a b" }, "image"},
		{"secret variable", secret("A-B", ""), "secret"},
		{"line break in secret", secret("A\nB", ""), "secret"},
		{"podman secret", secret("A", "a,b"), "secret"},
		{"duplicate secret", func(m *AgentManifest) { m.Spec.Secrets = append(m.Spec.Secrets, m.Spec.Secrets[0]) }, "duplicate secret"},
		{"two replicas", func(m *AgentManifest) { m.Spec.Deploy.Replicas = 2 }, "replicas"},
		{"negative replicas", func(m *AgentManifest) { m.Spec.Deploy.Replicas = -1 }, "replicas"},
		{"relative skillsDir", skillsDir("skills"), "skillsDir"},
		{"dots in skillsDir", skillsDir("/a/../b"), "skillsDir"},
		{"skillsDir in config", skillsDir("/config/agent/skills"), "skillsDir"},
		{"skillsDir above config", skillsDir("/config"), "skillsDir"},
		{"colon in skillsDir", skillsDir("/skills:x"), "skillsDir"},
		{"memory limit", func(m *AgentManifest) { m.Spec.Deploy.Resources.Limits.Memory = "12Xi" }, "limits"},
		{"CPU limit", func(m *AgentManifest) { m.Spec.Deploy.Resources.Limits.CPU = "x" }, "limits"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src := source(t, "hr-bob", tt.change)
			src.Path = "manifests/hr-bob.yaml"
			out, err := GenerateQuadlets([]ManifestSource{src}, QuadletOptions{})
			if err == nil {
				t.Fatalf("no error, files: %v", out.Files)
			}
			for _, want := range []string{tt.want, "manifests/hr-bob.yaml"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %v, want %q", err, want)
				}
			}
		})
	}
}

func TestValidateQuadlets_Duplicates(t *testing.T) {
	port := func(m *AgentManifest) { m.Spec.Deploy.HostPort = 9001 }
	a, b := source(t, "a", port), source(t, "b", port)
	sameName := source(t, "a", nil)
	sameName.Path = "other/a.yaml"

	for _, tt := range []struct {
		sources []ManifestSource
		want    []string
	}{
		{[]ManifestSource{a, b}, []string{"host port 9001", "a.yaml", "b.yaml"}},
		{[]ManifestSource{a, sameName}, []string{"duplicate agent name", "a.yaml", "other/a.yaml"}},
	} {
		_, err := GenerateQuadlets(tt.sources, QuadletOptions{})
		if err == nil {
			t.Fatalf("no error, want %q", tt.want)
		}
		for _, want := range tt.want {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error = %v, want %q", err, want)
			}
		}
	}
}

func TestValidateQuadlets_ConfigRoot(t *testing.T) {
	src := []ManifestSource{source(t, "a", nil)}
	for _, root := range []string{"conf", "/a b", "/a:b", "/a\nb", "%t/x", "%h", "/a/../b"} {
		_, err := GenerateQuadlets(src, QuadletOptions{ConfigRoot: root})
		if err == nil || !strings.Contains(err.Error(), "config root") {
			t.Errorf("root %q: error = %v", root, err)
		}
	}
	for _, root := range []string{"/srv/x", "%h/x"} {
		if _, err := GenerateQuadlets(src, QuadletOptions{ConfigRoot: root}); err != nil {
			t.Errorf("root %q: %v", root, err)
		}
	}
}

func TestValidateQuadlets_Accepts(t *testing.T) {
	for _, change := range []func(*AgentManifest){
		func(m *AgentManifest) { m.Spec.Deploy.Replicas = 0 },
		func(m *AgentManifest) { m.Spec.Deploy.Replicas = 1 },
		func(m *AgentManifest) { m.Metadata.Name = strings.Repeat("a", 63) },
		func(m *AgentManifest) { m.Metadata.Name = "7" },
		func(m *AgentManifest) { m.Spec.Skills[0].Image = "localhost:5000/x@sha256:" + strings.Repeat("0", 64) },
	} {
		if _, err := GenerateQuadlets([]ManifestSource{source(t, "a", change)}, QuadletOptions{}); err != nil {
			t.Error(err)
		}
	}
}

func TestValidateQuadlets_ReportsAll(t *testing.T) {
	bad := func(m *AgentManifest) { m.Spec.Deploy.Replicas = 2; m.Spec.Deploy.HostPort = 1 }
	_, err := GenerateQuadlets([]ManifestSource{source(t, "a", bad), source(t, "b", bad)}, QuadletOptions{})
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"a.yaml: spec.deploy.replicas", "a.yaml: spec.deploy.hostPort",
		"b.yaml: spec.deploy.replicas", "b.yaml: spec.deploy.hostPort"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %v, want %q", err, want)
		}
	}
}
