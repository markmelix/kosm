// Package postgres reconciles PostgreSQL bindings and retires them according to their retention policy.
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
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/lib/pq"
	"github.com/markmelix/kosm/internal/api"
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

	drained, err := cfg.suspendLogin(binding)
	if err != nil || !drained || service.Spec.Retention == api.Retain {
		return drained, err
	}

	gone, err := provider.removeDatabase(cfg, service, binding)
	if err != nil || !gone {
		return false, err
	}

	return cfg.dropRole(binding)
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

	if record == nil {
		return provider.provisionDatabase(cfg, service, binding, password)
	}

	if !record.applied() {
		return false, nil
	}

	ready, err := provider.healthy(service, record, cfg, binding, password)
	if err != nil {
		return false, err
	}

	if !ready {
		ready, err = cfg.enableLogin(binding, password)
		if err != nil || !ready {
			return false, err
		}

		err = cfg.probe(user, password)
		if err != nil {
			return false, diagnose("login", err)
		}
	}

	return provider.publish(service, cfg, user, password)
}

func (provider *Provider) provisionDatabase(
	cfg target,
	service api.Service,
	binding, password string,
) (bool, error) {
	if retained(service) {
		return false, errLost
	}

	_, err := cfg.enableLogin(binding, password)
	if err != nil {
		return false, err
	}

	return provider.database(cfg, service, binding)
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

	created, err := cfg.hasDatabase(binding)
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
