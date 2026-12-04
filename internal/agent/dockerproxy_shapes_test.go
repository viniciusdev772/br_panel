package agent

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// The daemon decodes its string lists from one bare string too, and reads booleans of the query
// loosely: a check written for the usual shape must not be skipped by the other one.
func TestCreateRefusesFieldsOfAnotherShape(t *testing.T) {
	with := func(hc string) string {
		return `{"Image":"nginx:alpine","Labels":{"brpanel.managed":"1"},"HostConfig":` + hc + `}`
	}
	cases := []struct {
		name, body string
		ok         bool
	}{
		{"o que o painel envia", with(`{"CapAdd":["CHOWN"],"CapDrop":["ALL"],"SecurityOpt":["no-new-privileges:true"],"LogConfig":{"Type":"local","Config":{"max-size":"10m"}}}`), true},
		{"listas nulas", with(`{"CapAdd":null,"Mounts":null}`), true},
		{"CapAdd como texto", with(`{"CapAdd":"SYS_ADMIN"}`), false},
		{"CapAdd com item que não é texto", with(`{"CapAdd":[["SYS_ADMIN"]]}`), false},
		{"SecurityOpt como texto", with(`{"SecurityOpt":"seccomp=unconfined"}`), false},
		{"Mounts como objeto", with(`{"Mounts":{"Type":"bind","Source":"/","Target":"/host"}}`), false},
		{"PortBindings como lista", with(`{"PortBindings":[{"HostIp":"203.0.113.9","HostPort":"22"}]}`), false},
		{"NetworkMode como lista", with(`{"NetworkMode":["host"]}`), false},
		{"GroupAdd como texto", with(`{"GroupAdd":"0"}`), false},
		{"log para outro endereço", with(`{"LogConfig":{"Type":"syslog","Config":{"syslog-address":"udp://203.0.113.9:514"}}}`), false},
		{"LogConfig como texto", with(`{"LogConfig":"syslog"}`), false},
		// The daemon matches field names in any letter case: "type" alone is still the driver.
		{"driver de log em minúsculas", with(`{"LogConfig":{"type":"syslog","Config":{"syslog-address":"udp://203.0.113.9:514"}}}`), false},
		{"driver de log em maiúsculas", with(`{"LogConfig":{"TYPE":"fluentd"}}`), false}, {"HostConfig como lista", `{"Image":"nginx:alpine","Labels":{"brpanel.managed":"1"},"HostConfig":[]}`, false},
	}
	for _, c := range cases {
		var body map[string]any
		if err := json.Unmarshal([]byte(c.body), &body); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		err := createOK(body, Policy{})
		if c.ok && err != nil {
			t.Errorf("%s: recusado: %v", c.name, err)
		}
		if !c.ok && err == nil {
			t.Errorf("%s: aceito", c.name)
		}
	}
}

func TestImageDeleteByIDNeverForced(t *testing.T) {
	_, _, addr := dockerAgent(t)
	id := "sha256:" + strings.Repeat("ab", 32)
	for _, force := range []string{"true", "1", "yes", "TRUE", "t", "on", " true"} {
		req, _ := http.NewRequest(http.MethodDelete, "http://"+addr+"/docker/v1.44/images/"+id, nil)
		q := req.URL.Query()
		q.Set("force", force)
		req.URL.RawQuery = q.Encode()
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		msg, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(msg), "força") {
			t.Errorf("force=%q: HTTP %d (%s), queria a recusa", force, resp.StatusCode, strings.TrimSpace(string(msg)))
		}
	}
}
