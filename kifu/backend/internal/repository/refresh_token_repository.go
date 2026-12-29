package repository

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/sweetfish329/go/kifu/backend/internal/model"
)

// ErrRefreshTokenAlreadyUsed is returned when rotating a token that has already been revoked or replaced.
var ErrRefreshTokenAlreadyUsed = errors.New("refresh token already revoked or replaced")

type RefreshTokenRepository struct {
	db *sql.DB
}

func NewRefreshTokenRepository(db *sql.DB) *RefreshTokenRepository {
	return &RefreshTokenRepository{db: db}
}

func (r *RefreshTokenRepository) Create(rt *model.RefreshToken) error {
	id, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("failed to generate refresh token UUIDv7: %w", err)
	}
	rt.ID = id.String()

	if rt.FamilyID == "" {
		familyID, err := uuid.NewV7()
		if err != nil {
			return fmt.Errorf("failed to generate token family UUIDv7: %w", err)
		}
		rt.FamilyID = familyID.String()
	}

	query := `
	INSERT INTO refresh_tokens (id, user_id, token_hash, family_id, expires_at, user_agent)
	VALUES ($1, $2, $3, $4, $5, $6)
	RETURNING created_at`

	err = r.db.QueryRow(
		query,
		rt.ID,
		rt.UserID,
		rt.TokenHash,
		rt.FamilyID,
		rt.ExpiresAt.UTC(),
		rt.UserAgent,
	).Scan(&rt.CreatedAt)
	if err != nil {
		return fmt.Errorf("failed to create refresh token: %w", err)
	}

	return nil
}

func (r *RefreshTokenRepository) FindByTokenHash(tokenHash string) (*model.RefreshToken, error) {
	query := `
	SELECT id, user_id, token_hash, family_id, expires_at, revoked_at, replaced_by, user_agent, created_at
	FROM refresh_tokens
	WHERE token_hash = $1`

	var rt model.RefreshToken
	err := r.db.QueryRow(query, tokenHash).Scan(
		&rt.ID,
		&rt.UserID,
		&rt.TokenHash,
		&rt.FamilyID,
		&rt.ExpiresAt,
		&rt.RevokedAt,
		&rt.ReplacedBy,
		&rt.UserAgent,
		&rt.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to find refresh token: %w", err)
	}

	return &rt, nil
}

// Rotate atomically revokes the old refresh token and inserts the replacement within the same family.
func (r *RefreshTokenRepository) Rotate(oldID string, newRT *model.RefreshToken) error {
	tx, err := r.db.Begin()
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	id, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("failed to generate refresh token UUIDv7: %w", err)
	}
	newRT.ID = id.String()

	updateQuery := `
	UPDATE refresh_tokens
	SET revoked_at = CURRENT_TIMESTAMP, replaced_by = $1
	WHERE id = $2 AND revoked_at IS NULL`

	res, err := tx.Exec(updateQuery, newRT.ID, oldID)
	if err != nil {
		return fmt.Errorf("failed to revoke old refresh token: %w", err)
	}

	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to check rows affected: %w", err)
	}
	if affected == 0 {
		return ErrRefreshTokenAlreadyUsed
	}

	insertQuery := `
	INSERT INTO refresh_tokens (id, user_id, token_hash, family_id, expires_at, user_agent)
	VALUES ($1, $2, $3, $4, $5, $6)
	RETURNING created_at`

	err = tx.QueryRow(
		insertQuery,
		newRT.ID,
		newRT.UserID,
		newRT.TokenHash,
		newRT.FamilyID,
		newRT.ExpiresAt.UTC(),
		newRT.UserAgent,
	).Scan(&newRT.CreatedAt)
	if err != nil {
		return fmt.Errorf("failed to insert rotated refresh token: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit refresh token rotation: %w", err)
	}

	return nil
}

func (r *RefreshTokenRepository) RevokeByTokenHash(tokenHash string) error {
	query := `
	UPDATE refresh_tokens
	SET revoked_at = CURRENT_TIMESTAMP
	WHERE token_hash = $1 AND revoked_at IS NULL`

	if _, err := r.db.Exec(query, tokenHash); err != nil {
		return fmt.Errorf("failed to revoke refresh token: %w", err)
	}
	return nil
}

func (r *RefreshTokenRepository) RevokeFamily(familyID string) error {
	query := `
	UPDATE refresh_tokens
	SET revoked_at = CURRENT_TIMESTAMP
	WHERE family_id = $1 AND revoked_at IS NULL`

	if _, err := r.db.Exec(query, familyID); err != nil {
		return fmt.Errorf("failed to revoke refresh token family: %w", err)
	}
	return nil
}

func (r *RefreshTokenRepository) DeleteExpired(now time.Time) error {
	query := `DELETE FROM refresh_tokens WHERE expires_at < $1`
	if _, err := r.db.Exec(query, now.UTC()); err != nil {
		return fmt.Errorf("failed to delete expired refresh tokens: %w", err)
	}
	return nil
}
