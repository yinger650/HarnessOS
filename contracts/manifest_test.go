package contracts

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func example(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "examples", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRoundTrip(t *testing.T) {
	for _, name := range []string{"worker.yaml", "job.yaml", "managed.yaml", "onepage.json"} {
		t.Run(name, func(t *testing.T) {
			raw := example(t, name)
			var expected, got any
			if err := yaml.Unmarshal(raw, &expected); err != nil {
				t.Fatal(err)
			}
			var typed any
			var err error
			if strings.HasSuffix(name, ".json") {
				typed = new(Snapshot)
				err = json.Unmarshal(raw, typed)
			} else {
				typed, err = ParseManifest(bytes.NewReader(raw))
			}
			if err != nil {
				t.Fatal(err)
			}
			b, err := json.Marshal(typed)
			if err != nil {
				t.Fatal(err)
			}
			if err = yaml.Unmarshal(b, &got); err != nil || !reflect.DeepEqual(got, expected) {
				t.Fatalf("round trip changed fields: %s", b)
			}
		})
	}
}

func TestRejectInvalid(t *testing.T) {
	raw := string(example(t, "worker.yaml"))
	for i, data := range []string{
		raw + "id: duplicate\n", raw + "---\n{}", raw + "unknown: anything\n",
		raw + "flag: &bad true\n", strings.Replace(raw, "fixture-worker", "!!str fixture-worker", 1),
		strings.Replace(raw, "fixture-worker", "../other", 1),
		strings.Replace(raw, "fixture-worker", `"fixture-worker\n"`, 1),
		strings.Replace(raw, "/opt/hos-demo/worker", "/opt/../unsafe", 1),
		strings.Replace(raw, "hos.dev/v1", "hos.dev/v2", 1),
		strings.Split(raw, "onePage:")[0], strings.Repeat(" ", 65537),
		strings.Replace(raw, "dependsOn: []", "dependsOn: [fixture-worker]", 1),
	} {
		if _, err := ParseManifest(strings.NewReader(data)); err == nil {
			t.Errorf("accepted invalid case %d", i)
		}
	}
	if _, err := ParseManifest(strings.NewReader(strings.Split(raw, "profile:")[0])); err != nil {
		t.Errorf("legacy manifest rejected: %v", err)
	}
}

func TestLiteralArguments(t *testing.T) {
	literal := "$(echo changed); * | > &"
	data := strings.Replace(string(example(t, "worker.yaml")), "--foreground", literal, 1)
	parsed, err := ParseManifest(strings.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	worker, ok := parsed.(*Worker)
	if !ok || len(worker.Argv) != 2 {
		t.Fatal("expected worker with two arguments")
	}
	// The program and format are fixed by the test, never taken from the manifest.
	out, err := exec.Command("/usr/bin/printf", "%s", worker.Argv[1]).Output()
	if err != nil || string(out) != literal {
		t.Fatalf("lost literal: %q %v", out, err)
	}
}

func TestEmbeddedSchemaCompiles(t *testing.T) {
	if _, err := compileSchema(); err != nil {
		t.Fatal(err)
	}
}
