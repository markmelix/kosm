package postgres

import (
	"errors"
	"fmt"
	"net/http"
	"reflect"

	"github.com/markmelix/kosm/internal/api"
)

type object = map[string]any

func (provider *Provider) SecretName(service api.Service) string {
	cfg := provider.targets[service.Spec.Postgres]
	binding := identity(provider.namespace, service.Metadata.UID)
	user := principalPrefix + binding
	fingerprint := cfg.password(
		"secret:" + cfg.dsn(user, user, cfg.password(binding), CAPath) + "\x00" + string(cfg.ca),
	)

	return "kosm-pg-" + fingerprint[:32]
}

func (provider *Provider) publish(
	service api.Service,
	cfg target,
	user, password string,
) (bool, error) {
	owner := object{
		apiVersionKey: api.Version,
		kindKey:       api.Kind,
		nameKey:       service.Metadata.Name,
		"uid":         service.Metadata.UID,
		"controller":  true,
	}
	secret := object{
		apiVersionKey: "v1",
		kindKey:       "Secret",
		"immutable":   true,
		metadataKey: object{
			nameKey:           provider.SecretName(service),
			"ownerReferences": []object{owner},
		},
		"data": map[string][]byte{
			DSNKey:   []byte(cfg.dsn(user, user, password, CAPath)),
			"ca.crt": cfg.ca,
		},
	}
	base := "/api/v1/namespaces/" + provider.namespace + "/secrets"
	path := base + "/" + provider.SecretName(service)
	err := provider.checkSecret(path, owner, secret)
	if !hasCode(err, http.StatusNotFound) {
		return err == nil, publishResult(err)
	}

	err = provider.client.Do(
		http.MethodPost, base,
		"application/json",
		secret,
		nil,
	)
	if err != nil && !hasCode(err, http.StatusConflict) {
		return false, errPublish
	}

	err = provider.checkSecret(path, owner, secret)

	return err == nil, publishResult(err)
}

func (provider *Provider) checkSecret(path string, owner, secret object) error {
	var actual struct {
		Metadata struct {
			OwnerReferences   []object
			DeletionTimestamp *string
		}
		Immutable bool
		Data      map[string][]byte
	}
	err := provider.client.Do(http.MethodGet, path, "", nil, &actual)
	if err != nil {
		return fmt.Errorf("read binding: %w", err)
	}

	if !actual.Immutable || actual.Metadata.DeletionTimestamp != nil ||
		!reflect.DeepEqual(actual.Metadata.OwnerReferences, []object{owner}) ||
		!reflect.DeepEqual(actual.Data, secret["data"]) {
		return errSecret
	}

	return nil
}

func publishResult(err error) error {
	if err != nil && !errors.Is(err, errSecret) {
		return errPublish
	}

	return err
}
