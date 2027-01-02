package repository

import (
	"database/sql"
	"errors"
	"fmt"
	"log"

	"github.com/google/uuid"
	"github.com/sweetfish329/go/kifu/backend/internal/model"
)

type EngineProfileRepository struct {
	db *sql.DB
}

func NewEngineProfileRepository(db *sql.DB) *EngineProfileRepository {
	return &EngineProfileRepository{db: db}
}

func scanEngineProfile(row interface{ Scan(dest ...any) error }) (*model.UserEngineProfile, error) {
	p := &model.UserEngineProfile{}
	var encryptedToken string
	err := row.Scan(
		&p.ID,
		&p.UserID,
		&p.Name,
		&p.EngineType,
		&p.EndpointURL,
		&encryptedToken,
		&p.DefaultVisits,
		&p.MaxCandidates,
		&p.ExtraConfig,
		&p.IsDefault,
		&p.CreatedAt,
		&p.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	if encryptedToken != "" {
		p.HasAuthToken = true
		decrypted, err := decrypt(encryptedToken)
		if err != nil {
			log.Printf("Warning: failed to decrypt auth_token for engine profile %s: %v", p.ID, err)
		} else {
			p.AuthToken = decrypted
		}
	}
	if p.ExtraConfig == "" {
		p.ExtraConfig = "{}"
	}
	return p, nil
}

func (r *EngineProfileRepository) FindByUserID(userID string) ([]*model.UserEngineProfile, error) {
	query := `
	SELECT id, user_id, name, engine_type, endpoint_url, auth_token,
	       default_visits, max_candidates, extra_config, is_default, created_at, updated_at
	FROM user_engine_profiles
	WHERE user_id = $1
	ORDER BY is_default DESC, created_at ASC`

	rows, err := r.db.Query(query, userID)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch engine profiles: %w", err)
	}
	defer func() { _ = rows.Close() }()

	profiles := []*model.UserEngineProfile{}
	for rows.Next() {
		p, err := scanEngineProfile(rows)
		if err != nil {
			return nil, fmt.Errorf("failed to scan engine profile: %w", err)
		}
		profiles = append(profiles, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating engine profile rows: %w", err)
	}
	return profiles, nil
}

func (r *EngineProfileRepository) FindByID(id string) (*model.UserEngineProfile, error) {
	query := `
	SELECT id, user_id, name, engine_type, endpoint_url, auth_token,
	       default_visits, max_candidates, extra_config, is_default, created_at, updated_at
	FROM user_engine_profiles
	WHERE id = $1`

	p, err := scanEngineProfile(r.db.QueryRow(query, id))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to fetch engine profile: %w", err)
	}
	return p, nil
}

func (r *EngineProfileRepository) CountByUserID(userID string) (int, error) {
	var count int
	err := r.db.QueryRow(`SELECT COUNT(*) FROM user_engine_profiles WHERE user_id = $1`, userID).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("failed to count engine profiles: %w", err)
	}
	return count, nil
}

var ErrMaxEngineProfilesReached = errors.New("maximum number of engine profiles reached")

func (r *EngineProfileRepository) Create(p *model.UserEngineProfile) error {
	return r.CreateWithLimit(p, 0)
}

