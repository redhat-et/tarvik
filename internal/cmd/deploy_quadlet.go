package cmd

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/redhat-et/tarvik/pkg/manifest"
)

// validateDeployFlags checks the combination of flags. The secrets are only
// counted, so that no value gets into an error message.
func validateDeployFlags(target, output string, opts manifest.QuadletOptions, secrets []string) error {
	switch target {
	case "kubernetes", "k8s":
		for _, f := range []struct{ name, value string }{
			{"--config-root", opts.ConfigRoot},
			{"--trust-domain", opts.Identity.TrustDomain},
			{"--svid-audience", opts.Identity.Audience},
			{"--spire-socket-dir", opts.Identity.SocketDir},
			{"--spire-parent-id", opts.Identity.ParentID},
		} {
			if f.value != "" {
				return fmt.Errorf("%s works only with --target quadlet", f.name)
			}
		}
	case "quadlet":
		if output == "" {
			return errors.New("--target quadlet needs --output")
		}
		if len(secrets) > 0 {
			return errors.New("--secret doesn't work with --target quadlet: " +
				"create the secret on the server with podman secret create")
		}
	default:
		return fmt.Errorf("--target must be kubernetes or quadlet, not %q", target)
	}
	return nil
}

// loadManifests reads one manifest, or all .yaml and .yml files in a folder
// and its subfolders except skip. It returns the errors of all files together.
func loadManifests(path, skip string) ([]manifest.ManifestSource, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("read manifests: %w", err)
	}
	files := []string{path}
	if info.IsDir() {
		if files, err = findManifests(path, skip); err != nil {
			return nil, fmt.Errorf("read manifests: %w", err)
		}
		if len(files) == 0 {
			return nil, fmt.Errorf("no manifests (.yaml or .yml) in %s", path)
		}
	}

	var sources []manifest.ManifestSource
	var errs []error
	for _, file := range files {
		m, err := manifest.ParseFile(file)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", file, err))
			continue
		}
		sources = append(sources, manifest.ManifestSource{Path: file, Manifest: m})
	}
	return sources, errors.Join(errs...)
}

// findManifests skips hidden files and folders, such as .git, and the output
// folder. A manifest that is skipped by mistake removes an agent from the
// server, so a link to a folder, which WalkDir doesn't follow, is an error.
// The result is sorted, because WalkDir goes in lexical order.
func findManifests(root, skip string) ([]string, error) {
	if info, err := os.Lstat(root); err != nil {
		return nil, err
	} else if info.Mode()&fs.ModeSymlink != 0 {
		if root, err = filepath.EvalSymlinks(root); err != nil {
			return nil, err
		}
	}
	skipInfo, err := os.Stat(skip)
	if err != nil {
		skipInfo = nil // the output folder doesn't exist yet
	}

	var files []string
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path != root && strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if info.IsDir() {
			if skipInfo != nil && os.SameFile(info, skipInfo) {
				if path == root {
					return errors.New("--output must not be the folder with the manifests")
				}
				return filepath.SkipDir
			}
			if path != root && d.Type()&fs.ModeSymlink != 0 {
				return fmt.Errorf("%s is a link to a folder, use a real folder", path)
			}
			return nil
		}
		if ext := strings.ToLower(filepath.Ext(path)); ext == ".yaml" || ext == ".yml" {
			files = append(files, path)
		}
		return nil
	})
	return files, err
}

// deployQuadlets writes the Quadlets for all manifests. It writes nothing if
// one of the manifests has an error.
func deployQuadlets(manifestPath, outputDir string, opts manifest.QuadletOptions, log io.Writer) error {
	sources, err := loadManifests(manifestPath, outputDir)
	if err != nil {
		return err
	}
	out, err := manifest.GenerateQuadlets(sources, opts)
	if err != nil {
		return err
	}

	for _, name := range slices.Sorted(maps.Keys(out.Files)) {
		path := filepath.Join(outputDir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return fmt.Errorf("create output directory: %w", err)
		}
		if err := os.WriteFile(path, []byte(out.Files[name]), 0o644); err != nil {
			return fmt.Errorf("write %s: %w", name, err)
		}
	}

	leftover, err := leftoverUnits(outputDir, out.Files)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(log, "✓ Quadlets for %d agent(s) written to %s\n", len(sources), outputDir)
	printList(log, "These secrets must exist on the server (podman secret create):", out.Secrets)
	printList(log, "Notes:", out.Notes)
	printList(log, "These files belong to no manifest and were not changed:", leftover)
	return nil
}

// leftoverUnits finds units and config folders of agents without a manifest.
func leftoverUnits(dir string, current map[string]string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read output directory: %w", err)
	}
	var units []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() {
			prompt := name + "/system-prompt.txt"
			_, known := current[prompt]
			if _, err := os.Stat(filepath.Join(dir, prompt)); err == nil && !known {
				units = append(units, name+"/")
			}
			rights := name + "/delegations.yaml"
			_, known = current[rights]
			if _, err := os.Stat(filepath.Join(dir, rights)); err == nil && !known {
				units = append(units, name+"/")
			}
			continue
		}
		if _, known := current[name]; !known && filepath.Ext(name) == ".container" {
			units = append(units, name)
		}
	}
	return units, nil
}

func printList(w io.Writer, title string, items []string) {
	if len(items) == 0 {
		return
	}
	_, _ = fmt.Fprintf(w, "\n%s\n", title)
	for _, item := range items {
		_, _ = fmt.Fprintf(w, "  - %s\n", item)
	}
}
