package main

import (
	"testing"

	"github.com/markmelix/kosm/internal/api"
)

func TestSelectSuccessfulRelease(t *testing.T) {
	t.Parallel()

	var service api.Service
	service.Metadata.Generation = 5
	service.Status.History = []api.ReleaseRecord{
		releaseRecord(5, "Failed", "bad"),
		releaseRecord(4, "Ready", "new"),
		releaseRecord(3, "Ready", "old"),
	}

	tests := []struct {
		options api.RollbackRequest
		commit  string
	}{
		{options: api.RollbackRequest{}, commit: "new"},
		{
			options: api.RollbackRequest{ReleaseID: 3, Commit: "", ResourceVersion: ""},
			commit:  "old",
		},
		{
			options: api.RollbackRequest{ReleaseID: 0, Commit: "old", ResourceVersion: ""},
			commit:  "old",
		},
		{options: api.RollbackRequest{ReleaseID: 5, Commit: "", ResourceVersion: ""}, commit: ""},
	}

	for _, test := range tests {
		spec, found := rollbackTarget(service, test.options)
		if found != (test.commit != "") || spec.Source.Commit != test.commit {
			t.Fatalf(
				"options %+v selected %q, want %q",
				test.options,
				spec.Source.Commit,
				test.commit,
			)
		}
	}
}

func releaseRecord(id int64, phase, commit string) api.ReleaseRecord {
	var spec api.Spec
	spec.Source.Commit = commit

	return api.ReleaseRecord{ID: id, Phase: phase, Spec: spec, At: ""}
}
