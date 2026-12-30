package manifest

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"text/template"
)

// defaultQuadletSkillsDir is outside the config folder, because Podman can't
// create a mount point inside a read-only mount.
const defaultQuadletSkillsDir = "/skills"

// ManifestSource is a manifest and the file it came from, for error messages.
type ManifestSource struct {
	Path     string
	Manifest *AgentManifest
}

// QuadletOptions are the settings that don't belong to one agent.
type QuadletOptions struct {
	// ConfigRoot is the folder with the config folders on the server.
	// Empty means next to the unit files.
	ConfigRoot string
	// Identity is needed if an agent has spec.identity.
	Identity IdentityOptions
}

// QuadletOutput holds everything that GenerateQuadlets produces.
type QuadletOutput struct {
	Files   map[string]string // path in the output folder -> content
	Secrets []string          // Podman secrets that must exist on the server
	Notes   []string          // messages about ignored or risky settings
}

type quadletSecret struct {
	Name   string
	Target string
}

type quadletAgent struct {
	Name       string
	Image      string
	Hash       string
	HostPort   int
	ConfigPath string
	SkillsDir  string
	Skills     []SkillRef
	Secrets    []quadletSecret
	Env        map[string]string
	SpireDir   string // empty for an agent without identity
	Memory     int64
	CPUs       string
}

// GenerateQuadlets returns the Podman Quadlets for a set of agents. The same
// input always gives the same output, so the files can be committed to Git.
func GenerateQuadlets(sources []ManifestSource, opts QuadletOptions) (*QuadletOutput, error) {
	if err := validateQuadlets(sources, opts); err != nil {
		return nil, err
	}
	out := &QuadletOutput{Files: map[string]string{"tarvik.network": quadletNetwork}}
	secrets, notes := map[string]bool{}, deployNotes{}

	for _, src := range sources {
		if err := addQuadletAgent(out.Files, secrets, notes, src.Manifest, opts); err != nil {
			return nil, fmt.Errorf("%s: %w", src.Path, err)
		}
	}
	if err := addIdentityFiles(out.Files, sources, opts.Identity); err != nil {
		return nil, err
	}
	out.Secrets = slices.Sorted(maps.Keys(secrets))
	out.Notes = notes.list()
	return out, nil
}

func addQuadletAgent(files map[string]string, secrets map[string]bool, notes deployNotes,
	src *AgentManifest, opts QuadletOptions) error {
	m := *src // a copy: SkillsDir below must not change the caller's manifest
	if m.Spec.Runtime.SkillsDir == "" && len(m.Spec.Skills) > 0 {
		m.Spec.Runtime.SkillsDir = defaultQuadletSkillsDir
	}
	var id *agentConfigIdentity
	var spireDir string
	if m.Spec.Identity != nil {
		id = &agentConfigIdentity{Socket: "unix://" + spireMount + "/agent.sock", Audience: opts.Identity.Audience}
		spireDir = opts.Identity.SocketDir
	}
	config, err := buildAgentConfig(&m, id)
	if err != nil {
		return err
	}

	name := m.Metadata.Name
	agent := quadletAgent{
		Name:       name,
		Image:      m.Spec.Deploy.Image,
		Hash:       configHash(m.Spec.Prompt.Text, config),
		HostPort:   m.Spec.Deploy.HostPort,
		ConfigPath: "./" + name,
		SkillsDir:  m.Spec.Runtime.SkillsDir,
		Skills:     m.Spec.Skills,
		Env:        m.Spec.Env,
		SpireDir:   spireDir,
	}
	if agent.Image == "" {
		agent.Image = m.Spec.Base.Image
	}
	if opts.ConfigRoot != "" {
		agent.ConfigPath = path.Join(opts.ConfigRoot, name)
	}

	limits := m.Spec.Deploy.Resources.Limits
	if limits.Memory != "" {
		if agent.Memory, err = memoryBytes(limits.Memory); err != nil {
			return fmt.Errorf("spec.deploy.resources.limits: %w", err)
		}
	}
	if limits.CPU != "" {
		if agent.CPUs, err = cpuCount(limits.CPU); err != nil {
			return fmt.Errorf("spec.deploy.resources.limits: %w", err)
		}
	}

	for _, s := range m.Spec.Secrets {
		secret := s.PodmanSecret
		if secret == "" {
			if !s.Required {
				// Podman doesn't start a container if a secret is missing.
				notes.add(name, "optional secret %s is not used: set podmanSecret to use it", s.Name)
				continue
			}
			secret = s.Name
		}
		secrets[secret] = true
		agent.Secrets = append(agent.Secrets, quadletSecret{Name: secret, Target: s.Name})
	}

	if m.Spec.Deploy.Resources.Requests != (ResourceValues{}) {
		notes.add(name, "resources.requests has no equivalent in Podman and is ignored")
	}
	if m.Spec.Deploy.ServiceAccount != "" {
		notes.add(name, "serviceAccount has no equivalent in Podman and is ignored")
	}
	if len(m.Spec.Tools) > 0 && m.Spec.Deploy.Image == "" {
		notes.add(name, "spec.tools is ignored without spec.deploy.image, the image built with these tools")
	}
	if id != nil && !slices.ContainsFunc(m.Spec.MCPServers, func(s MCPServer) bool { return s.Auth != "" }) {
		notes.add(name, "spec.identity is not used: no MCP server has auth: spiffe")
	}
	addMCPNotes(notes, &m)

	var unit bytes.Buffer
	if err := quadletContainerTemplate.Execute(&unit, agent); err != nil {
		return fmt.Errorf("execute container template: %w", err)
	}
	files[name+".container"] = unit.String()
	files[name+"/system-prompt.txt"] = m.Spec.Prompt.Text
	files[name+"/agent-config.yaml"] = config
	return nil
}

