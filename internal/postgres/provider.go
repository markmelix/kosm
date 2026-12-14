package postgres

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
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
	checks    sync.Map
	client    Client
	namespace string
	targets   map[string]target
}

type target struct {
	pool      *sql.DB
	Namespace string `json:"namespace"`
	Isolation bool   `json:"sameUserIsolationVerified"`
	SystemID  string `json:"systemId"`

	Host string `json:"host"`
	Port uint16 `json:"port"`

	CAFile string `json:"caFile"`
	User   string `json:"user"`

	Password string `json:"password"`
	Key      string `json:"key"`
	ca       []byte
}

var (
	errLost       = errors.New("retained database missing; restore it before resuming the service")
	errTarget     = errors.New("PostgreSQL target identity changed; restore the original cluster")
	errOrphan     = errors.New("physical database still exists without its Database resource")
	errSecret     = errors.New("PostgreSQL Secret ownership or contents do not match")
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
	provider := &Provider{
		checks:    sync.Map{},
		client:    client,
		namespace: namespace,
		targets:   map[string]target{},
	}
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
		err = cfg.open(name)
		if err != nil {
			provider.Close()

			return nil, err
		}
		provider.targets[name] = cfg
	}

	return provider, nil
}

func (cfg *target) open(name string) error {
	if !api.ValidPostgres(name, api.Retain) || !api.ValidPostgres(cfg.Namespace, api.Retain) ||
		!cfg.Isolation || cfg.SystemID == "" || cfg.Host == "" ||
		cfg.Port == 0 ||
		cfg.User == "" ||
		cfg.Password == "" ||
		len(cfg.Key) < 32 {
		return errIncomplete
	}
	var err error
	cfg.ca, err = os.ReadFile(filepath.Clean(cfg.CAFile))
	if err != nil {
		return fmt.Errorf("read PostgreSQL CA: %w", err)
	}
	connector, err := pq.NewConnector(cfg.dsn("postgres", cfg.User, cfg.Password, cfg.CAFile))
	if err != nil {
		return errWriter
	}
	const poolSize = 4
	cfg.pool = sql.OpenDB(connector)
	cfg.pool.SetMaxOpenConns(poolSize)
	cfg.pool.SetMaxIdleConns(poolSize)
	const lifetime = 5 * time.Minute
	cfg.pool.SetConnMaxLifetime(lifetime)

	return nil
}

