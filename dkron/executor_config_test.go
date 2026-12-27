package dkron

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestExecutorConfigProblems(t *testing.T) {
	type config map[string]string
	for _, test := range []struct {
		executor string
		config   config
		want     []string
	}{
		{"shell", config{"command": "echo hi | cat", "shell": "true", "timeout": "30s"}, nil},
		{"shell", config{"command": "echo hi | cat", "shell": "false"}, []string{"Set shell to true"}},
		{"shell", config{"command": `echo "hi`}, []string{"each quote is closed"}},
		{"shell", config{"command": "true", "shell": "yes", "payload": "%%"}, []string{`shell is "yes"`, "payload"}},
		{"docker", config{"image": "alpine", "command": `sh -c "echo hi | cat"`, "env": "A=1, B=x=y", "volumes": "/a:/b,name:/c,/d", "timeout": "10m"}, nil},
		{"docker", config{"image": "localhost:5000/team/my_app-x:1.0"}, nil},
		{"docker", config{"image": "registry.example.com/a@sha256:29e6f3457fe01b1c5798903e9baa06eff815a8cdbab753ae3cbfd3dbc30df759"}, nil},
		{"docker", config{"image": "Alpine", "command": "echo a > b", "env": "A", "volumes": "data", "timeout": "10"},
			[]string{`sh -c "..."`, `env has "A"`, `image is "Alpine"`, `timeout is "10"`, `volumes has "data"`}},
		{"docker", config{"image": "alpine 3", "timeout": "-1s"}, []string{"image", "timeout"}},
		{"python", config{"script": "print(1)", "requirements": "requests==2.32.3\n# comment\n\nuvicorn[standard]>=0.30,<1 ; python_version > '3.8'\npandas\n--pre\nx @ https://example.com/x.whl\nhttps://example.com/y.whl", "index_url": "https://a:b@pypi.example.com/simple", "env": "A=1", "cache": "false", "timeout": "10m"}, nil},
		{"python", config{"requirements": "requests, pandas\nnumpy scipy", "index_url": "pypi.org", "env": "A", "cache": "si", "timeout": "10"},
			[]string{"script is empty", `"requests, pandas"`, `"numpy scipy"`, "index_url is not valid", `env has "A"`, `cache is "si"`, `timeout is "10"`}},
		{"kubernetes", config{"image": "alpine", "namespace": "dkron", "cpu": "500m", "memory": "256Mi", "timeout": "1h"}, nil},
		{"kubernetes", config{"image": "alpine", "namespace": "My_ns", "cpu": "lots", "memory": "256MB"}, []string{"namespace", "cpu", "memory"}},
		{"http", config{"method": "GET", "url": "https://example.com/a?b=c", "timeout": "30", "expectCode": "200, 201", "expectBody": "ok.*", "headers": `["A: b"]`, "tlsNoVerifyPeer": "false"}, nil},
		{"http", config{"method": "GET IT", "url": "example.com", "timeout": "30s", "expectCode": "2xx", "expectBody": "(", "headers": `{"A":"b"}`, "tlsNoVerifyPeer": "no"},
			[]string{"url", "method", "timeout", "headers", "expectCode", "expectBody", "tlsNoVerifyPeer"}},
		{"grpc", config{"url": "localhost:9000/pkg.Service/Method", "timeout": "30", "expectCode": "0"}, nil},
		{"grpc", config{"url": "http://localhost/x", "timeout": "1m", "expectCode": "OK"}, []string{"url", "timeout", "expectCode"}},
		{"kafka", config{"brokerAddress": "a:9092,b:9092", "topic": "t"}, nil},
		{"kafka", config{"brokerAddress": "a", "tlsEnable": "1", "saslUsername": "u"}, []string{"brokerAddress", "tlsEnable", "set together"}},
		{"kafka", config{"saslUsername": "u", "saslPassword": "p", "saslMechanism": "plain"}, []string{"saslMechanism"}},
		{"rabbitmq", config{"url": "amqp://guest:guest@localhost:5672/", "queue.create": "false", "message.delivery_mode": "2"}, nil},
		{"rabbitmq", config{"url": "localhost", "queue.durable": "x", "message.body": "a", "message.base64Body": "YQ=="}, []string{"url", "queue.durable", "not both"}},
		{"gcppubsub", config{"data": "aGk=", "attributes": `{"a":"b"}`}, nil},
		{"gcppubsub", config{"data": "hi!", "attributes": `{"a":1}`}, []string{"data", "attributes"}},
		{"custom", config{"timeout": "x"}, nil},
	} {
		got := executorConfigProblems(test.executor, test.config)
		if assert.Len(t, got, len(test.want), "%s %v: %q", test.executor, test.config, got) {
			for i := range got {
				assert.Contains(t, got[i], test.want[i])
			}
		}
	}
	// Passwords in addresses are not repeated
	assert.NotContains(t, executorConfigProblems("rabbitmq", config{"url": "http://user:secret@host"})[0], "secret")
}
