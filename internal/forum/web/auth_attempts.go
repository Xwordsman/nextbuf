package web

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"net/netip"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/pbkdf2"
)

var (
	errAuthLocked         = errors.New("authentication temporarily locked")
	errAuthInvalid        = errors.New("invalid authentication credentials")
	dummyLoginHash, _     = bcrypt.GenerateFromPassword([]byte("nextbuf timing comparison"), bcrypt.DefaultCost)
	memberUsernamePattern = regexp.MustCompile(`^[a-z0-9_-]{3,32}$`)
)

func checkCredential(hash, value string) bool {
	if strings.HasPrefix(hash, "pbkdf2$") {
		return checkPHPCredential(hash, value)
	}
	valid := len(value) > 0 && len(value) <= 72
	if !valid {
		value = "invalid"
	}
	if hash == "" {
		_ = bcrypt.CompareHashAndPassword(dummyLoginHash, []byte(value))
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(value)) == nil && valid
}

func checkPHPCredential(hash, value string) bool {
	// The PHP export uses 600,000 iterations and a literal salt string.
	// Restrict the parameters to the format present in the old site.
	parts := strings.Split(hash, "$")
	if len(parts) != 4 || parts[1] != "600000" || parts[2] == "" || len(value) == 0 || len(value) > 4096 {
		return false
	}
	expected, err := hex.DecodeString(parts[3])
	if err != nil || len(expected) != sha256.Size {
		return false
	}
	actual := pbkdf2.Key([]byte(value), []byte(parts[2]), 600000, sha256.Size, sha256.New)
	return subtle.ConstantTimeCompare(actual, expected) == 1
}

// Both counters serialize before a credential is checked. An account can be
// limited across IPs, and an IP can be limited across accounts.
func (s store) authenticate(ctx context.Context, scope, account string, ip netip.Addr, check func(pgx.Tx, securitySettings) error) error {
	var authErr error
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		settings, err := loadSecuritySettings(ctx, tx)
		if err != nil {
			return err
		}
		ipSubject := "ip:unknown"
		if ip.IsValid() {
			ipSubject = "ip:" + ip.String()
		}
		subjects := []string{ipSubject}
		if memberUsernamePattern.MatchString(account) {
			subjects = append(subjects, "account:"+account)
		}
		for i, subject := range subjects {
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1, hashtext($2))`, 69947711+i, scope+"/"+subject); err != nil {
				return err
			}
		}
		var locked bool
		err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM auth_attempts WHERE scope = $1 AND subject = ANY($2)
			AND expires_at > clock_timestamp() AND failures >= $3)`, scope, subjects, settings.LoginLimit).Scan(&locked)
		if err != nil {
			return err
		}
		if locked {
			authErr = errAuthLocked
			return nil
		}
		authErr = check(tx, settings)
		switch {
		case authErr == nil:
			_, err = tx.Exec(ctx, `DELETE FROM auth_attempts WHERE scope = $1 AND subject = $2`, scope, "account:"+account)
			return err
		case errors.Is(authErr, errAuthInvalid):
			rows, err := tx.Query(ctx, `INSERT INTO auth_attempts (scope, subject, failures, expires_at)
				SELECT $1, subject, 1, clock_timestamp() + interval '15 minutes' FROM unnest($2::text[]) subject
				ON CONFLICT (scope, subject) DO UPDATE SET
				failures = CASE WHEN auth_attempts.expires_at <= clock_timestamp() THEN 1 ELSE auth_attempts.failures + 1 END,
				expires_at = CASE WHEN auth_attempts.expires_at <= clock_timestamp() OR auth_attempts.failures + 1 >= $3
					THEN clock_timestamp() + interval '15 minutes' ELSE auth_attempts.expires_at END
				RETURNING failures`, scope, subjects, settings.LoginLimit)
			if err != nil {
				return err
			}
			counts, err := pgx.CollectRows(rows, pgx.RowTo[int])
			for _, count := range counts {
				if count >= settings.LoginLimit {
					authErr = errAuthLocked
				}
			}
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `DELETE FROM auth_attempts WHERE (scope, subject) IN (
				SELECT scope, subject FROM auth_attempts WHERE expires_at <= statement_timestamp()
				ORDER BY expires_at LIMIT 16 FOR UPDATE SKIP LOCKED)`)
			return err
		default:
			return authErr
		}
	})
	if err != nil {
		return err
	}
	return authErr
}

func isAuthLocked(err error) bool { return errors.Is(err, errAuthLocked) }

func authIssue(err error) string {
	if isAuthLocked(err) {
		return "尝试次数过多，请在 15 分钟后重试。"
	}
	return "验证信息不正确，请重试。"
}

func normalizedOTP(code string) string {
	return strings.ToUpper(strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(code), "-", ""), " ", ""))
}
