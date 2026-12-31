package platform

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"os/exec"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

type applyMode string

const (
	syncMode        applyMode = "sync"
	checkMode       applyMode = "check"
	adoptMode       applyMode = "adopt"
	checkAdoptMode  applyMode = "check-adoption"
	deploymentKind            = "Deployment"
	statefulSetKind           = "StatefulSet"
	secretKind                = "Secret"
)

var (
	errAdoptionPlan = errors.New(
		"adoption requires the fingerprint from check-adoption and the expected Git revision",
	)
	errDuplicateObject = errors.New("resource appears more than once in the platform plan")
	errInvalidObject   = errors.New("resource has no group, kind or name")
)

var (
	conflictManager  = regexp.MustCompile(`(?m)[0-9]+ conflicts? with "[A-Za-z0-9._:/-]+"`)
	conflictField    = regexp.MustCompile(`(?m)^- \.[A-Za-z0-9_./:\[\]"=-]+$`)
	conflictResource = regexp.MustCompile(
		`(?m)^Name: "[A-Za-z0-9._-]+", Namespace: "[A-Za-z0-9._-]*"`,
	)
	errRenderedResource = errors.New("could not decode rendered resource")
	errLiveInventory    = errors.New("could not read live inventory")
	errInventoryJSON    = errors.New("invalid Kubernetes JSON inventory")
)

func applyCommand(cmd *exec.Cmd, data []byte) ([]byte, error) {
	var stderr bytes.Buffer
	cmd.Stdin = bytes.NewReader(data)
	cmd.Stderr = &stderr

	output, err := cmd.Output()
	if err == nil {
		return output, nil
	}

	text := stderr.String()
	details := conflictManager.FindAllString(text, -1)
	if len(details) == 0 {
		return nil, fmt.Errorf("kubernetes apply rejected the resource batch: %w", err)
	}

	details = append(details, conflictResource.FindAllString(text, -1)...)
	details = append(details, conflictField.FindAllString(text, -1)...)

	return nil, fmt.Errorf("kubernetes apply conflict: %s: %w", strings.Join(details, "; "), err)
}

type planObject map[string]any

type objectReview struct {
	Identity string         `json:"identity"`
	Action   string         `json:"action"`
	Fields   []string       `json:"fields,omitempty"`
	Before   map[string]any `json:"before,omitempty"`
	After    map[string]any `json:"after,omitempty"`
}

func (mode applyMode) dryRun() bool {
	return mode == checkMode || mode == checkAdoptMode
}

func (mode applyMode) force() bool {
	return mode == adoptMode || mode == checkAdoptMode
}

func adoptionFingerprint(manifests []manifest) (string, error) {
	inventory := make(map[string]planObject)
	for _, entry := range manifests {
		decoder := yaml.NewDecoder(bytes.NewReader(entry.data))
		for {
			var object planObject
			err := decoder.Decode(&object)
			if errors.Is(err, io.EOF) {
				break
			}

			if err != nil {
				return "", fmt.Errorf("%w: %s", errRenderedResource, entry.name)
			}

			err = addPlanObject(inventory, object, entry.namespace)
			if err != nil {
				return "", fmt.Errorf("inventory %s: %w", entry.name, err)
			}
		}
	}

	encoded, err := json.Marshal(inventory)
	if err != nil {
		return "", fmt.Errorf("encode adoption inventory: %w", err)
	}

	return fmt.Sprintf("%x", sha256.Sum256(encoded)), nil
}

func addPlanObject(inventory map[string]planObject, object planObject, namespace string) error {
	if len(object) == 0 {
		return nil
	}

	if object[kindKey] == "List" {
		for _, item := range array(object["items"]) {
			err := addPlanObject(inventory, mapping(item), namespace)
			if err != nil {
				return err
			}
		}

		return nil
	}

	identity := objectIdentity(object, namespace)
	if identity == "" {
		return errInvalidObject
	}

	if _, exists := inventory[identity]; exists {
		return fmt.Errorf("%w: %s", errDuplicateObject, identity)
	}

	redacted := maps.Clone(object)
	if redacted[kindKey] == secretKind {
		delete(redacted, "data")
		delete(redacted, "stringData")
	}

	inventory[identity] = redacted

	return nil
}

func objectIdentity(object planObject, namespace string) string {
	version, _ := object[apiVersionKey].(string)
	kind, _ := object[kindKey].(string)
	metadata := mapping(object[metadataKey])
	name, _ := metadata["name"].(string)
	if version == "" || kind == "" || name == "" {
		return ""
	}

	group, _, found := strings.Cut(version, "/")
	if !found {
		group = "core"
	}

	if declared, ok := metadata["namespace"].(string); ok {
		namespace = declared
	}

	return strings.Join([]string{group, kind, namespace, name}, "/")
}

