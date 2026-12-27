package apikey

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	KeyPrefixMarker  = "sk-gw-"
	KeyRandomBytes   = 32
	KeyDisplayPrefix = 12
	MaxFieldBytes    = 128
	MaxAllowedModels = 100
	StatusActive     = "active"
	StatusRevoked    = "revoked"
)

var (
	ErrNotFound      = errors.New("api key not found")
	ErrAlreadyExists = errors.New("api key already exists")
)

// Record represents a virtual API key row. KeyHash is excluded from JSON output.
type Record struct {
	ID                    string     `json:"id"`
	TenantID              string     `json:"tenant_id"`
	Name                  string     `json:"name"`
	KeyPrefix             string     `json:"key_prefix"`
	KeyHash               string     `json:"-"`
	AllowedModels         []string   `json:"allowed_models"`
	RPMLimit              *int       `json:"rpm_limit"`
	TPMLimit              *int       `json:"tpm_limit"`
	MonthlyBudgetMicroUSD *int64     `json:"monthly_budget_micro_usd"`
	PIIPolicy             *string    `json:"pii_policy"`
	Status                string     `json:"status"`
	CreatedAt             time.Time  `json:"created_at"`
	RevokedAt             *time.Time `json:"revoked_at"`
	ExpiresAt             *time.Time `json:"expires_at"`
}

// CreateResponse exposes the plaintext APIKey exactly once on creation.
type CreateResponse struct {
	Record
	APIKey string `json:"api_key"`
}

// ListResponse wraps key metadata records for GET /admin/keys.
type ListResponse struct {
	Data []Record `json:"data"`
}

// Store persists and retrieves virtual API key records.
type Store interface {
	Create(ctx context.Context, rec Record) (Record, error)
	GetByHash(ctx context.Context, hash string) (Record, error)
	List(ctx context.Context, tenantID string) ([]Record, error)
	Revoke(ctx context.Context, id string, now time.Time) (Record, error)
}

// Generate creates a new virtual API key using 32 CSPRNG bytes.
// It returns the plaintext key, its display prefix, and its lowercase hex SHA-256 hash.
func Generate() (plaintext, prefix, hash string, err error) {
	var raw [KeyRandomBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", "", "", fmt.Errorf("generate api key randomness: %w", err)
	}
	plaintext = KeyPrefixMarker + base64.RawURLEncoding.EncodeToString(raw[:])
	prefix = plaintext[:KeyDisplayPrefix]
	hash = Hash(plaintext)
	return plaintext, prefix, hash, nil
}

// GenerateID creates a 32-character lowercase hex identifier from 16 CSPRNG bytes.
func GenerateID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate api key id: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// Hash returns the lowercase hex SHA-256 digest of plaintext.
func Hash(plaintext string) string {
	sum := sha256.Sum256([]byte(plaintext))
	return hex.EncodeToString(sum[:])
}

// NormalizeAllowedModels trims, validates bounds, and deduplicates model names.
// Nil or empty input returns an empty non-nil slice meaning all models are allowed.
func NormalizeAllowedModels(models []string) ([]string, error) {
	if len(models) == 0 {
		return []string{}, nil
	}
	if len(models) > MaxAllowedModels {
		return nil, fmt.Errorf("allowed_models must contain at most %d entries", MaxAllowedModels)
	}

	out := make([]string, 0, len(models))
	seen := make(map[string]struct{}, len(models))
	for _, m := range models {
		trimmed := strings.TrimSpace(m)
		if trimmed == "" {
			return nil, errors.New("allowed_models entries must not be empty")
		}
		if len(trimmed) > MaxFieldBytes {
			return nil, fmt.Errorf("allowed_models entries must not exceed %d bytes", MaxFieldBytes)
		}
		if _, exists := seen[trimmed]; exists {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out, nil
}

// AllowsModel reports whether allowed permits model (case-sensitive exact match).
// An empty slice or "*" allows any model.
func AllowsModel(allowed []string, model string) bool {
	if len(allowed) == 0 {
		return true
	}
	target := strings.TrimSpace(model)
	for _, entry := range allowed {
		if entry == "*" || entry == target {
			return true
		}
	}
	return false
}

// ConstantTimeMatch compares two non-empty secrets in constant time.
func ConstantTimeMatch(provided, expected string) bool {
	if provided == "" || expected == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) == 1
}
