package dkron

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mattn/go-shellwords"
	"k8s.io/apimachinery/pkg/api/resource"
)

// maxScriptLength keeps jobs small, as they are copied to all the servers.
const maxScriptLength = 256 * 1024

var (
	dockerImage         = regexp.MustCompile(`^([A-Za-z0-9.-]+(:[0-9]+)?/)?[a-z0-9]+([._/-]+[a-z0-9]+)*(:\w[\w.-]{0,127})?(@[a-z0-9]+:[0-9a-f]{32,})?$`)
	kubernetesNamespace = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	pythonRequirement   = regexp.MustCompile(`^([A-Za-z0-9][\w.-]*\s*(\[[^\]]*\])?\s*([=<>!~;@(#].*)?|-.*|\S*[/\\]\S*.*)$`)
	httpCodes           = regexp.MustCompile(`^[1-5]\d\d(, *[1-5]\d\d)*,?$`)
)

// checkJobConfig finds the values the built-in executors and processors would reject, or
// silently ignore, when the job runs. It's not part of Validate because that also runs on
// the saved jobs, which must keep loading.
func checkJobConfig(j *Job) error {
	problems := credentialProblems(j.Executor, j.ExecutorConfig)
	problems = append(problems, executorConfigProblems(j.Executor, withoutCredentials(j.ExecutorConfig))...)
	if len(problems) > 0 {
		return jobError("executor_config", "%s", strings.Join(problems, "; "))
	}
	for name, config := range j.Processors {
		if _, err := strconv.ParseBool(config["forward"]); config["forward"] != "" && err != nil {
			return jobError("processors", "%s: forward is %q, use true or false", name, config["forward"])
		}
	}
	return checkJobNotifications(j)
}

// credentialProblems finds uses of credentials that would show them.
func credentialProblems(executor string, config map[string]string) []string {
	var problems []string
	if slices.Contains([]string{"shell", "docker", "kubernetes"}, executor) && credentialRef.MatchString(config["command"]) {
		problems = append(problems, `command can't have credentials. Add env with PASSWORD={{credential:name}}, and use "$PASSWORD" in the command`)
	}
	if file := config["env_file"]; file != "" && slices.Contains(envExecutors, executor) && credentialRef.FindString(file) != strings.TrimSpace(file) {
		problems = append(problems, "env_file must be a credential of type .env file, like {{credential:name}}")
	}
	for _, key := range []string{"script", "requirements"} {
		if executor == "python" && credentialRef.MatchString(config[key]) {
			problems = append(problems, key+` can't have credentials. For the script, add env with PASSWORD={{credential:name}} and use os.environ["PASSWORD"]. For private libraries, use index_url`)
		}
	}
	if config["debug"] != "" && hasCredentials(config) {
		problems = append(problems, "remove debug, it would write the credentials to the log of the node")
	}
	return problems
}

// withoutCredentials replaces the credentials, as their values are only known when the job runs.
func withoutCredentials(config map[string]string) map[string]string {
	res := map[string]string{}
	for key, value := range config {
		if !credentialRef.MatchString(value) {
			res[key] = value
		} else if value = credentialRef.ReplaceAllString(value, "x"); value != "x" {
			res[key] = value
		}
	}
	return res
}