func (r *EngineProfileRepository) CreateWithLimit(p *model.UserEngineProfile, maxProfiles int) error {
	if p.ID == "" {
		p.ID = uuid.NewString()
	}
	if p.ExtraConfig == "" {
		p.ExtraConfig = "{}"
	}

	encryptedToken := ""
	if p.AuthToken != "" {
		enc, err := encrypt(p.AuthToken)
		if err != nil {
			return fmt.Errorf("failed to encrypt auth token: %w", err)
		}
		encryptedToken = enc
	}

	tx, err := r.db.Begin()
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Automatically set first profile for the user as default and enforce limit atomically
	var existingCount int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM user_engine_profiles WHERE user_id = $1`, p.UserID).Scan(&existingCount); err != nil {
		return fmt.Errorf("failed to count existing engine profiles: %w", err)
	}
	if maxProfiles > 0 && existingCount >= maxProfiles {
		return ErrMaxEngineProfilesReached
	}
	if existingCount == 0 {
		p.IsDefault = true
	}

	if p.IsDefault {
		if _, err := tx.Exec(`UPDATE user_engine_profiles SET is_default = FALSE, updated_at = CURRENT_TIMESTAMP WHERE user_id = $1`, p.UserID); err != nil {
			return fmt.Errorf("failed to reset default engine profile: %w", err)
		}
	}

	query := `
	INSERT INTO user_engine_profiles (
		id, user_id, name, engine_type, endpoint_url, auth_token,
		default_visits, max_candidates, extra_config, is_default, created_at, updated_at
	)
	VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`

	if _, err := tx.Exec(query,
		p.ID, p.UserID, p.Name, p.EngineType, p.EndpointURL, encryptedToken,
		p.DefaultVisits, p.MaxCandidates, p.ExtraConfig, p.IsDefault,
	); err != nil {
		return fmt.Errorf("failed to create engine profile: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit engine profile creation: %w", err)
	}
	p.HasAuthToken = p.AuthToken != ""
	return nil
}

// Update updates an existing profile. If keepExistingToken is true, the stored auth_token is preserved.
func (r *EngineProfileRepository) Update(p *model.UserEngineProfile, keepExistingToken bool) error {
	if p.ExtraConfig == "" {
		p.ExtraConfig = "{}"
	}

	tx, err := r.db.Begin()
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if p.IsDefault {
		if _, err := tx.Exec(`UPDATE user_engine_profiles SET is_default = FALSE, updated_at = CURRENT_TIMESTAMP WHERE user_id = $1 AND id <> $2`, p.UserID, p.ID); err != nil {
			return fmt.Errorf("failed to reset default engine profile: %w", err)
		}
	}

	if keepExistingToken {
		query := `
		UPDATE user_engine_profiles
		SET name = $1, engine_type = $2, endpoint_url = $3,
		    default_visits = $4, max_candidates = $5, extra_config = $6,
		    is_default = $7, updated_at = CURRENT_TIMESTAMP
		WHERE id = $8 AND user_id = $9`
		if _, err := tx.Exec(query,
			p.Name, p.EngineType, p.EndpointURL,
			p.DefaultVisits, p.MaxCandidates, p.ExtraConfig,
			p.IsDefault, p.ID, p.UserID,
		); err != nil {
			return fmt.Errorf("failed to update engine profile: %w", err)
		}
	} else {
		encryptedToken := ""
		if p.AuthToken != "" {
			enc, err := encrypt(p.AuthToken)
			if err != nil {
				return fmt.Errorf("failed to encrypt auth token: %w", err)
			}
			encryptedToken = enc
		}
		query := `
		UPDATE user_engine_profiles
		SET name = $1, engine_type = $2, endpoint_url = $3, auth_token = $4,
		    default_visits = $5, max_candidates = $6, extra_config = $7,
		    is_default = $8, updated_at = CURRENT_TIMESTAMP
		WHERE id = $9 AND user_id = $10`
		if _, err := tx.Exec(query,
			p.Name, p.EngineType, p.EndpointURL, encryptedToken,
			p.DefaultVisits, p.MaxCandidates, p.ExtraConfig,
			p.IsDefault, p.ID, p.UserID,
		); err != nil {
			return fmt.Errorf("failed to update engine profile: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit engine profile update: %w", err)
	}
	return nil
}

func (r *EngineProfileRepository) Delete(id string, userID string) error {
	tx, err := r.db.Begin()
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var wasDefault bool
	err = tx.QueryRow(`SELECT is_default FROM user_engine_profiles WHERE id = $1 AND user_id = $2`, id, userID).Scan(&wasDefault)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return fmt.Errorf("failed to query engine profile before delete: %w", err)
	}

	if _, err := tx.Exec(`DELETE FROM user_engine_profiles WHERE id = $1 AND user_id = $2`, id, userID); err != nil {
		return fmt.Errorf("failed to delete engine profile: %w", err)
	}

	if wasDefault {
		var nextID string
		err = tx.QueryRow(`SELECT id FROM user_engine_profiles WHERE user_id = $1 ORDER BY created_at ASC LIMIT 1`, userID).Scan(&nextID)
		if err == nil && nextID != "" {
			if _, err := tx.Exec(`UPDATE user_engine_profiles SET is_default = TRUE, updated_at = CURRENT_TIMESTAMP WHERE id = $1`, nextID); err != nil {
				return fmt.Errorf("failed to promote next default engine profile: %w", err)
			}
		}
	}

	return tx.Commit()
}
