package manifest

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

// Values that go into a unit file must match these allowlists. A line break
// could add a setting to the unit, a comma an option to a mount, and systemd
// replaces "%".
var (
	quadletName       = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	quadletImage      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:@-]*$`)
	quadletSecretName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)
	quadletPath       = regexp.MustCompile(`^/[A-Za-z0-9._/-]+$`)
)

// isReservedAgentName finds names that would replace another unit: Podman names
// the service of tarvik.network "tarvik-network", orches runs as "orches", and
// Podman's own services start with "podman". The folder "identity" holds the
// files for SPIRE and the token issuer.
func isReservedAgentName(name string) bool {
	return name == "tarvik-network" || name == "identity" || name == "orches" || name == "podman" || strings.HasPrefix(name, "podman-")
}

// isQuadletImage also rejects the endings that refer to another Quadlet.
func isQuadletImage(image string) bool {
	return quadletImage.MatchString(image) &&
		!strings.HasSuffix(image, ".image") && !strings.HasSuffix(image, ".build")
}

// validateQuadlets checks all manifests and returns all errors together.
func validateQuadlets(sources []ManifestSource, opts QuadletOptions) error {
	var errs []error
	if err := validateConfigRoot(opts.ConfigRoot); err != nil {
		errs = append(errs, err)
	}

	hasIdentity := slices.ContainsFunc(sources, func(s ManifestSource) bool { return s.Manifest.Spec.Identity != nil })
	if err := validateIdentityOptions(opts.Identity, hasIdentity); err != nil {
		errs = append(errs, err)
	}

	names, ports := map[string]string{}, map[int]string{}
	for _, src := range sources {
		for _, err := range quadletAgentErrors(src.Manifest) {
			errs = append(errs, fmt.Errorf("%s: %w", src.Path, err))
		}
		name, port := src.Manifest.Metadata.Name, src.Manifest.Spec.Deploy.HostPort
		if first, ok := names[name]; ok {
			errs = append(errs, fmt.Errorf("%s: duplicate agent name %q, also in %s", src.Path, name, first))
		} else {
			names[name] = src.Path
		}
		if port == 0 {
			continue
		}
		if first, ok := ports[port]; ok {
			errs = append(errs, fmt.Errorf("%s: host port %d is already used in %s", src.Path, port, first))
		} else {
			ports[port] = src.Path
		}
	}
	return errors.Join(errs...)
}

func validateConfigRoot(root string) error {
	if root == "" {
		return nil
	}
	return validateServerPath("config root", root)
}

func validateServerPath(what, dir string) error {
	p := strings.TrimPrefix(dir, "%h")
	if !quadletPath.MatchString(p) || path.Clean(p) != strings.TrimSuffix(p, "/") {
		return fmt.Errorf("%s %q must be an absolute path or start with %%h/", what, dir)
	}
	return nil
}

func quadletAgentErrors(m *AgentManifest) []error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	name := m.Metadata.Name
	if !quadletName.MatchString(name) {
		add("metadata.name %q must have only a-z, 0-9 and -, and up to 63 characters", name)
	}
	if isReservedAgentName(name) {
		add("metadata.name %q is reserved", name)
	}

	d := m.Spec.Deploy
	if !isQuadletImage(m.Spec.Base.Image) {
		add("spec.base.image %q is not a valid image name", m.Spec.Base.Image)
	}
	if d.Image != "" && !isQuadletImage(d.Image) {
		add("spec.deploy.image %q is not a valid image name", d.Image)
	}
	if d.Replicas < 0 || d.Replicas > 1 {
		add("spec.deploy.replicas must be 1 for Quadlets, not %d", d.Replicas)
	}
	if d.HostPort != 0 && (d.HostPort < 1024 || d.HostPort > 65535) {
		add("spec.deploy.hostPort must be between 1024 and 65535, not %d", d.HostPort)
	}
	if d.Resources.Limits.Memory != "" {
		if _, err := memoryBytes(d.Resources.Limits.Memory); err != nil {
			add("spec.deploy.resources.limits: %w", err)
		}
	}
	if d.Resources.Limits.CPU != "" {
		if _, err := cpuCount(d.Resources.Limits.CPU); err != nil {
			add("spec.deploy.resources.limits: %w", err)
		}
	}

	skills := map[string]bool{}
	for _, s := range m.Spec.Skills {
		if !quadletName.MatchString(s.Name) {
			add("skill name %q must have only a-z, 0-9 and -, and up to 63 characters", s.Name)
		}
		if skills[s.Name] {
			add("duplicate skill %q", s.Name)
		}
		skills[s.Name] = true
		if !isQuadletImage(s.Image) {
			add("skill %q: %q is not a valid image name", s.Name, s.Image)
		}
	}

	if dir := m.Spec.Runtime.SkillsDir; dir != "" {
		if !quadletPath.MatchString(dir) || path.Clean(dir) != dir {
			add("spec.runtime.skillsDir %q must be an absolute path without special characters", dir)
		} else if dir == "/config" || strings.HasPrefix(dir, "/config/") {
			add("spec.runtime.skillsDir %q must be outside /config, which holds the agent's configuration", dir)
		} else if m.Spec.Identity != nil && (dir == "/run" || dir == spireMount || strings.HasPrefix(dir, spireMount+"/")) {
			add("spec.runtime.skillsDir %q must be outside %s, which holds the SPIRE socket", dir, spireMount)
		}
	}

	targets := map[string]bool{}
	for _, s := range m.Spec.Secrets {
		if !envName.MatchString(s.Name) {
			add("secret name %q is not a valid environment variable", s.Name)
		}
		if targets[s.Name] {
			add("duplicate secret %q", s.Name)
		}
		targets[s.Name] = true
		if s.PodmanSecret != "" && !quadletSecretName.MatchString(s.PodmanSecret) {
			add("secret %s: podmanSecret %q is not a valid name", s.Name, s.PodmanSecret)
		}
	}
	return errs
}
