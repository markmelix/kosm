package platform

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
)

var (
	errLostRedis = errors.New(
		"restore the existing argo CD redis secret before reconciling its deployment",
	)
	errLockedRedis = errors.New(
		"argo CD adoption requires its existing argocd-redis secret",
	)
	errLockedOIDC = errors.New(
		"the live Argo CD client ID differs from the locked OIDC relationship",
	)
)

func compileIntegrations(config stack) integrationPlan {
	var plan integrationPlan
	for _, component := range config.Modules {
		if component.Identity != nil {
			plan.AuthentikNamespace = component.Namespace
			if component.Identity.Database.Host == "" {
				plan.AuthentikBootstrapNamespace = component.Namespace
			}
		}

		if component.Argo != nil {
			plan.ArgoRequiresRedis = true
			if component.Argo.OIDC.Provider == authentikComponent &&
				!component.Argo.OIDC.ExternalClient {
				plan.ArgoHost = component.Argo.Host
				plan.ArgoOIDCClientID = component.Argo.OIDC.ClientID
				plan.ArgoOIDCSecretKey = component.Argo.OIDC.ClientSecretKey
			}
		}
	}

	return plan
}

func (plan integrationPlan) preflight(ctx context.Context, scope LockScope, mode applyMode) error {
	if plan == (integrationPlan{}) {
		return nil
	}

	if !scope.Platform {
		return fmt.Errorf("%w: platform integrations", errLockObject)
	}

	if plan.ArgoRequiresRedis {
		err := preflightLockedRedis(ctx, mode)
		if err != nil {
			return err
		}
	}

	if plan.ArgoOIDCClientID != "" {
		clientID, err := currentArgoClientID(ctx)
		if err != nil {
			return err
		}

		if clientID != "" && clientID != plan.ArgoOIDCClientID {
			return errLockedOIDC
		}

		log.Print("Authentik OIDC reconciliation will run after applying the locked resources")
	}

	if plan.AuthentikBootstrapNamespace != "" {
		log.Print("Authentik bootstrap will ensure its runtime credentials")
		if !mode.dryRun() {
			return initializeAuthentik(ctx, plan.AuthentikBootstrapNamespace)
		}
	}

	return nil
}

func preflightLockedRedis(ctx context.Context, mode applyMode) error {
	exists, err := lockedRedisExists(ctx)
	if err != nil {
		return err
	}

	if exists {
		log.Print("Argo Redis initialization skipped because argocd-redis exists")

		return nil
	}

	if mode.force() {
		return errLockedRedis
	}

	active, err := lockedArgoResourceExists(ctx, "deployment", "argo-cd-argocd-redis")
	if err != nil {
		return err
	}

	if active {
		return errLostRedis
	}

	log.Print("Argo Redis initialization will create argocd-redis because it is absent")
	if mode.dryRun() {
		return nil
	}

	return createLockedRedisSecret(ctx)
}

func lockedRedisExists(ctx context.Context) (bool, error) {
	return lockedArgoResourceExists(ctx, secretKey, "argocd-redis")
}

func lockedArgoResourceExists(ctx context.Context, kind, name string) (bool, error) {
	output, err := secureKubectl(ctx, nil, "get", kind, name,
		"--ignore-not-found", "-n", argoNamespace, "-o", "name")
	if err != nil {
		return false, err
	}

	return len(output) != 0, nil
}

func createLockedRedisSecret(ctx context.Context) error {
	err := ensureIntegrationNamespace(ctx, argoNamespace)
	if err != nil {
		return err
	}

	secret := map[string]any{
		apiVersionKey: "v1", kindKey: secretKind, typeKey: "Opaque",
		metadataKey:  map[string]string{argoNameKey: "argocd-redis", namespaceKey: argoNamespace},
		"stringData": map[string]string{"auth": rand.Text() + rand.Text()},
	}
	input, err := json.Marshal(secret)
	if err != nil {
		return errLockedRedis
	}

	_, err = secureKubectl(ctx, input, createKey, "-f", "-", "-o", "name")
	if err != nil {
		exists, lookupErr := lockedRedisExists(ctx)
		if lookupErr != nil || !exists {
			return err
		}
	}

	return nil
}

func (plan integrationPlan) reconcile(ctx context.Context) error {
	if plan.ArgoOIDCClientID == "" {
		return nil
	}

	var identity, argo module
	identity.Name = authentikComponent
	identity.Namespace = plan.AuthentikNamespace
	argo.Name = argoCD
	argo.Argo = &argoSettings{}
	argo.Argo.Host = plan.ArgoHost
	argo.Argo.OIDC = argoOIDC{
		ExternalClient:  false,
		Provider:        authentikComponent,
		ClientID:        plan.ArgoOIDCClientID,
		ClientSecretKey: plan.ArgoOIDCSecretKey,
		AutoClientID:    false,
	}

	var config stack
	config.Modules = []module{identity, argo}

	return reconcileAuthentikLink(ctx, config)
}
