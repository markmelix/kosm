package platform

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os/exec"
	"strconv"
	"strings"
)

//go:embed authentik_oidc.py
var authentikOIDCProgram string

var errAuthentikOIDC = errors.New("authentik OIDC reconciliation failed")

type authentikClient struct {
	ClientID     string `json:"clientId"`
	ClientSecret string `json:"clientSecret,omitempty"`
	Callback     string `json:"callback"`
	Inspect      bool   `json:"inspect"`
}

type clientSecret struct {
	Metadata struct {
		ResourceVersion string `json:"resourceVersion"`
	} `json:"metadata"`
	Data map[string]string `json:"data"`
}

func reconcileAuthentikLink(ctx context.Context, stack stack) error {
	var identity, argo module
	for _, component := range stack.Modules {
		switch component.Name {
		case authentikComponent:
			identity = component
		case argoCD:
			argo = component
		}
	}

	if argo.Argo == nil || argo.Argo.OIDC.ExternalClient ||
		argo.Argo.OIDC.Provider != authentikComponent {
		return nil
	}

	spec := argo.Argo.OIDC
	credential, err := readArgoClientSecret(ctx)
	if err != nil {
		return err
	}

	client := authentikClient{
		ClientID: spec.ClientID, ClientSecret: "",
		Callback: "https://" + argo.Argo.Host + "/auth/callback", Inspect: false,
	}
	client.ClientSecret, err = resolveArgoClientSecret(
		ctx,
		identity.Namespace,
		spec.ClientSecretKey,
		credential,
		client,
	)
	if err != nil {
		return err
	}

	_, err = runAuthentikOIDC(ctx, identity.Namespace, client)
	if err != nil {
		return err
	}

	log.Print("Reconciled the Authentik OAuth client for Argo CD")

	return nil
}

func readArgoClientSecret(ctx context.Context) (clientSecret, error) {
	out, err := secureKubectl(
		ctx,
		nil,
		"-n",
		argoNamespace,
		"get",
		"secret",
		"argocd-secret",
		"-o",
		"json",
	)
	if err != nil {
		return clientSecret{}, fmt.Errorf("%w: read Argo CD client Secret", errAuthentikOIDC)
	}

	var secret clientSecret
	err = json.Unmarshal(out, &secret)
	if err != nil || secret.Metadata.ResourceVersion == "" {
		return clientSecret{}, fmt.Errorf("%w: invalid Argo CD Secret", errAuthentikOIDC)
	}

	return secret, nil
}

func resolveArgoClientSecret(
	ctx context.Context, namespace, key string, secret clientSecret, client authentikClient,
) (string, error) {
	if value := secret.Data[key]; value != "" {
		decoded, err := base64.StdEncoding.DecodeString(value)
		if err != nil || len(decoded) == 0 {
			return "", fmt.Errorf("%w: invalid Argo CD client credential", errAuthentikOIDC)
		}

		return string(decoded), nil
	}

	client.Inspect = true
	exists, err := runAuthentikOIDC(ctx, namespace, client)
	if err != nil {
		return "", err
	}

	if exists {
		return "", fmt.Errorf(
			"%w: existing provider has no Argo CD credential in Kubernetes",
			errAuthentikOIDC,
		)
	}

	return createArgoClientSecret(ctx, key, secret.Metadata.ResourceVersion)
}

func createArgoClientSecret(ctx context.Context, key, resourceVersion string) (string, error) {
	password := rand.Text() + rand.Text()
	patch := []map[string]any{
		{"op": "test", "path": "/metadata/resourceVersion", valueKey: resourceVersion},
		{"op": "add", "path": "/stringData", valueKey: map[string]string{key: password}},
	}
	input, err := json.Marshal(patch)
	if err != nil {
		return "", errAuthentikOIDC
	}

	_, err = secureKubectl(ctx, input, "-n", argoNamespace, "patch", "secret", "argocd-secret",
		"--type=json", "--patch-file=/dev/stdin", "-o", "name")
	if err != nil {
		return "", fmt.Errorf("%w: save Argo CD client credential", errAuthentikOIDC)
	}

	return password, nil
}

func runAuthentikOIDC(ctx context.Context, namespace string, client authentikClient) (bool, error) {
	input, err := json.Marshal(
		client,
	) // #nosec G117 -- credential is sent only to Authentik over exec stdin.
	if err != nil {
		return false, errAuthentikOIDC
	}

	out, err := secureKubectl(
		ctx,
		input,
		"-n",
		namespace,
		"exec",
		"-i",
		"deployment/authentik-server",
		"--",
		"python",
		"-c",
		authentikOIDCProgram,
	)
	if err != nil {
		return false, fmt.Errorf(
			"%w: authentik-server must be ready with its bootstrap API token",
			errAuthentikOIDC,
		)
	}

	var result struct {
		OK     bool   `json:"ok"`
		Exists bool   `json:"exists"`
		Stage  string `json:"stage"`
	}

	err = json.Unmarshal(out, &result)
	if err != nil {
		return false, errAuthentikOIDC
	}

	if !result.OK {
		return false, fmt.Errorf("%w: %s", errAuthentikOIDC, result.Stage)
	}

	return result.Exists, nil
}

func secureKubectl(ctx context.Context, input []byte, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "kubectl")
	cmd.Args = append(cmd.Args, args...)

	out, err := command(cmd, input)
	if err != nil {
		return nil, errAuthentikOIDC
	}

	return out, nil
}

func adoptArgoClientID(ctx context.Context, stack *stack) error {
	for _, component := range stack.Modules {
		if component.Argo != nil && component.Argo.OIDC.AutoClientID {
			clientID, err := currentArgoClientID(ctx)
			if err != nil {
				return err
			}

			if clientID != "" {
				component.Argo.OIDC.ClientID = clientID

				return stack.linkArgo()
			}
		}
	}

	return nil
}

func currentArgoClientID(ctx context.Context) (string, error) {
	out, err := command(exec.CommandContext(ctx, "kubectl", "-n", argoNamespace, "get", "configmap",
		"argocd-cm", "--ignore-not-found", "-o=jsonpath={.data.oidc\\.config}"), nil)
	if err != nil {
		return "", fmt.Errorf("read existing Argo CD OIDC identity: %w", err)
	}

	for line := range strings.SplitSeq(string(out), "\n") {
		value, ok := strings.CutPrefix(strings.TrimSpace(line), "clientID:")
		if ok {
			value = strings.TrimSpace(value)
			decoded, decodeErr := strconv.Unquote(value)
			if decodeErr == nil {
				return decoded, nil
			}

			return strings.Trim(value, "'"), nil
		}
	}

	return "", nil
}
