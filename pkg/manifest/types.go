package manifest

type AgentManifest struct {
	APIVersion string       `yaml:"apiVersion"`
	Kind       string       `yaml:"kind"`
	Metadata   ManifestMeta `yaml:"metadata"`
	Spec       ManifestSpec `yaml:"spec"`
}

type ManifestMeta struct {
	Name    string `yaml:"name"`
	Version string `yaml:"version"`
}

type ManifestSpec struct {
	Base    BaseImage     `yaml:"base"`
	Tools   []string      `yaml:"tools"`
	Prompt  PromptConfig  `yaml:"prompt"`
	Skills  []SkillRef    `yaml:"skills"`
	Runtime RuntimeConfig `yaml:"runtime,omitempty"`
	// MCPServers has the same fields as tools.mcp in agent-config.yaml.
	MCPServers []MCPServer `yaml:"mcpServers,omitempty"`
	// Env has plain environment variables. Their values are in the output.
	Env     map[string]string `yaml:"env,omitempty"`
	Secrets []SecretDecl      `yaml:"secrets,omitempty"`
	// Identity is needed for MCP servers with auth "spiffe".
	Identity *Identity    `yaml:"identity,omitempty"`
	Deploy   DeployConfig `yaml:"deploy,omitempty"`
}

type BaseImage struct {
	Image       string `yaml:"image"`
	GoBuilder   string `yaml:"goBuilder,omitempty"`
	ToolBuilder string `yaml:"toolBuilder"`
}

type PromptConfig struct {
	Text   string        `yaml:"text,omitempty"`
	Source *PromptSource `yaml:"source,omitempty"`
}

type PromptSource struct {
	Git  string `yaml:"git"`
	Path string `yaml:"path"`
	Ref  string `yaml:"ref"`
}

type SkillRef struct {
	Name  string `yaml:"name"`
	Image string `yaml:"image"`
}

// MCPServer is one MCP server that the agent connects to at start.
type MCPServer struct {
	Name      string            `yaml:"name"`
	Transport string            `yaml:"transport"`
	URL       string            `yaml:"url,omitempty"`
	Command   string            `yaml:"command,omitempty"`
	Args      []string          `yaml:"args,omitempty"`
	Env       map[string]string `yaml:"env,omitempty"`
	// Auth is empty or "spiffe", which sends the agent's SPIFFE token.
	Auth string `yaml:"auth,omitempty"`
}

type RuntimeConfig struct {
	Tools     RuntimeToolsConfig `yaml:"tools"`
	Loop      RuntimeLoopConfig  `yaml:"loop"`
	SkillsDir string             `yaml:"skillsDir,omitempty"`
}

type RuntimeToolsConfig struct {
	Allowed  []string       `yaml:"allowed"`
	Exec     ExecConfig     `yaml:"exec,omitempty"`
	WebFetch WebFetchConfig `yaml:"webFetch,omitempty"`
}

type ExecConfig struct {
	Timeout   int `yaml:"timeout,omitempty"`
	MaxOutput int `yaml:"maxOutput,omitempty"`
}

type WebFetchConfig struct {
	AllowedHosts []string `yaml:"allowedHosts,omitempty"`
}

type RuntimeLoopConfig struct {
	MaxIterations int `yaml:"maxIterations,omitempty"`
}

type SecretDecl struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description,omitempty"`
	Required    bool   `yaml:"required"`
	// PodmanSecret is the secret's name on the server. Empty means Name.
	PodmanSecret string `yaml:"podmanSecret,omitempty"`
}

type DeployConfig struct {
	Image          string         `yaml:"image,omitempty"`
	ServiceAccount string         `yaml:"serviceAccount,omitempty"`
	Replicas       int            `yaml:"replicas,omitempty"`
	Resources      ResourceConfig `yaml:"resources,omitempty"`
	// HostPort publishes the agent on 127.0.0.1. Only used for Quadlets.
	HostPort int `yaml:"hostPort,omitempty"`
}

type ResourceConfig struct {
	Requests ResourceValues `yaml:"requests,omitempty"`
	Limits   ResourceValues `yaml:"limits,omitempty"`
}

type ResourceValues struct {
	CPU    string `yaml:"cpu,omitempty"`
	Memory string `yaml:"memory,omitempty"`
}
