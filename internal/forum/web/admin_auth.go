package web

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	adminEntryPath = adminPath + "/unlock"
	adminTOTPPath  = adminSecurityPath + "/totp"
)

var otpEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

type adminAuthForm struct {
	Next, Error, SetupKey string
	Bound                 bool
	RecoveryCodes         []string
}

func sessionDigest(r *http.Request) []byte {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil {
		return nil
	}
	digest := sha256.Sum256([]byte(cookie.Value))
	return digest[:]
}

func (app *web) adminEntry(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if !actor.Backend {
		app.problem(w, r, http.StatusForbidden)
		return
	}
	next := r.URL.Query().Get("next")
	if r.Method == http.MethodPost {
		if !parseForm(w, r) {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		next = r.PostForm.Get("next")
	}
	next = adminDestination(next)
	if currentSite(r).AdminEntryVersion == 0 {
		seeOther(w, r, next)
		return
	}
	form := adminAuthForm{Next: next}
	status := http.StatusOK
	if r.Method == http.MethodPost {
		ctx := r.Context()
		err := app.store.authenticate(ctx, "admin-entry", actor.Username, app.clientIP(r), func(tx pgx.Tx, _ securitySettings) error {
			var hash string
			var version int64
			if err := tx.QueryRow(ctx, `SELECT admin_entry_hash, admin_entry_version FROM site_settings WHERE singleton`).Scan(&hash, &version); err != nil {
				return err
			}
			if version == 0 {
				return nil
			}
			if !checkCredential(hash, r.PostForm.Get("entry_key")) {
				return errAuthInvalid
			}
			_, err := tx.Exec(ctx, `UPDATE auth_sessions SET admin_entry_version = $1 WHERE token_hash = $2`, version, sessionDigest(r))
			return err
		})
		if err == nil {
			seeOther(w, r, next)
			return
		}
		if !errors.Is(err, errAuthInvalid) && !isAuthLocked(err) {
			app.databaseError(w, r, err)
			return
		}
		status, form.Error = authErrorStatus(w, err), authIssue(err)
	}
	app.render(w, r, status, view{Kind: "admin-entry", Title: "后台入口验证", User: actor, AdminAuth: form})
}

func authErrorStatus(w http.ResponseWriter, err error) int {
	if isAuthLocked(err) {
		w.Header().Set("Retry-After", "900")
		return http.StatusTooManyRequests
	}
	return http.StatusUnprocessableEntity
}

func (app *web) adminTOTP(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	ctx := r.Context()
	var form adminAuthForm
	if err := app.store.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM admin_totp WHERE user_id = $1)`, actor.ID).Scan(&form.Bound); err != nil {
		app.databaseError(w, r, err)
		return
	}
	form.SetupKey = newTOTPKey()
	status := http.StatusOK
	if r.Method == http.MethodPost {
		if !parseForm(w, r) {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		if secret, err := otpEncoding.DecodeString(r.PostForm.Get("setup_key")); err == nil && len(secret) == 20 {
			form.SetupKey = otpEncoding.EncodeToString(secret)
		}
		err := app.store.authenticate(ctx, "admin-totp-setup", actor.Username, app.clientIP(r), func(tx pgx.Tx, _ securitySettings) error {
			var hash string
			if err := tx.QueryRow(ctx, `SELECT u.password_hash FROM users u JOIN admin_groups g ON g.id = u.admin_group_id
				WHERE u.id = $1 AND g.backend AND (u.suspended_until > now()) IS NOT TRUE
				AND (u.silenced_until > now()) IS NOT TRUE FOR NO KEY UPDATE OF u FOR SHARE OF g`, actor.ID).Scan(&hash); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return errAuthInvalid
				}
				return err
			}
			secret, _ := otpEncoding.DecodeString(form.SetupKey)
			step, valid := matchTOTPStep(secret, r.PostForm.Get("new_code"), time.Now())
			if !checkCredential(hash, r.PostForm.Get("password")) || !valid {
				return errAuthInvalid
			}
			if _, err := verifyAdminTOTP(ctx, tx, actor.ID, r.PostForm.Get("current_code"), false); err != nil {
				return err
			}
			var digests [][]byte
			form.RecoveryCodes, digests = newRecoveryCodes()
			var version int64
			err := tx.QueryRow(ctx, `INSERT INTO admin_totp (user_id, secret, last_step, recovery_codes)
				VALUES ($1, $2, $3, $4) ON CONFLICT (user_id) DO UPDATE SET secret = EXCLUDED.secret,
				last_step = EXCLUDED.last_step, recovery_codes = EXCLUDED.recovery_codes, version = admin_totp.version + 1 RETURNING version`,
				actor.ID, secret, step, digests).Scan(&version)
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `UPDATE auth_sessions SET admin_totp_version = $1 WHERE token_hash = $2`, version, sessionDigest(r))
			return err
		})
		switch {
		case err == nil:
			form.Bound = true
			form.SetupKey = ""
		case errors.Is(err, errAuthInvalid), isAuthLocked(err):
			status, form.Error = authErrorStatus(w, err), authIssue(err)
		default:
			app.databaseError(w, r, err)
			return
		}
	}
	if form.Bound && actor.NeedsTOTP {
		actor.NeedsTOTP = false
		actor.Backend = true
	}
	app.render(w, r, status, view{Kind: "admin-totp", Title: "管理员验证器", User: actor, AdminPage: true, AdminAuth: form})
}

func newTOTPKey() string {
	var secret [20]byte
	rand.Read(secret[:])
	return otpEncoding.EncodeToString(secret[:])
}

func newRecoveryCodes() ([]string, [][]byte) {
	codes := make([]string, 8)
	digests := make([][]byte, len(codes))
	for i := range codes {
		var secret [10]byte
		rand.Read(secret[:])
		code := otpEncoding.EncodeToString(secret[:])
		digest := sha256.Sum256([]byte(code))
		codes[i] = code[:4] + "-" + code[4:8] + "-" + code[8:12] + "-" + code[12:]
		digests[i] = digest[:]
	}
	return codes, digests
}

// RFC 6238 with the authenticator-app defaults of SHA-1, six digits and 30 seconds.
func totpCode(secret []byte, step int64) string {
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], uint64(step))
	mac := hmac.New(sha1.New, secret)
	mac.Write(counter[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 15
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(sum[offset:])&0x7fffffff)%1_000_000)
}

func matchTOTPStep(secret []byte, code string, now time.Time) (int64, bool) {
	step := now.Unix() / 30
	for _, candidate := range []int64{step, step - 1, step + 1} {
		if subtle.ConstantTimeCompare([]byte(code), []byte(totpCode(secret, candidate))) == 1 {
			return candidate, true
		}
	}
	return 0, false
}

// The user row is locked by the caller. An accepted code may only be used once.
func verifyAdminTOTP(ctx context.Context, tx pgx.Tx, userID int64, code string, required bool) (int64, error) {
	var secret []byte
	var recovery [][]byte
	var version, lastStep int64
	err := tx.QueryRow(ctx, `SELECT secret, version, last_step, recovery_codes FROM admin_totp WHERE user_id = $1`,
		userID).Scan(&secret, &version, &lastStep, &recovery)
	if errors.Is(err, pgx.ErrNoRows) {
		if required {
			return 0, errAuthInvalid
		}
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	code = normalizedOTP(code)
	if step, ok := matchTOTPStep(secret, code, time.Now()); ok && step > lastStep {
		_, err = tx.Exec(ctx, `UPDATE admin_totp SET last_step = $2 WHERE user_id = $1`, userID, step)
		return version, err
	}
	if len(code) == 16 {
		digest := sha256.Sum256([]byte(code))
		for i, saved := range recovery {
			if subtle.ConstantTimeCompare(saved, digest[:]) == 1 {
				remaining := append(recovery[:i:i], recovery[i+1:]...)
				_, err = tx.Exec(ctx, `UPDATE admin_totp SET recovery_codes = $2 WHERE user_id = $1`, userID, remaining)
				return version, err
			}
		}
	}
	return 0, errAuthInvalid
}
