package postgres

import (
	"context"
	"crypto/tls"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strconv"

	"github.com/lib/pq"
	"github.com/markmelix/kosm/internal/api"
)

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

func (cfg *target) enableLogin(binding, password string) (bool, error) {
	proof, err := verifier(password)
	if err != nil {
		return false, errRole
	}

	return cfg.role(binding, proof)
}

func (cfg *target) suspendLogin(binding string) (bool, error) {
	return cfg.role(binding, api.Retain)
}

func (cfg *target) dropRole(binding string) (bool, error) {
	return cfg.role(binding, "")
}

func (cfg *target) hasDatabase(binding string) (bool, error) {
	return cfg.role(binding, "verify")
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