func (provider *Provider) Close() {
	for _, cfg := range provider.targets {
		if cfg.pool != nil {
			_ = cfg.pool.Close()
		}
	}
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

func Terminal(err error) bool {
	return errors.Is(err, errLost) || errors.Is(err, errBinding) || errors.Is(err, errTarget) ||
		errors.Is(err, errSecret) ||
		errors.Is(err, errWriter)
}

func (provider *Provider) Target(service api.Service) (string, error) {
	fingerprint, err := provider.fingerprint(service)
	if err != nil {
		return "", err
	}
	cfg := provider.targets[service.Spec.Postgres]
	ctx, cancel := context.WithTimeout(context.Background(), roleTimeout)
	defer cancel()
	err = cfg.verifyWriter(ctx, cfg.pool)
	if err != nil {
		return "", err
	}

	return fingerprint, nil
}

func (provider *Provider) SecretName(service api.Service) string {
	cfg := provider.targets[service.Spec.Postgres]
	binding := identity(provider.namespace, service.Metadata.UID)
	user := principalPrefix + binding
	fingerprint := cfg.password(
		"secret:" + cfg.dsn(user, user, cfg.password(binding), CAPath) + "\x00" + string(cfg.ca),
	)

	return "kosm-pg-" + fingerprint[:32]
}

func (provider *Provider) Ensure(service api.Service) (bool, error) {
	ready, err := provider.ensure(service)
	if !ready || err != nil {
		provider.checks.Delete(service.Metadata.UID)
	}

	return ready, err
}

func (provider *Provider) Remove(service api.Service) (bool, error) {
	provider.checks.Delete(service.Metadata.UID)
	err := provider.verify(service)
	if err != nil {
		return false, err
	}
	cfg := provider.targets[service.Spec.Postgres]
	binding := identity(provider.namespace, service.Metadata.UID)
	_, _, err = provider.lookup(cfg, service, binding)
	if err != nil {
		return false, err
	}
	drained, err := cfg.role(binding, api.Retain)
	if err != nil || !drained || service.Spec.Retention == api.Retain {
		return drained, err
	}
	gone, err := provider.removeDatabase(cfg, service, binding)
	if err != nil || !gone {
		return false, err
	}

	return cfg.role(binding, "")
}

func (provider *Provider) fingerprint(service api.Service) (string, error) {
	cfg, ok := provider.targets[service.Spec.Postgres]
	if !ok {
		return "", errTarget
	}
	var cluster struct{ Metadata api.Metadata }
	path := "/apis/postgresql.cnpg.io/v1/namespaces/" + cfg.Namespace + "/clusters/" + service.Spec.Postgres
	if provider.client.Do(http.MethodGet, path, "", nil, &cluster) != nil ||
		cluster.Metadata.UID == "" ||
		cluster.Metadata.DeletionTimestamp != nil {
		return "", errInspect
	}

	return identity(cfg.Namespace, cluster.Metadata.UID+":"+cfg.SystemID), nil
}

func (provider *Provider) ensure(service api.Service) (bool, error) {
	err := provider.verify(service)
	if err != nil {
		return false, err
	}
	cfg := provider.targets[service.Spec.Postgres]
	binding := identity(provider.namespace, service.Metadata.UID)
	password := cfg.password(binding)
	user := principalPrefix + binding
	_, record, err := provider.lookup(cfg, service, binding)
	if err != nil {
		return false, err
	}
	if record != nil && !record.applied() {
		return false, nil
	}
	if record == nil && retained(service) {
		return false, errLost
	}
	if record != nil {
		ready, probeErr := provider.healthy(service, record, cfg, binding, password)
		if probeErr != nil {
			return false, probeErr
		}
		if ready {
			return provider.publish(service, cfg, user, password)
		}
	}
	proof, err := verifier(password)
	if err != nil {
		return false, errRole
	}
	ready, err := cfg.role(binding, proof)
	if err != nil {
		return false, err
	}
	if record == nil {
		return provider.database(cfg, service, binding)
	}
	if !ready {
		return false, nil
	}
	err = cfg.probe(user, password)
	if err != nil {
		return false, diagnose("login", err)
	}

	return provider.publish(service, cfg, user, password)
}

func retained(service api.Service) bool {
	current := service.Status.Current
	previouslyActive := current != nil && current.Postgres != "" && !current.PostgresPaused

	return service.Spec.Retention == api.Retain &&
		(service.Status.PostgresBound || service.Status.PostgresReady || previouslyActive)
}

type verified struct {
	version string
	until   time.Time
}

func (provider *Provider) healthy(
	service api.Service,
	record *database,
	cfg target,
	binding, password string,
) (bool, error) {
	uid := service.Metadata.UID
	version := record.Metadata.UID + ":" + record.Metadata.ResourceVersion + ":" + service.Metadata.ResourceVersion
	cached, _ := provider.checks.Load(uid)
	last, ok := cached.(verified)
	if ok && last.version == version && service.Status.PostgresReady &&
		time.Now().Before(last.until) {
		return true, nil
	}
	created, err := cfg.role(binding, "verify")
	if err != nil {
		return false, err
	}
	if !created && retained(service) {
		return false, errLost
	}
	err = cfg.probe(principalPrefix+binding, password)
	if loginRejected(err) {
		return false, nil
	}
	if err != nil {
		return false, diagnose("probe", err)
	}
	const interval = 3 * time.Minute
	check := verified{version: version, until: time.Now().Add(interval)}
	provider.checks.Store(uid, check)
	time.AfterFunc(interval, func() { provider.checks.CompareAndDelete(uid, check) })

	return true, nil
}

func loginRejected(err error) bool {
	var problem *pq.Error

	return errors.As(err, &problem) &&
		(problem.Code == "28P01" || problem.Code == "28000" && strings.Contains(problem.Message, "not permitted to log in"))
}

func (cfg *target) probe(user, password string) error {
	connector, err := pq.NewConnector(cfg.dsn(user, user, password, cfg.CAFile))
	if err != nil {
		return errWriter
	}
	conn := sql.OpenDB(connector)
	defer func() { _ = conn.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), roleTimeout)
	defer cancel()

	err = conn.PingContext(ctx)
	if err != nil {
		return fmt.Errorf("probe: %w", err)
	}

	return nil
}

func diagnose(stage string, err error) error {
	category := "connection"
	var problem *pq.Error
	var tlsError *tls.CertificateVerificationError
	switch {
	case errors.As(err, &problem):
		category = string(problem.Code)
	case errors.As(err, &tlsError):
		category = "tls"
	case errors.Is(err, context.DeadlineExceeded):
		category = "timeout"
	}
	slog.Warn("PostgreSQL reconciliation", "stage", stage, "category", category)

	return errRole
}

