package main

import (
	"testing"

	"github.com/markmelix/kosm/internal/api"
)

func TestRolloutHistoryIsBoundedAndStable(t *testing.T) {
	t.Parallel()

	var service api.Service
	service.Spec.Source.Commit = "commit"
	service.Status.Phase = phaseReady

	for generation := int64(1); generation <= 40; generation++ {
		service.Metadata.Generation = generation
		recordRelease(service, &service.Status)
	}

	history := service.Status.History
	if len(history) != 30 || history[0].ID != 40 || history[29].ID != 11 {
		t.Fatalf("unexpected history: %+v", history)
	}

	recordRelease(service, &service.Status)
	if len(service.Status.History) != 30 || service.Status.History[0] != history[0] {
		t.Fatalf("reconciling the same rollout altered history: %+v", service.Status.History)
	}
}
