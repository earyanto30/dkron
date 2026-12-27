package dkron

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/distribworks/dkron/v4/plugin"
)

// minEnvSecretLength is higher than in other credentials, because these files also have
// common values like true or 5432 that would hide parts of the output.
const minEnvSecretLength = 6

var (
	// envExecutors are the ones with the env setting.
	envExecutors = []string{"shell", "docker", "kubernetes", "python"}

	envName     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]*$`)
	envUnescape = strings.NewReplacer(`\\`, `\`, `\"`, `"`, `\$`, `$`, `\n`, "\n", `\r`, "\r", `\t`, "\t")
)

// parseEnvFile reads the variables of a .env file. Errors don't have its content, as it's
// secret. Values are used as they are, without replacing $VARIABLES.
func parseEnvFile(content string) (map[string]string, error) {
	content = strings.ReplaceAll(strings.TrimPrefix(content, "\ufeff"), "\r\n", "\n")
	vars := map[string]string{}
	lines := strings.Split(content, "\n")
	for i := 0; i < len(lines); i++ {
		number := i + 1
		line := strings.TrimSpace(lines[i])
		if line == "" || line[0] == '#' {
			continue
		}
		name, value, ok := strings.Cut(strings.TrimPrefix(line, "export "), "=")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		if !ok || !envName.MatchString(name) {
			return nil, fmt.Errorf("line %d of the .env file must be like NAME=value", number)
		}
		if value == "" || value[0] != '"' && value[0] != '\'' {
			// Comments need a space before, passwords can have #
			if comment := strings.Index(" "+value, " #"); comment >= 0 {
				value = strings.TrimSpace(value[:max(comment-1, 0)])
			}
			vars[name] = value
			continue
		}
		quote := value[0]
		text := lines[i][strings.IndexByte(lines[i], quote)+1:]
		end := closingQuote(text, quote)
		for ; end < 0; end = closingQuote(text, quote) {
			if i++; i == len(lines) {
				return nil, fmt.Errorf("line %d of the .env file has a quote that isn't closed", number)
			}
			text += "\n" + lines[i]
		}
		if after := strings.TrimSpace(text[end+1:]); after != "" && after[0] != '#' {
			return nil, fmt.Errorf("line %d of the .env file has text after the closing quote", number)
		}
		if value = text[:end]; quote == '"' {
			value = envUnescape.Replace(value)
		}
		vars[name] = value
	}
	if len(vars) == 0 {
		return nil, errors.New("the .env file has no variables")
	}
	return vars, nil
}

func closingQuote(text string, quote byte) int {
	for i := 0; i < len(text); i++ {
		if text[i] == '\\' && quote == '"' {
			i++
		} else if text[i] == quote {
			return i
		}
	}
	return -1
}

// checkEnvFileUse verifies that .env files, and only them, are in the env_file setting.
func checkEnvFileUse(executor, key, credentialName, credentialType string) error {
	setting := key == "env_file" && slices.Contains(envExecutors, executor)
	switch {
	case setting && credentialType != credentialEnvFile:
		return fmt.Errorf("the credential %q isn't a .env file", credentialName)
	case !setting && credentialType == credentialEnvFile:
		return fmt.Errorf("the credential %q is a .env file, it can only be used in env_file of the executors %s", credentialName, strings.Join(envExecutors, ", "))
	}
	return nil
}

// addEnvFile adds the variables to env, except the ones it already has. It returns the
// values that must not be shown.
func addEnvFile(config, vars map[string]string) []string {
	for _, item := range plugin.SplitList(config["env"]) {
		name, _, _ := strings.Cut(item, "=")
		delete(vars, name)
	}
	var items, secrets []string
	for _, name := range slices.Sorted(maps.Keys(vars)) {
		items = append(items, name+"="+strings.ReplaceAll(vars[name], ",", plugin.EscapedComma))
		if len(vars[name]) >= minEnvSecretLength {
			secrets = append(secrets, vars[name])
		}
	}
	config["env"] = strings.Join(append(items, config["env"]), ",")
	delete(config, "env_file")
	return secrets
}
