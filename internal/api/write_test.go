// Package api_test checks the serialized HTTP and Kubernetes contracts.
package api_test

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/markmelix/kosm/internal/api"
)

func TestDesiredServiceJSON(t *testing.T) {
	t.Parallel()

	var release api.ReleaseRequest
	release.Image = "registry/demo"
	release.Port = 8080
	release.ResourceVersion = "17"

	requireJSON(t, api.NewDesiredService("demo", release), `{
		"apiVersion":"platform.kosm.io/v1alpha1",
		"kind":"KosmService",
		"metadata":{"name":"demo","resourceVersion":"17"},
		"spec":{"postgresPaused":false,"image":"registry/demo","port":8080}
	}`)
}

func TestReleasePatchJSON(t *testing.T) {
	t.Parallel()

	var spec api.Spec
	spec.Image = "registry/demo"
	spec.Port = 8080
	spec.Domain = "example.org"

	requireJSON(t, api.NewReleasePatch("17", spec), `{
		"metadata":{"resourceVersion":"17"},
		"spec":{"image":"registry/demo","port":8080,"domain":"example.org",
			"postgres":null,"retention":null,"postgresPaused":false,"source":null,"actor":null,"privateSource":false}
	}`)
}

func TestStatusAndFinalizerPatchJSON(t *testing.T) {
	t.Parallel()

	var status api.Status
	status.ObservedGeneration = 3

	requireJSON(t, api.NewStatusPatch("17", status), `{
		"metadata":{"resourceVersion":"17"},
		"status":{"postgresReady":false,"observedGeneration":3,"phase":"",
			"message":"","url":"","current":null,"previous":null}
	}`)
	requireJSON(t, api.NewFinalizersPatch("17", []string{}), `{
		"metadata":{"resourceVersion":"17","finalizers":[]}
	}`)
}

func TestServiceOmitsZeroStatus(t *testing.T) {
	t.Parallel()

	var service api.Service
	requireJSON(t, service, `{
		"apiVersion":"","kind":"","metadata":{"name":""},
		"spec":{"postgresPaused":false,"image":"","port":0}
	}`)
}

func requireJSON(t *testing.T, value any, want string) {
	t.Helper()

	actual, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}

	var gotJSON, wantJSON map[string]any
	if json.Unmarshal(actual, &gotJSON) != nil || json.Unmarshal([]byte(want), &wantJSON) != nil {
		t.Fatal("invalid JSON")
	}

	if !reflect.DeepEqual(gotJSON, wantJSON) {
		t.Fatalf("got %s, want %s", actual, want)
	}
}

func TestGitReleasePatchJSON(t *testing.T) {
	t.Parallel()

	var spec api.Spec
	spec.Source = api.GitSource{Repository: "example/project", Commit: "commit", Directory: "app"}
	spec.Actor = "issuer\nsubject"
	spec.Image = "registry/demo"
	spec.Port = 8080

	requireJSON(t, api.NewReleasePatch("17", spec), `{
		"metadata":{"resourceVersion":"17"},
		"spec":{"image":"registry/demo","port":8080,"domain":null,
			"postgres":null,"retention":null,"postgresPaused":false,
			"source":{"repository":"example/project","commit":"commit","directory":"app"},
			"actor":"issuer\nsubject","privateSource":false}
	}`)
}

func TestGitReleasePatchClearsDirectory(t *testing.T) {
	t.Parallel()

	var spec api.Spec
	spec.Source = api.GitSource{Repository: "example/project", Commit: "commit", Directory: ""}

	requireJSON(t, api.NewReleasePatch("17", spec), `{
		"metadata":{"resourceVersion":"17"},
		"spec":{"image":"","port":0,"domain":null,
			"postgres":null,"retention":null,"postgresPaused":false,
			"source":{"repository":"example/project","commit":"commit","directory":""},
			"actor":null,"privateSource":false}
	}`)
}
