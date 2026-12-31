package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
)

type LockScope struct {
	Namespace string
	Platform  bool
}

var errRequiredSecret = errors.New("required secret reference is unavailable")

func productKind(kind string) bool {
	switch kind {
	case "v1/ConfigMap",
		"v1/Service",
		"apps/v1/Deployment",
		"apps/v1/StatefulSet",
		"batch/v1/CronJob",
		"batch/v1/Job",
		"networking.k8s.io/v1/Ingress",
		"policy/v1/PodDisruptionBudget",
		"autoscaling/v2/HorizontalPodAutoscaler":
		return true
	default:
		return false
	}
}

func DeployLock(ctx context.Context, filename string, scope LockScope) error {
	plan, entries, err := lockedManifests(filename, scope)
	if err != nil {
		return err
	}

	return reconcileLock(ctx, plan, entries, settings{}, scope, syncMode)
}

func DiffLock(ctx context.Context, filename string, scope LockScope) error {
	plan, entries, err := lockedManifests(filename, scope)
	if err != nil {
		return err
	}

	return reconcileLock(ctx, plan, entries, settings{}, scope, checkMode)
}

func reconcileLock(
	ctx context.Context,
	plan lockedPlan,
	entries []manifest,
	config settings,
	scope LockScope,
	mode applyMode,
) error {
	err := verifyAdoptionPlan(config, entries, mode)
	if err != nil {
		return err
	}

	err = checkSecretReferences(ctx, plan.Secrets, scope)
	if err != nil {
		return err
	}

	err = plan.Integrations.preflight(ctx, scope, mode)
	if err != nil {
		return err
	}

	err = applyStack(ctx, entries, mode)
	if err != nil || mode.dryRun() {
		return err
	}

	return plan.Integrations.reconcile(ctx)
}

func StatusLock(ctx context.Context, filename string, scope LockScope) error {
	_, entries, err := lockedManifests(filename, scope)
	if err != nil {
		return err
	}

	for _, entry := range entries {
		get := exec.CommandContext(ctx, "kubectl", "get", "-f", "-")
		if entry.namespace != "" {
			get.Args = append(get.Args, "-n", entry.namespace)
		}

		output, err := command(get, entry.data)
		if err != nil {
			return fmt.Errorf("status for %s: %w", entry.name, err)
		}

		_, err = fmt.Fprint(os.Stdout, string(output))
		if err != nil {
			return fmt.Errorf("write status: %w", err)
		}
	}

	return nil
}

func lockedManifests(filename string, scope LockScope) (lockedPlan, []manifest, error) {
	var plan lockedPlan

	if scope.Platform == (scope.Namespace != "") {
		return plan, nil, errLockScope
	}

	plan, err := readLock(filename)
	if err != nil {
		return plan, nil, err
	}

	result := make([]manifest, 0, len(plan.Objects))
	seen := make(map[string]bool, len(plan.Objects))
	for _, object := range plan.Objects {
		err := validateLockedObject(object, scope, seen)
		if err != nil {
			return plan, nil, err
		}

		data, err := json.Marshal(object.Object)
		if err != nil {
			return plan, nil, fmt.Errorf("encode locked resource: %w", err)
		}

		result = append(result, manifest{
			name:           object.Identity,
			data:           data,
			namespace:      object.Namespace,
			waitForArgoAPI: object.WaitForArgoAPI,
		})
	}

	return plan, result, nil
}

func validateLockedObject(resource lockedObject, scope LockScope, seen map[string]bool) error {
	object := resource.Object
	actual := objectIdentity(object, resource.Namespace)
	if actual == "" || resource.Identity != actual || seen[actual] {
		return fmt.Errorf("%w: %s", errLockObject, resource.Identity)
	}

	if object[kindKey] == secretKind && (object["data"] != nil || object["stringData"] != nil) {
		return fmt.Errorf("%w: credential material in %s", errLockObject, actual)
	}

	if !scope.Platform {
		namespace, _ := mapping(object[metadataKey])["namespace"].(string)
		if namespace == "" {
			namespace = resource.Namespace
		}

		kind := fmt.Sprintf("%s/%s", object[apiVersionKey], object[kindKey])
		if !productKind(kind) || namespace != scope.Namespace ||
			resource.Namespace != scope.Namespace ||
			resource.WaitForArgoAPI {
			return fmt.Errorf("%w: %s", errLockObject, actual)
		}
	}

	err := rewriteImages(object, func(image string) (string, error) {
		if !isPinnedImage(image) {
			return "", fmt.Errorf("%w: unpinned image in %s", errLockObject, actual)
		}

		return image, nil
	})
	if err != nil {
		return err
	}

	seen[actual] = true

	return nil
}

func checkSecretReferences(
	ctx context.Context,
	references []secretReference,
	scope LockScope,
) error {
	for _, reference := range references {
		if reference.Namespace == "" || reference.Name == "" ||
			(!scope.Platform && reference.Namespace != scope.Namespace) {
			return fmt.Errorf("%w: Secret reference", errLockObject)
		}

		_, err := secureKubectl(
			ctx,
			nil,
			"get",
			"secret",
			"--namespace="+reference.Namespace,
			"-o",
			"name",
			"--",
			reference.Name,
		)
		if err != nil {
			return fmt.Errorf(
				"%w: %s/%s", errRequiredSecret,
				reference.Namespace,
				reference.Name,
			)
		}
	}

	return nil
}
