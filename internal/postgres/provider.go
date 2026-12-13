package postgres

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/lib/pq"
	"github.com/markmelix/kosm/internal/api"
	"github.com/markmelix/kosm/internal/kube"
)

const (
	resourcePrefix  = "kosm-"
	principalPrefix = "kosm_"
	metadataKey     = "metadata"
	nameKey         = "name"
	kindKey         = "kind"
	apiVersionKey   = "apiVersion"
	roleTimeout     = 8 * time.Second
	DSNKey          = "KOSM_POSTGRES_DSN"
	CAPath          = "/var/run/kosm/postgres/ca.crt"
)

type Client interface {
	Do(method, path, contentType string, input, output any) error
}

type Provider struct {
	client    Client
	namespace string
	targets   map[string]target
}

type target struct {
	Namespace string `json:"namespace"`

	Host string `json:"host"`
	Port uint16 `json:"port"`

	CAFile string `json:"caFile"`
	User   string `json:"user"`

	Password string `json:"password"`
	Key      string `json:"key"`
	ca       []byte
}

var (
	errConfig     = errors.New("invalid PostgreSQL configuration")
	errIncomplete = errors.New("incomplete PostgreSQL target")
	errWriter     = errors.New("invalid PostgreSQL writer configuration")
	errRole       = errors.New("PostgreSQL role reconciliation failed")
	errPublish    = errors.New("cannot publish PostgreSQL binding")
	errInspect    = errors.New("cannot inspect PostgreSQL database")
	errBinding    = errors.New("unexpected PostgreSQL database binding")
	errCreate     = errors.New("cannot request PostgreSQL database")
	errRetire     = errors.New("cannot retire PostgreSQL database")
)

func Load(file, namespace string, client Client) (*Provider, error) {
	provider := &Provider{client: client, namespace: namespace, targets: map[string]target{}}
	if file == "" {
		return provider, nil
	}
	data, err := os.ReadFile(filepath.Clean(file))
	if err != nil {
		return nil, fmt.Errorf("read PostgreSQL configuration: %w", err)
	}
	if json.Unmarshal(data, &provider.targets) != nil {
		return nil, errConfig
	}
	for name, cfg := range provider.targets {
		if !api.ValidPostgres(name, api.Retain) || !api.ValidPostgres(cfg.Namespace, api.Retain) ||
			cfg.Host == "" ||
			cfg.Port == 0 ||
			cfg.User == "" ||
			cfg.Password == "" ||
			len(cfg.Key) < 32 {
			return nil, errIncomplete
		}
		cfg.ca, err = os.ReadFile(filepath.Clean(cfg.CAFile))
		if err != nil {
			return nil, fmt.Errorf("read PostgreSQL CA: %w", err)
		}
		provider.targets[name] = cfg
	}

	return provider, nil
}

func (provider *Provider) Allows(cluster string) bool {
	if provider == nil {
		return false
	}
	_, ok := provider.targets[cluster]

	return ok
}

func identity(namespace, uid string) string {
	digest := sha256.Sum256([]byte(namespace + ":" + uid))

	return hex.EncodeToString(digest[:16])
}

func (provider *Provider) SecretName(service api.Service) string {
	cfg := provider.targets[service.Spec.Postgres]
	binding := identity(provider.namespace, service.Metadata.UID)
	fingerprint := cfg.password("secret:" + binding)

	return "kosm-pg-" + fingerprint[:32]
}

func (provider *Provider) Ensure(service api.Service) (bool, error) {
	if !provider.permitted(service) {
		return false, errBinding
	}
	cfg := provider.targets[service.Spec.Postgres]
	binding := identity(provider.namespace, service.Metadata.UID)
	password := cfg.password(binding)
	proof, err := verifier(password)
	if err != nil {
		return false, err
	}
	ready, err := cfg.role(binding, proof)
	if err != nil {
		return false, err
	}
	applied, err := provider.database(cfg, service, binding)
	if err != nil || !applied || !ready {
		return false, err
	}

	return true, provider.publish(service, cfg, principalPrefix+binding, password)
}

func (provider *Provider) Remove(service api.Service) (bool, error) {
	if !provider.permitted(service) {
		return false, errBinding
	}
	cfg := provider.targets[service.Spec.Postgres]
	binding := identity(provider.namespace, service.Metadata.UID)
	if service.Spec.Retention == api.Retain {
		return cfg.role(binding, "retain")
	}
	gone, err := provider.removeDatabase(cfg, service, binding)
	if err != nil || !gone {
		return false, err
	}

	return cfg.role(binding, "")
}

