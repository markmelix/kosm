package main

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/markmelix/kosm/internal/api"
)

func TestDashboardRollbackUsesSelectedRelease(t *testing.T) {
	t.Parallel()

	var view dashboardReleaseView
	view.name = "demo"
	view.service.Metadata.Generation = 7
	view.service.Metadata.ResourceVersion = "42"
	view.service.Status.History = []api.ReleaseRecord{
		{ID: 7, Phase: "Ready", Spec: api.Spec{}, At: ""},
		{ID: 6, Phase: "Failed", Spec: api.Spec{}, At: ""},
		{ID: 5, Phase: "Ready", Spec: api.Spec{}, At: ""},
	}
	var requested api.RollbackRequest
	rollback := func(name string, options api.RollbackRequest) tea.Cmd {
		if name != view.name {
			t.Fatalf("rolled back service %q, want %q", name, view.name)
		}

		requested = options

		return nil
	}

	view.key("enter", nil, rollback)
	if view.confirm {
		t.Fatal("current release should not open rollback confirmation")
	}

	view.key("down", nil, rollback)
	view.key("enter", nil, rollback)
	if view.confirm {
		t.Fatal("failed release should not open rollback confirmation")
	}

	view.key("down", nil, rollback)
	view.key("enter", nil, rollback)
	if !view.confirm || requested.ReleaseID != 0 {
		t.Fatal("expected confirmation before making a rollback request")
	}

	view.key("y", nil, rollback)
	if requested.ReleaseID != 5 || requested.ResourceVersion != "42" {
		t.Fatalf("unexpected rollback: %+v", requested)
	}
}