func (provider *Provider) verify(service api.Service) error {
	if !provider.permitted(service) {
		return errBinding
	}
	targetID, err := provider.fingerprint(service)
	if err != nil {
		return err
	}
	if service.Status.PostgresTarget != targetID {
		return errTarget
	}

	return nil
}

func (provider *Provider) permitted(service api.Service) bool {
	return service.Metadata.UID != "" && provider.Allows(service.Spec.Postgres) &&
		api.ValidPostgres(service.Spec.Postgres, service.Spec.Retention)
}

func (cfg *target) password(binding string) string {
	mac := hmac.New(sha256.New, []byte(cfg.Key))
	mac.Write([]byte(binding))

	return hex.EncodeToString(mac.Sum(nil))
}

func (cfg *target) dsn(database, user, password, ca string) string {
	params := url.Values{"sslmode": {"verify-full"}, "sslrootcert": {ca}, "connect_timeout": {"5"}}
	var endpoint url.URL
	endpoint.Scheme = "postgresql"
	endpoint.Host = net.JoinHostPort(cfg.Host, strconv.Itoa(int(cfg.Port)))
	endpoint.Path = "/" + database
	endpoint.User = url.UserPassword(user, password)
	endpoint.RawQuery = params.Encode()

	return endpoint.String()
}

type writer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (cfg *target) verifyWriter(ctx context.Context, conn writer) error {
	var systemID string
	err := conn.QueryRowContext(ctx, "SELECT system_identifier::text FROM pg_control_system()").
		Scan(&systemID)
	if err != nil {
		return diagnose("identity", err)
	}
	if systemID != cfg.SystemID {
		return errTarget
	}

	return nil
}

func (cfg *target) role(binding, proof string) (bool, error) {
	record := cfg.pool
	ctx, cancel := context.WithTimeout(context.Background(), roleTimeout)
	defer cancel()
	transaction, err := record.BeginTx(ctx, nil)
	if err != nil {
		return false, diagnose("connect", err)
	}
	defer func() { _ = transaction.Rollback() }()
	err = cfg.verifyWriter(ctx, transaction)
	if err != nil {
		return false, err
	}
	ready, err := reconcileRole(ctx, transaction, principalPrefix+binding, proof)
	if err != nil {
		return false, err
	}
	err = transaction.Commit()
	if err != nil {
		return false, diagnose("commit", err)
	}
	if proof == api.Retain {
		var drained bool
		err = record.QueryRowContext(ctx, `WITH sessions AS MATERIALIZED (
 SELECT pid FROM pg_stat_activity WHERE usename=$1
 ) SELECT count(pg_terminate_backend(pid))=0 FROM sessions`, principalPrefix+binding).
			Scan(&drained)
		if err != nil {
			return false, diagnose("drain", err)
		}

		return drained, nil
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
		return false, diagnose("lock", err)
	}
	const inspect = `SELECT r.oid IS NOT NULL, d.oid IS NOT NULL,
 (r.oid IS NULL OR (NOT r.rolsuper AND NOT r.rolcreaterole AND NOT r.rolcreatedb
 AND NOT r.rolreplication AND NOT r.rolbypassrls
 AND NOT EXISTS (SELECT FROM pg_auth_members WHERE member=r.oid)
 AND EXISTS (SELECT FROM pg_auth_members m WHERE m.roleid=r.oid
 AND m.member=current_user::regrole AND m.admin_option AND pg_has_role(r.oid,'USAGE'))))
 AND (d.oid IS NULL OR d.datdba IS NOT DISTINCT FROM r.oid)
 FROM (SELECT $1::text AS principal) p
 LEFT JOIN pg_roles r ON r.rolname=p.principal
 LEFT JOIN pg_database d ON d.datname=p.principal`
	var exists, created, managed bool
	err = transaction.QueryRowContext(ctx, inspect, name).Scan(&exists, &created, &managed)
	if err != nil {
		return false, diagnose("inspect", err)
	}
	if !managed {
		return false, errBinding
	}

	return applyRole(ctx, transaction, pq.QuoteIdentifier(name), proof, exists, created)
}

func applyRole(
	ctx context.Context,
	transaction *sql.Tx,
	role, proof string,
	exists, created bool,
) (bool, error) {
	switch proof {
	case "verify":
		return created, nil
	case api.Retain:
		if !exists {
			return true, nil
		}

		return true, execute(ctx, transaction, "ALTER ROLE "+role+" NOLOGIN PASSWORD NULL")
	case "":
		if created {
			return false, errOrphan
		}
		if !exists {
			return true, nil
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
			return diagnose("role", err)
		}
	}

	return nil
}

type object = map[string]any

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