func (provider *Provider) permitted(service api.Service) bool {
	return service.Metadata.UID != "" && provider.Allows(service.Spec.Postgres) &&
		api.ValidPostgres(service.Spec.Postgres, service.Spec.Retention)
}

func (cfg target) password(binding string) string {
	mac := hmac.New(sha256.New, []byte(cfg.Key))
	mac.Write([]byte(binding))

	return hex.EncodeToString(mac.Sum(nil))
}

func (cfg target) dsn(database, user, password, ca string) string {
	params := url.Values{"sslmode": {"verify-full"}, "sslrootcert": {ca}, "connect_timeout": {"5"}}
	var endpoint url.URL
	endpoint.Scheme = "postgresql"
	endpoint.Host = net.JoinHostPort(cfg.Host, strconv.Itoa(int(cfg.Port)))
	endpoint.Path = "/" + database
	endpoint.User = url.UserPassword(user, password)
	endpoint.RawQuery = params.Encode()

	return endpoint.String()
}

func (cfg target) role(binding, proof string) (bool, error) {
	connector, err := pq.NewConnector(cfg.dsn("postgres", cfg.User, cfg.Password, cfg.CAFile))
	if err != nil {
		return false, errWriter
	}
	record := sql.OpenDB(connector)
	defer func() { _ = record.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), roleTimeout)
	defer cancel()
	transaction, err := record.BeginTx(ctx, nil)
	if err != nil {
		return false, errRole
	}
	defer func() { _ = transaction.Rollback() }()
	ready, err := reconcileRole(ctx, transaction, principalPrefix+binding, proof)
	if err != nil || transaction.Commit() != nil {
		return false, errRole
	}

	return ready, nil
}

func reconcileRole(ctx context.Context, transaction *sql.Tx, name, proof string) (bool, error) {
	_, err := transaction.ExecContext(
		ctx,
		"SELECT pg_advisory_xact_lock(hashtextextended($1,0))",
		name,
	)
	if err != nil {
		return false, errRole
	}
	const inspect = `SELECT r.oid IS NOT NULL, d.oid IS NOT NULL,
 (r.oid IS NULL OR EXISTS (SELECT FROM pg_auth_members m WHERE m.roleid=r.oid
 AND m.member=current_user::regrole AND m.admin_option AND pg_has_role(r.oid,'USAGE')))
 AND (d.oid IS NULL OR d.datdba IS NOT DISTINCT FROM r.oid)
 FROM (SELECT $1::text AS principal) p
 LEFT JOIN pg_roles r ON r.rolname=p.principal
 LEFT JOIN pg_database d ON d.datname=p.principal`
	var exists, created, managed bool
	err = transaction.QueryRowContext(ctx, inspect, name).Scan(&exists, &created, &managed)
	if err != nil || !managed {
		return false, errRole
	}
	role := pq.QuoteIdentifier(name)
	switch proof {
	case "retain":
		if !exists {
			return true, nil
		}

		return true, execute(ctx, transaction, "ALTER ROLE "+role+" NOLOGIN PASSWORD NULL")
	case "":
		if created || !exists {
			return !created, nil
		}

		return true, execute(ctx, transaction, "DROP ROLE "+role)
	default:
		if !exists {
			return false, execute(
				ctx,
				transaction,
				"SET LOCAL createrole_self_grant = 'inherit'",
				"CREATE ROLE "+role+" NOLOGIN NOINHERIT",
			)
		}
		if !created {
			return false, nil
		}

		return true, execute(
			ctx,
			transaction,
			"REVOKE ALL ON DATABASE "+role+" FROM PUBLIC",
			"ALTER ROLE "+role+" LOGIN PASSWORD "+pq.QuoteLiteral(proof),
		)
	}
}

func execute(ctx context.Context, transaction *sql.Tx, statements ...string) error {
	for _, statement := range statements {
		_, err := transaction.ExecContext(ctx, statement)
		if err != nil {
			return errRole
		}
	}

	return nil
}

type object = map[string]any

func (provider *Provider) publish(service api.Service, cfg target, user, password string) error {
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
	err := provider.client.Do(
		http.MethodPost,
		"/api/v1/namespaces/"+provider.namespace+"/secrets",
		"application/json",
		secret,
		nil,
	)
	if err != nil && !hasCode(err, http.StatusConflict) {
		return errPublish
	}

	return nil
}

func hasCode(err error, code int) bool {
	var problem *kube.Error

	return errors.As(err, &problem) && problem.Code == code
}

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
		return record.Metadata.DeletionTimestamp == nil && record.Status.Applied &&
			record.Status.ObservedGeneration == record.Metadata.Generation, nil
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
