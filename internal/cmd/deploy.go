package cmd

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/redhat-et/tarvik/pkg/manifest"
)

var deployCmd = &cobra.Command{
	Use:   "deploy",
	Short: "Generate K8s manifests or Podman Quadlets",
	Long: `Generate the files that run agents on Kubernetes or on one server with Podman.

With --target kubernetes (default), it reads an agent manifest, resolves secrets
from --secret flags or environment variables, and outputs K8s manifests ready
for deployment.

With --target quadlet, it reads one manifest or a folder of manifests and writes
Podman Quadlets. The output has no secret values and can be committed to Git.

Examples:
  tarvik deploy --manifest agent-manifest.yaml --secret API_KEY=xyz | oc apply -f -
  tarvik deploy --manifest agent-manifest.yaml --output ./deploy
  export API_KEY=xyz && tarvik deploy --manifest agent-manifest.yaml
  tarvik deploy --target quadlet --manifest manifests/ --output quadlets/
`,
	RunE: runDeploy,
}

func init() {
	rootCmd.AddCommand(deployCmd)

	deployCmd.Flags().String("manifest", "", "Path to agent-manifest.yaml, or to a folder with --target quadlet (required)")
	deployCmd.Flags().String("target", "kubernetes", "What to generate: kubernetes (or k8s) or quadlet")
	deployCmd.Flags().String("config-root", "",
		"Folder with the config folders on the server, only for quadlet (default: next to the unit files)")
	deployCmd.Flags().String("trust-domain", "", "SPIFFE trust domain, for agents with spec.identity")
	deployCmd.Flags().String("svid-audience", "", "Audience of the agents' SPIFFE tokens, usually the token issuer")
	deployCmd.Flags().String("spire-socket-dir", "", "Folder on the server with the socket agent.sock of the SPIRE agent")
	deployCmd.Flags().String("spire-parent-id", "",
		"SPIFFE ID of the SPIRE agent (default: spiffe://<trust domain>/node/server)")
	deployCmd.Flags().StringSlice("secret", nil, "Secret values as NAME=value pairs")
	deployCmd.Flags().String("output", "", "Directory to write generated files (required for quadlet, default: stdout)")

	_ = deployCmd.MarkFlagRequired("manifest")
}

func runDeploy(cmd *cobra.Command, args []string) error {
	manifestPath, _ := cmd.Flags().GetString("manifest")
	secretFlags, _ := cmd.Flags().GetStringSlice("secret")
	outputDir, _ := cmd.Flags().GetString("output")
	target, _ := cmd.Flags().GetString("target")
	var opts manifest.QuadletOptions
	opts.ConfigRoot, _ = cmd.Flags().GetString("config-root")
	opts.Identity.TrustDomain, _ = cmd.Flags().GetString("trust-domain")
	opts.Identity.Audience, _ = cmd.Flags().GetString("svid-audience")
	opts.Identity.SocketDir, _ = cmd.Flags().GetString("spire-socket-dir")
	opts.Identity.ParentID, _ = cmd.Flags().GetString("spire-parent-id")

	if err := validateDeployFlags(target, outputDir, opts, secretFlags); err != nil {
		return err
	}
	if target == "quadlet" {
		return deployQuadlets(manifestPath, outputDir, opts, os.Stderr)
	}
	return deployKubernetes(manifestPath, outputDir, secretFlags)
}

func deployKubernetes(manifestPath, outputDir string, secretFlags []string) error {
	if info, err := os.Stat(manifestPath); err == nil && info.IsDir() {
		return fmt.Errorf("--manifest must be a file with --target kubernetes, but %s is a folder", manifestPath)
	}

	// 1. Parse manifest
	m, err := manifest.ParseFile(manifestPath)
	if err != nil {
		return fmt.Errorf("parse manifest: %w", err)
	}

	// 2. Resolve secrets
	resolvedSecrets, err := resolveSecrets(m.Spec.Secrets, secretFlags)
	if err != nil {
		return err
	}

	// 3. Generate K8s manifests
	k8sOutput, err := manifest.GenerateK8s(m, resolvedSecrets)
	if err != nil {
		return fmt.Errorf("generate k8s manifests: %w", err)
	}

	printList(os.Stderr, "Notes:", k8sOutput.Notes)

	// 4. Output to directory or stdout
	if outputDir != "" {
		if err := writeK8sOutputs(outputDir, k8sOutput); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "✓ K8s manifests written to %s/k8s\n", outputDir)
	} else {
		printK8sManifests(k8sOutput)
	}

	return nil
}

func resolveSecrets(decls []manifest.SecretDecl, flagSecrets []string) (map[string]string, error) {
	// Parse --secret flags into map
	overrides := make(map[string]string)
	for _, s := range flagSecrets {
		parts := strings.SplitN(s, "=", 2)
		if len(parts) != 2 {
			return nil, fmt.Errorf("invalid --secret format: %q (expected NAME=value)", s)
		}
		overrides[parts[0]] = parts[1]
	}

	// Resolve secrets: flag overrides, then env vars, then fail if required
	resolved := make(map[string]string)
	for _, decl := range decls {
		if v, ok := overrides[decl.Name]; ok {
			resolved[decl.Name] = v
		} else if v := os.Getenv(decl.Name); v != "" {
			resolved[decl.Name] = v
		} else if decl.Required {
			return nil, fmt.Errorf("required secret %q not set (use --secret %s=value or export %s)", decl.Name, decl.Name, decl.Name)
		}
	}
	return resolved, nil
}

func printK8sManifests(k8s *manifest.K8sOutput) {
	var manifests []string

	// Order: ServiceAccount, ConfigMap, Secret (if present), Service, Deployment
	if k8s.ServiceAccount != "" {
		manifests = append(manifests, k8s.ServiceAccount)
	}
	if k8s.ConfigMap != "" {
		manifests = append(manifests, k8s.ConfigMap)
	}
	if k8s.Secret != "" {
		manifests = append(manifests, k8s.Secret)
	}
	if k8s.Service != "" {
		manifests = append(manifests, k8s.Service)
	}
	if k8s.Deployment != "" {
		manifests = append(manifests, k8s.Deployment)
	}

	fmt.Print(strings.Join(manifests, "---\n"))
}
