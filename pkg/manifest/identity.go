package manifest

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	authSPIFFE = "spiffe"
	// agentLabel tells SPIRE which agent runs in a container.
	agentLabel = "io.tarvik.agent"
	// spireMount is the folder of the SPIRE socket in the container.
	spireMount = "/run/spire"

	delegationsFile  = "identity/delegations.yaml"
	spireEntriesFile = "identity/spire-entries.json"
)

var (
	// identityValue has no spaces: they separate the rights in a token.
	identityValue  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@-]*$`)
	trustDomain    = regexp.MustCompile(`^[a-z0-9]([a-z0-9._-]*[a-z0-9])?$`)
	spiffePath     = regexp.MustCompile(`^(/[A-Za-z0-9._-]+)+$`)
	tokenAudience  = regexp.MustCompile(`^[!-~]+$`)
	errK8sIdentity = errors.New("spec.identity is only supported with --target quadlet")
)

// Identity says for which user an agent works and what it may do at most. The
// token issuer allows only what both the user and the agent may do.
type Identity struct {
	User         string   `yaml:"user"`
	Capabilities []string `yaml:"capabilities"`
}

// IdentityOptions are the settings of the server for agents with an identity.
type IdentityOptions struct {
	TrustDomain string // SPIFFE trust domain, such as example.org
	Audience    string // audience of the agents' tokens
	SocketDir   string // folder of the SPIRE socket agent.sock on the server
	ParentID    string // SPIFFE ID of the SPIRE agent, empty for the default
}

func (o IdentityOptions) agentID(name string) string {
	return "spiffe://" + o.TrustDomain + "/agent/" + name
}

func (o IdentityOptions) parentID() string {
	return cmp.Or(o.ParentID, "spiffe://"+o.TrustDomain+"/node/server")
}

func validateIdentity(id *Identity, servers []MCPServer) error {
	var errs []error
	for _, s := range servers {
		switch {
		case s.Auth == "":
		case s.Auth != authSPIFFE:
			errs = append(errs, fmt.Errorf("MCP server %q: unsupported auth %q (use spiffe or leave it out)", s.Name, s.Auth))
		case s.Transport != "streamable_http":
			errs = append(errs, fmt.Errorf("MCP server %q: auth works only with streamable_http", s.Name))
		case id == nil:
			errs = append(errs, fmt.Errorf("MCP server %q: auth spiffe needs spec.identity", s.Name))
		}
	}
	if id == nil {
		return errors.Join(errs...)
	}
	const rule = "must have only letters, digits and . _ @ -"
	if !identityValue.MatchString(id.User) {
		errs = append(errs, fmt.Errorf("spec.identity.user %q is missing or not valid: it %s", id.User, rule))
	}
	if len(id.Capabilities) == 0 {
		errs = append(errs, errors.New("spec.identity.capabilities needs at least one entry"))
	}
	seen := map[string]bool{}
	for _, c := range id.Capabilities {
		if !identityValue.MatchString(c) {
			errs = append(errs, fmt.Errorf("spec.identity.capabilities: %q %s", c, rule))
		}
		if seen[c] {
			errs = append(errs, fmt.Errorf("spec.identity.capabilities: duplicate %q", c))
		}
		seen[c] = true
	}
	return errors.Join(errs...)
}

// validateIdentityOptions checks the options that are set. If an agent has an
// identity, all except the parent ID must be set.
func validateIdentityOptions(o IdentityOptions, needed bool) error {
	var errs []error
	var missing []string
	check := func(flag, value string, err error) {
		switch {
		case value == "":
			missing = append(missing, flag)
		case err != nil:
			errs = append(errs, err)
		}
	}
	match := func(flag, value string, re *regexp.Regexp) error {
		if re.MatchString(value) {
			return nil
		}
		return fmt.Errorf("%s %q is not valid", flag, value)
	}
	check("--trust-domain", o.TrustDomain, match("--trust-domain", o.TrustDomain, trustDomain))
	check("--svid-audience", o.Audience, match("--svid-audience", o.Audience, tokenAudience))
	socketDir := validateServerPath("--spire-socket-dir", o.SocketDir)
	if path.Clean(o.SocketDir) == "/" {
		// Podman would change the SELinux label of the whole server.
		socketDir = errors.New("--spire-socket-dir must not be /")
	}
	check("--spire-socket-dir", o.SocketDir, socketDir)
	if o.ParentID != "" {
		path, ok := strings.CutPrefix(o.ParentID, "spiffe://"+o.TrustDomain)
		if !ok || !spiffePath.MatchString(path) {
			errs = append(errs, fmt.Errorf("--spire-parent-id %q must be a SPIFFE ID in the trust domain %q",
				o.ParentID, o.TrustDomain))
		}
	}
	if needed && len(missing) > 0 {
		errs = append(errs, fmt.Errorf("agents with spec.identity need %s", strings.Join(missing, ", ")))
	}
	return errors.Join(errs...)
}

type delegation struct {
	Agent        string   `yaml:"agent"`
	User         string   `yaml:"user"`
	Capabilities []string `yaml:"capabilities"`
}

type spireSelector struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

type spireEntry struct {
	SPIFFEID  string          `json:"spiffe_id"`
	ParentID  string          `json:"parent_id"`
	Selectors []spireSelector `json:"selectors"`
}

// addIdentityFiles writes who the agents are (for SPIRE) and what they may do
// (for the token issuer). Without identities, it writes nothing.
func addIdentityFiles(files map[string]string, sources []ManifestSource, o IdentityOptions) error {
	var delegations struct {
		Delegations []delegation `yaml:"delegations"`
	}
	var spire struct {
		Entries []spireEntry `json:"entries"`
	}
	sorted := slices.SortedFunc(slices.Values(sources), func(a, b ManifestSource) int {
		return strings.Compare(a.Manifest.Metadata.Name, b.Manifest.Metadata.Name)
	})
	for _, src := range sorted {
		name, id := src.Manifest.Metadata.Name, src.Manifest.Spec.Identity
		if id == nil {
			continue
		}
		delegations.Delegations = append(delegations.Delegations,
			delegation{Agent: o.agentID(name), User: id.User, Capabilities: id.Capabilities})
		spire.Entries = append(spire.Entries, spireEntry{SPIFFEID: o.agentID(name), ParentID: o.parentID(),
			Selectors: []spireSelector{{Type: "docker", Value: "label:" + agentLabel + ":" + name}}})
	}
	if len(spire.Entries) == 0 {
		return nil
	}

	var buf bytes.Buffer
	buf.WriteString(quadletHeader)
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := errors.Join(enc.Encode(delegations), enc.Close()); err != nil {
		return fmt.Errorf("encode %s: %w", delegationsFile, err)
	}
	entries, err := json.MarshalIndent(spire, "", "  ")
	if err != nil {
		return fmt.Errorf("encode %s: %w", spireEntriesFile, err)
	}
	files[delegationsFile] = buf.String()
	files[spireEntriesFile] = string(entries) + "\n"
	return nil
}