func reviewManifest(ctx context.Context, entry manifest, preview []byte) error {
	live := exec.CommandContext(
		ctx,
		"kubectl",
		"get",
		"--ignore-not-found",
		"-f",
		"-",
		"-o",
		"json",
	)
	if entry.namespace != "" {
		live.Args = append(live.Args, "--namespace="+entry.namespace)
	}

	output, err := command(live, entry.data)
	if err != nil {
		return fmt.Errorf("%w: %s", errLiveInventory, entry.name)
	}

	return logObjectDiff(output, preview)
}

func logObjectDiff(live, preview []byte) error {
	before, err := decodeInventory(live)
	if err != nil {
		return err
	}

	after, err := decodeInventory(preview)
	if err != nil {
		return err
	}

	for _, identity := range slices.Sorted(maps.Keys(after)) {
		review := compareObjects(identity, before[identity], after[identity])
		encoded, err := json.Marshal(review)
		if err != nil {
			return fmt.Errorf("encode review for %s: %w", identity, err)
		}

		log.Printf("Plan resource %s", encoded)
	}

	return nil
}

func decodeInventory(data []byte) (map[string]planObject, error) {
	inventory := make(map[string]planObject)
	decoder := json.NewDecoder(bytes.NewReader(data))
	for {
		var object planObject
		err := decoder.Decode(&object)
		if errors.Is(err, io.EOF) {
			return inventory, nil
		}

		if err != nil {
			return nil, errInventoryJSON
		}

		err = addPlanObject(inventory, object, "")
		if err != nil {
			return nil, err
		}
	}
}

func compareObjects(identity string, before, after planObject) objectReview {
	review := objectReview{
		Identity: identity,
		Action:   "unchanged",
		Fields:   nil,
		Before:   nil,
		After:    nil,
	}
	if before == nil {
		review.Action = createKey
		review.After = reviewProjection(after)

		return review
	}

	oldFields, newFields := comparableFields(before), comparableFields(after)
	for _, field := range slices.Sorted(maps.Keys(oldFields)) {
		if !reflect.DeepEqual(oldFields[field], newFields[field]) {
			review.Fields = append(review.Fields, field)
		}

		delete(newFields, field)
	}

	review.Fields = append(review.Fields, slices.Sorted(maps.Keys(newFields))...)
	if len(review.Fields) > 0 {
		review.Action = "update"
		review.Before = reviewProjection(before)
		review.After = reviewProjection(after)
	}

	return review
}

func comparableFields(object planObject) planObject {
	fields := maps.Clone(object)
	delete(fields, "status")
	metadata := mapping(object[metadataKey])
	fields[metadataKey] = planObject{
		"labels":      metadata["labels"],
		"annotations": metadata["annotations"],
	}

	return fields
}

func reviewProjection(object planObject) map[string]any {
	spec := mapping(object["spec"])
	switch object[kindKey] {
	case "Service":
		return map[string]any{"selector": spec["selector"], "ports": spec["ports"]}
	case "PersistentVolumeClaim":
		return claimProjection(spec)
	case statefulSetKind, deploymentKind:
		claims := make(map[string]any)
		for _, item := range array(spec["volumeClaimTemplates"]) {
			claim := mapping(item)
			name, _ := mapping(claim[metadataKey])["name"].(string)
			claims[name] = claimProjection(mapping(claim["spec"]))
		}

		return map[string]any{
			"claimTemplates": claims,
			"retention":      spec["persistentVolumeClaimRetentionPolicy"],
		}
	case "Role", "ClusterRole":
		return map[string]any{"rules": object["rules"]}
	case "RoleBinding", "ClusterRoleBinding":
		return map[string]any{"roleRef": object["roleRef"], "subjects": object["subjects"]}
	default:
		return nil
	}
}

func claimProjection(spec planObject) map[string]any {
	return map[string]any{
		"volumeName":       spec["volumeName"],
		"storageClassName": spec["storageClassName"],
		"accessModes":      spec["accessModes"],
		"requestedStorage": mapping(mapping(spec["resources"])["requests"])["storage"],
	}
}

func mapping(value any) planObject {
	if result, ok := value.(planObject); ok {
		return result
	}

	result, _ := value.(map[string]any)

	return result
}

func array(value any) []any {
	result, _ := value.([]any)

	return result
}
