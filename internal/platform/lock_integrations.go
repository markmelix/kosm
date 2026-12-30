package platform

import (
	"context"
	"errors"
	"fmt"
	"log"
)

var (
	errLockedRedis = errors.New(
		"locked Argo CD deployment requires its existing argocd-redis Secret",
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
			if component.Argo.OIDC.Provider == authentikComponent {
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
		_, err := secureKubectl(
			ctx,
			nil,
			"get",
			"secret",
			"argocd-redis",
			"-n",
			argoNamespace,
			"-o",
			"name",
		)
		if err != nil {
			return errLockedRedis
		}

		log.Print("Argo Redis initialization skipped because argocd-redis exists")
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
		Provider:        authentikComponent,
		ClientID:        plan.ArgoOIDCClientID,
		ClientSecretKey: plan.ArgoOIDCSecretKey,
		AutoClientID:    false,
	}

	var config stack
	config.Modules = []module{identity, argo}

	return reconcileAuthentikLink(ctx, config)
}
