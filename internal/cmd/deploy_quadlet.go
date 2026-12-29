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
func validateDeployFlags(target, output, configRoot string, secrets []string) error {
	switch target {
	case "kubernetes", "k8s":
		if configRoot != "" {
			return errors.New("--config-root works only with --target quadlet")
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
// and its subfolders. It returns the errors of all files together.
func loadManifests(path string) ([]manifest.ManifestSource, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("read manifests: %w", err)
	}
	files := []string{path}
	if info.IsDir() {
		if files, err = findManifests(path); err != nil {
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

// findManifests skips hidden files and folders, such as .git. The result is
// sorted, because WalkDir goes in lexical order.
func findManifests(root string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path != root && strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if ext := filepath.Ext(path); !d.IsDir() && (ext == ".yaml" || ext == ".yml") {
			files = append(files, path)
		}
		return nil
	})
	return files, err
}

// deployQuadlets writes the Quadlets for all manifests. It writes nothing if
// one of the manifests has an error.
func deployQuadlets(manifestPath, outputDir, configRoot string, log io.Writer) error {
	sources, err := loadManifests(manifestPath)
	if err != nil {
		return err
	}
	out, err := manifest.GenerateQuadlets(sources, manifest.QuadletOptions{ConfigRoot: configRoot})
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
	printList(log, "These units belong to no manifest and were not changed:", leftover)
	return nil
}

func leftoverUnits(dir string, current map[string]string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read output directory: %w", err)
	}
	var units []string
	for _, e := range entries {
		if _, ok := current[e.Name()]; !ok && filepath.Ext(e.Name()) == ".container" {
			units = append(units, e.Name())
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
