package main

import "testing"

func TestDeploymentRollout(t *testing.T) {
	t.Parallel()

	var deployment deploymentState
	deployment.Metadata.Generation = 2
	deployment.Status.ObservedGeneration = 1
	deployment.Status.Conditions = []condition{{
		Type:    "Progressing",
		Status:  "False",
		Reason:  "ProgressDeadlineExceeded",
		Message: "rollout timed out",
	}}

	phase, _ := deploymentRollout(deployment)
	if phase != phaseProgressing {
		t.Fatalf("stale Deployment status gave phase %q", phase)
	}

	deployment.Status.ObservedGeneration = 2
	phase, message := deploymentRollout(deployment)
	if phase != phaseFailed || message != "rollout timed out" {
		t.Fatalf("expected deadline failure, got %q: %q", phase, message)
	}

	deployment.Status.Replicas = 1
	deployment.Status.UpdatedReplicas = 1
	deployment.Status.AvailableReplicas = 1
	phase, _ = deploymentRollout(deployment)
	if phase != phaseReady {
		t.Fatalf("expected available Deployment to be ready, got %q", phase)
	}
}
