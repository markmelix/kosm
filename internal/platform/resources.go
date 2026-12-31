package platform

import (
	"encoding/json"
	"fmt"
	"io"

	"k8s.io/apimachinery/pkg/api/resource"
)

type quantityTotals map[string]resource.Quantity

func Resources(filename string, out io.Writer) error {
	plan, err := readLock(filename)
	if err != nil {
		return err
	}

	totals := make(map[string]quantityTotals)
	for _, entry := range plan.Objects {
		replicas, pod := replicatedPod(entry.Object)
		if pod == nil {
			continue
		}

		namespace := objectNamespace(mapping(entry.Object[metadataKey]), entry.Namespace)
		if totals[namespace] == nil {
			totals[namespace] = make(quantityTotals)
		}

		err := addPodRequests(totals[namespace], pod, replicas)
		if err != nil {
			return fmt.Errorf("resources for %s: %w", entry.Identity, err)
		}
	}

	err = json.NewEncoder(out).Encode(totals)
	if err != nil {
		return fmt.Errorf("write resource requests: %w", err)
	}

	return nil
}

func replicatedPod(object planObject) (int64, planObject) {
	spec := mapping(object["spec"])

	switch object[kindKey] {
	case deploymentKind, statefulSetKind, "ReplicaSet":
		replicas, ok := spec["replicas"].(float64)
		if !ok {
			replicas = 1
		}

		return int64(replicas), mapping(mapping(spec["template"])["spec"])
	case "Pod":
		return 1, spec
	default:
		return 0, nil
	}
}

func addPodRequests(totals quantityTotals, pod planObject, replicas int64) error {
	podRequests := make(quantityTotals)
	for _, container := range array(pod["containers"]) {
		for name, requested := range mapping(mapping(mapping(container)[resourcesKey])[requestsKey]) {
			value, ok := requested.(string)
			if !ok {
				value = fmt.Sprint(requested)
			}

			quantity, err := resource.ParseQuantity(value)
			if err != nil {
				return errResourceQuantity
			}

			total := podRequests[name]
			total.Add(quantity)
			podRequests[name] = total
		}
	}

	for name, quantity := range podRequests {
		quantity.Mul(replicas)
		total := totals[name]
		total.Add(quantity)
		totals[name] = total
	}

	return nil
}