func executorConfigProblems(executor string, config map[string]string) []string {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	// check calls valid with the value of each key that has one
	check := func(valid func(string) bool, help string, keys ...string) {
		for _, key := range keys {
			if value := config[key]; value != "" && !valid(value) {
				add("%s is %q, %s", key, value, help)
			}
		}
	}
	isBool := func(v string) bool { _, err := strconv.ParseBool(v); return err == nil }
	isTrueOrFalse := func(v string) bool { return v == "true" || v == "false" }
	isNumber := func(v string) bool { n, err := strconv.Atoi(v); return err == nil && n >= 0 }
	isSeconds := func(v string) bool { n, err := strconv.Atoi(v); return err == nil && n > 0 }
	isDuration := func(v string) bool { d, err := time.ParseDuration(v); return err == nil && d > 0 }
	isQuantity := func(v string) bool { q, err := resource.ParseQuantity(v); return err == nil && q.Sign() > 0 }
	isBase64 := func(v string) bool { _, err := base64.StdEncoding.DecodeString(v); return err == nil }
	isHeaders := func(v string) bool { return json.Unmarshal([]byte(v), &[]string{}) == nil }
	isRegexp := func(v string) bool { _, err := regexp.Compile(v); return err == nil }
	// The values of these aren't shown, because they can have passwords
	checkURL := func(key string, schemes ...string) {
		u, err := url.Parse(config[key])
		if config[key] == "" || err == nil && u.Host != "" && strings.Contains(" "+strings.Join(schemes, " ")+" ", " "+u.Scheme+" ") {
			return
		}
		add("%s is not valid, it must start with %s:// and have a host", key, strings.Join(schemes, ":// or "))
	}
	checkCommand := func(operatorHelp string) {
		parser := shellwords.NewParser()
		if _, err := parser.Parse(config["command"]); err != nil {
			add("command is not valid: %s. Check that each quote is closed", err)
		} else if parser.Position >= 0 {
			// The rest of the command would be ignored
			add("command can't use shell operators like |, >, & or ;. %s", operatorHelp)
		}
	}
	checkEnv := func() {
		for _, env := range strings.Split(config["env"], ",") {
			if env = strings.TrimSpace(env); env != "" && strings.Index(env, "=") < 1 {
				add("env has %q, each variable must be like KEY=value, separated by commas", env)
			}
		}
	}
	checkContainer := func() {
		checkCommand(`Wrap it in sh -c "..."`)
		checkEnv()
		check(dockerImage.MatchString, "use a name like alpine:3.20 or registry.example.com/team/app:1.0, in lowercase and without spaces", "image")
		check(isDuration, "it needs a number and a unit, like 30s, 10m or 1h", "timeout")
	}

	switch executor {
	case "shell":
		check(isBool, "use true or false", "shell")
		check(isBase64, "it must be encoded as base64", "payload")
		// Validate also checks these two, but alone
		check(func(v string) bool { _, err := time.ParseDuration(v); return err == nil }, "it needs a number and a unit, like 30s, 10m or 1h", "timeout")
		check(func(v string) bool { return validateMemoryLimit(v) == nil }, "use a size like 512MB or 1GB", "mem_limit")
		if shell, _ := strconv.ParseBool(config["shell"]); !shell {
			checkCommand("Set shell to true")
		}
	case "docker":
		checkContainer()
		for _, volume := range strings.Split(config["volumes"], ",") {
			if volume = strings.TrimSpace(volume); volume != "" && !strings.Contains(volume, ":") && !strings.HasPrefix(volume, "/") {
				add("volumes has %q, each one must be like /path/on/host:/path/in/container, separated by commas", volume)
			}
		}
	case "kubernetes":
		checkContainer()
		check(kubernetesNamespace.MatchString, "use only lowercase letters, numbers and dashes", "namespace")
		check(isQuantity, "use an amount like 500m or 2", "cpu")
		check(isQuantity, "use an amount like 256Mi or 1Gi", "memory")
	case "python":
		if strings.TrimSpace(config["script"]) == "" {
			add("script is empty, write the Python code to run")
		}
		if len(config["script"]) > maxScriptLength {
			add("script has %d KB, the maximum is %d KB", len(config["script"])/1024, maxScriptLength/1024)
		}
		for _, line := range strings.Split(config["requirements"], "\n") {
			if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") && !pythonRequirement.MatchString(line) {
				add("requirements has %q, put each library on its own line, like requests==2.32.3", line)
			}
		}
		checkURL("index_url", "http", "https")
		checkEnv()
		check(isBool, "use true or false", "cache")
		check(isDuration, "it needs a number and a unit, like 30s, 10m or 1h", "timeout")
	case "http":
		checkURL("url", "http", "https")
		check(regexp.MustCompile(`^[A-Za-z]+$`).MatchString, "use one like GET or POST", "method")
		check(isSeconds, "it must be a number of seconds without a unit, like 30", "timeout")
		check(isHeaders, `it must be a JSON list, like ["Content-Type: application/json"]`, "headers")
		check(httpCodes.MatchString, "use codes separated by commas, like 200,201", "expectCode")
		check(isRegexp, "it's not a valid regular expression", "expectBody")
		check(isBool, "use true or false", "tlsNoVerifyPeer")
	case "grpc":
		if v := config["url"]; v != "" && (strings.Contains(v, "://") || strings.Index(v, "/") < 1) {
			add("url must be like host:port/package.Service/Method, without http://")
		}
		check(isSeconds, "it must be a number of seconds without a unit, like 30", "timeout")
		check(isHeaders, `it must be a JSON list, like ["Name: value"]`, "headers")
		check(isNumber, "it must be the number of a gRPC code, like 0 for OK", "expectCode")
	case "kafka":
		check(func(v string) bool {
			for _, broker := range strings.Split(v, ",") {
				if _, port, err := net.SplitHostPort(broker); err != nil || port == "" {
					return false
				}
			}
			return true
		}, "each broker must be like host:9092, separated by commas without spaces", "brokerAddress")
		check(isTrueOrFalse, "use true or false", "tlsEnable", "tlsInsecureSkipVerify")
		if (config["saslUsername"] == "") != (config["saslPassword"] == "") {
			add("saslUsername and saslPassword must be set together")
		} else if m := config["saslMechanism"]; config["saslUsername"] != "" && m != "sha256" && m != "sha512" {
			add("saslMechanism is %q, use sha256 or sha512", m)
		}
	case "rabbitmq":
		checkURL("url", "amqp", "amqps")
		check(isBool, "use true or false", "queue.durable", "queue.auto_delete", "queue.exclusive")
		check(isTrueOrFalse, "use true or false", "queue.create")
		check(func(v string) bool { return v == "0" || v == "1" || v == "2" }, "use 1 (transient) or 2 (persistent)", "message.delivery_mode")
		check(isBase64, "it must be encoded as base64", "message.base64Body")
		if config["message.body"] != "" && config["message.base64Body"] != "" {
			add("use message.body or message.base64Body, not both")
		}
	case "gcppubsub":
		check(isBase64, "it must be encoded as base64", "data")
		check(func(v string) bool { return json.Unmarshal([]byte(v), &map[string]string{}) == nil },
			`it must be JSON with text values, like {"name": "value"}`, "attributes")
	}
	return problems
}