// addMCPNotes warns about settings of MCP servers that may hold secrets.
func addMCPNotes(notes deployNotes, m *AgentManifest) {
	const text = "the %s of MCP server %q is written to the output: don't put secrets there"
	for _, s := range m.Spec.MCPServers {
		if len(s.Env) > 0 {
			notes.add(m.Metadata.Name, text, "env", s.Name)
		}
		if len(s.Args) > 0 {
			notes.add(m.Metadata.Name, text, "args list", s.Name)
		}
		if strings.Contains(s.URL, "?") {
			notes.add(m.Metadata.Name, text, "url query", s.Name)
		}
	}
}

// deployNotes maps a message to the agents that it is about.
type deployNotes map[string][]string

func (n deployNotes) add(agent, format string, args ...any) {
	text := fmt.Sprintf(format, args...)
	n[text] = append(n[text], agent)
}

// list names at most three agents per message, because there may be hundreds.
func (n deployNotes) list() []string {
	const show = 3
	var list []string
	for _, text := range slices.Sorted(maps.Keys(n)) {
		agents := slices.Sorted(slices.Values(n[text]))
		more := ""
		if len(agents) > show {
			more = fmt.Sprintf(" and %d more", len(agents)-show)
			agents = agents[:show]
		}
		list = append(list, fmt.Sprintf("%s (%s%s)", text, strings.Join(agents, ", "), more))
	}
	return list
}

// configHash changes when a config file changes. GitOps tools compare only
// unit files, so the hash in the unit makes them restart the agent.
func configHash(prompt, config string) string {
	h := sha256.New()
	for _, file := range []struct{ name, content string }{
		{"system-prompt.txt", prompt}, {"agent-config.yaml", config},
	} {
		_, _ = fmt.Fprintf(h, "%s %d\n%s", file.name, len(file.content), file.content)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

const quadletHeader = "# Generated by \"tarvik deploy --target quadlet\". " +
	"Change the manifest, not this file.\n"

// Podman's default network has about 250 addresses, this one about 4,000.
const quadletNetwork = quadletHeader + `[Network]
NetworkName=tarvik
Subnet=10.89.64.0/20
`

// The delay between restarts grows from 10 to 60 seconds, so that agents that can't
// start don't use much CPU. systemd doesn't reset its restart counter when an agent
// runs well again, so a higher maximum would also delay the restart after a crash.
var quadletContainerTemplate = template.Must(template.New("container").Funcs(template.FuncMap{
	"env": quadletEnvLine,
}).Parse(quadletHeader + `[Unit]
Description=Tarvik agent {{.Name}}
StartLimitIntervalSec=0

[Container]
Image={{.Image}}
ContainerName={{.Name}}
Exec=serve
Label=io.tarvik.config-hash={{.Hash}}
{{- if .SpireDir}}
Label=` + agentLabel + `={{.Name}}
{{- end}}
Network=tarvik.network
{{- if .HostPort}}
PublishPort=127.0.0.1:{{.HostPort}}:8000
{{- end}}
Volume={{.ConfigPath}}:/config/agent:ro,Z
Volume=tarvik-{{.Name}}-workspace:/workspace
{{- if .SpireDir}}
Volume={{.SpireDir}}:` + spireMount + `:ro,z
{{- end}}
{{- range .Skills}}
Mount=type=image,source={{.Image}},destination={{$.SkillsDir}}/{{.Name}}
{{- end}}
{{- range .Secrets}}
Secret={{.Name}},type=env,target={{.Target}}
{{- end}}
{{- range $name, $value := .Env}}
Environment={{env $name $value}}
{{- end}}
{{- if .Memory}}
Memory={{.Memory}}
{{- end}}
{{- if .CPUs}}
PodmanArgs=--cpus={{.CPUs}}
{{- end}}
ReadOnly=true
NoNewPrivileges=true
DropCapability=all
HealthCmd=curl -sf http://127.0.0.1:8100/health
HealthInterval=30s
HealthOnFailure=kill

[Service]
{{- range .Skills}}
ExecStartPre=/usr/bin/podman pull --quiet --policy=missing {{.Image}}
{{- end}}
Restart=always
RestartSec=10
RestartSteps=5
RestartMaxDelaySec=60
TimeoutStartSec=300

[Install]
WantedBy=default.target
`))
