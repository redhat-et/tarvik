package manifest

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	// secretEnvName finds names such as LLM_API_KEY, but not LLM_MAX_TOKENS.
	secretEnvName = regexp.MustCompile(
		`(?i)(^|_)(api_?key|access_key|private_key|token|secret|password|passwd)$`)
)

// validateEnv checks spec.env. The values end up in files that are meant for
// Git, so names that look like secrets are errors. No error shows a value.
func validateEnv(env map[string]string, secrets []SecretDecl) error {
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(env)) {
		value := env[name]
		add := func(text string) { errs = append(errs, fmt.Errorf("spec.env: %q %s", name, text)) }
		switch {
		case !envName.MatchString(name):
			add("is not a valid environment variable")
		case slices.ContainsFunc(secrets, func(s SecretDecl) bool { return s.Name == name }):
			add("is in both spec.env and spec.secrets")
		case secretEnvName.MatchString(name):
			add("looks like a secret, declare it in spec.secrets")
		case value == "":
			// An empty LLM_BASE_URL means a public provider, so don't guess.
			add("has no value")
		case !utf8.ValidString(value):
			add("is not valid UTF-8")
		case strings.ContainsFunc(value, unicode.IsControl):
			add("must not contain line breaks or other control characters")
		case hasURLCredentials(value):
			add("must not contain credentials in the URL")
		}
	}
	return errors.Join(errs...)
}

func hasURLCredentials(value string) bool {
	u, err := url.Parse(value)
	return err == nil && u.Host != "" && u.User != nil
}

// quadletEnvLine returns a variable for Environment= in a unit file. Quadlet
// copies it into ExecStart, where systemd also replaces % and $.
func quadletEnvLine(name, value string) string {
	return `"` + name + "=" + strings.NewReplacer(
		`\`, `\\`, `"`, `\"`, "%", "%%", "$", "$$").Replace(value) + `"`
}

// k8sEnvValue returns a quoted YAML string. Kubernetes replaces $(NAME) in
// values and turns $$ into $.
func k8sEnvValue(value string) string {
	return strconv.Quote(strings.ReplaceAll(value, "$", "$$"))
}
