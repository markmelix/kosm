package postgres

import (
	"errors"
	"net/http"

	"github.com/markmelix/kosm/internal/api"
	"github.com/markmelix/kosm/internal/kube"
)

type database struct {
	Metadata api.Metadata
	Spec     struct {
		Cluster                                    struct{ Name string }
		Name, Owner, DatabaseReclaimPolicy, Ensure string
	}
	Status struct {
		Applied            bool
		ObservedGeneration int64
	}
}

func (record *database) applied() bool {
	return record.Metadata.DeletionTimestamp == nil && record.Status.Applied &&
		record.Metadata.Generation > 0 &&
		record.Status.ObservedGeneration == record.Metadata.Generation
}

func (provider *Provider) lookup(
	cfg target,
	service api.Service,
	binding string,
) (string, *database, error) {
	base := "/apis/postgresql.cnpg.io/v1/namespaces/" + cfg.Namespace + "/databases"
	var record database
	err := provider.client.Do(http.MethodGet, base+"/kosm-"+binding, "", nil, &record)
	if hasCode(err, http.StatusNotFound) {
		return base, nil, nil
	}

	if err != nil {
		return base, nil, errInspect
	}

	if record.Spec.Cluster.Name != service.Spec.Postgres ||
		record.Spec.Name != principalPrefix+binding ||
		record.Spec.Owner != record.Spec.Name ||
		record.Spec.DatabaseReclaimPolicy != service.Spec.Retention ||
		record.Spec.Ensure != "present" ||
		record.Metadata.UID == "" {
		return base, nil, errBinding
	}

	return base, &record, nil
}

func (provider *Provider) database(cfg target, service api.Service, binding string) (bool, error) {
	base, record, err := provider.lookup(cfg, service, binding)
	if err != nil {
		return false, err
	}

	if record != nil {
		return record.applied(), nil
	}

	request := object{
		apiVersionKey: "postgresql.cnpg.io/v1",
		kindKey:       "Database",
		metadataKey:   object{nameKey: resourcePrefix + binding},
		"spec": object{
			"cluster":               object{nameKey: service.Spec.Postgres},
			nameKey:                 principalPrefix + binding,
			"owner":                 principalPrefix + binding,
			"databaseReclaimPolicy": service.Spec.Retention,
			"ensure":                "present",
		},
	}
	if provider.client.Do(http.MethodPost, base, "application/json", request, nil) != nil {
		return false, errCreate
	}

	return false, nil
}

func (provider *Provider) removeDatabase(
	cfg target,
	service api.Service,
	binding string,
) (bool, error) {
	base, record, err := provider.lookup(cfg, service, binding)
	if err != nil || record == nil {
		return record == nil, err
	}

	if record.Metadata.DeletionTimestamp != nil {
		return false, nil
	}

	opts := object{
		"preconditions": object{
			"uid":             record.Metadata.UID,
			"resourceVersion": record.Metadata.ResourceVersion,
		},
	}
	if provider.client.Do(
		http.MethodDelete,
		base+"/kosm-"+binding,
		"application/json",
		opts,
		nil,
	) != nil {
		return false, errRetire
	}

	return false, nil
}

func hasCode(err error, code int) bool {
	var problem *kube.Error

	return errors.As(err, &problem) && problem.Code == code
}
