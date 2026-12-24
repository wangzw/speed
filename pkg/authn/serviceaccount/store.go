package serviceaccount

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/acctcache"
	"github.com/vislake/speed/pkg/authn/internal/clock"
)

const (
	tableSecrets = "authn_service_secrets" //nolint:gosec // G101: a table name, not a credential.

	secretPrefix    = "spd_cs_"
	secretBodyBytes = 32
	secretBodyLen   = 43
	secretLength    = len(secretPrefix) + secretBodyLen
	secretLabelMax  = 100
	displayNameMax  = 100
)

type secretRow struct {
	ID         string     `gorm:"column:id;primaryKey"`
	AccountID  string     `gorm:"column:account_id"`
	SecretHash string     `gorm:"column:secret_hash"`
	Label      string     `gorm:"column:label"`
	IssuedBy   string     `gorm:"column:issued_by"`
	CreatedAt  time.Time  `gorm:"column:created_at;autoCreateTime:false"`
	ExpiresAt  *time.Time `gorm:"column:expires_at"`
	RevokedAt  *time.Time `gorm:"column:revoked_at"`
	LastUsedAt *time.Time `gorm:"column:last_used_at"`
}

func (secretRow) TableName() string { return tableSecrets }

func utc(t time.Time) time.Time { return clock.UTC(t).Truncate(time.Microsecond) }

func (p *product) at() time.Time { return utc(p.now.Now()) }

func (p *product) conn(ctx context.Context) *gorm.DB { return p.handle.WithContext(ctx) }

func unavailableErr(op string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, authn.ErrUnavailable) {
		return err
	}
	return fmt.Errorf("%w: %s: %w", authn.ErrUnavailable, op, err)
}

func newID() (string, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return "", err
	}
	return id.String(), nil
}

// newSecret mints the plaintext and returns the digest stored in its place.
func newSecret() (plaintext, digest string, err error) {
	var body [secretBodyBytes]byte
	if _, err = rand.Read(body[:]); err != nil {
		return "", "", err
	}
	plaintext = secretPrefix + base64.RawURLEncoding.EncodeToString(body[:])
	return plaintext, digestSecret(plaintext), nil
}

func digestSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func secretShapeOK(credential string) bool {
	return len(credential) == secretLength && credential[:len(secretPrefix)] == secretPrefix
}

func (p *product) lookupActiveSecret(ctx context.Context, plaintext string, now time.Time) (secretRow, bool, error) {
	var rows []secretRow
	err := p.conn(ctx).Where("secret_hash = ? AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > ?)",
		digestSecret(plaintext), utc(now)).Limit(1).Find(&rows).Error
	if err != nil {
		return secretRow{}, false, unavailableErr("reading a service secret", err)
	}
	if len(rows) == 0 {
		return secretRow{}, false, nil
	}
	return rows[0], true, nil
}

func (p *product) secretRowByID(ctx context.Context, accountID authn.AccountID, secretID string) (secretRow, bool, error) {
	var rows []secretRow
	err := p.conn(ctx).Where("id = ? AND account_id = ?", secretID, accountID.String()).Limit(1).Find(&rows).Error
	if err != nil {
		return secretRow{}, false, unavailableErr("reading a service secret", err)
	}
	if len(rows) == 0 {
		return secretRow{}, false, nil
	}
	return rows[0], true, nil
}

// touchLastUsed records one use in the process's bounded minute cache and writes
// last_used_at only when that cache admitted the use.
func (p *product) touchLastUsed(ctx context.Context, secretID string) {
	now := p.now.Now()
	p.touchMu.Lock()
	if p.touched == nil {
		p.touched = acctcache.New[time.Time](touchCacheCapacity, time.Minute, p.now.Raw())
	}
	if _, already := p.touched.Get(secretID); already {
		p.touchMu.Unlock()
		return
	}
	p.touched.Put(secretID, now)
	p.touchMu.Unlock()

	err := p.conn(ctx).Exec("UPDATE "+tableSecrets+" SET last_used_at = ? WHERE id = ?", utc(now), secretID).Error
	if err != nil {
		p.logger.Warn("authn: "+ModuleName+": recording the last use of a service secret failed",
			slog.String("secret", secretID), slog.String("cause", err.Error()))
	}
}

func timeOrZero(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return utc(*t)
}
