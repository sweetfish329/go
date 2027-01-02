package repository

import (
	"database/sql"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/sweetfish329/go/kifu/backend/internal/model"
	"github.com/sweetfish329/go/kifu/backend/internal/sgfcompress"
)

type KifuRepository struct {
	db *sql.DB
}

func NewKifuRepository(db *sql.DB) *KifuRepository {
	return &KifuRepository{db: db}
}

func (r *KifuRepository) Save(kifu *model.Kifu) error {
	id, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("failed to generate UUIDv7: %w", err)
	}
	kifu.ID = id.String()

	query := `
	INSERT INTO kifus (
		id, title, black_player, black_rank, white_player, white_rank,
		game_date, result, komi, handicap, sgf_data, uploaded_by, is_private,
		ogp_image, thumbnail_image
	) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
	RETURNING created_at, updated_at`

	compressedSgf, err := sgfcompress.Compress(kifu.SgfData)
	if err != nil {
		return fmt.Errorf("failed to compress SGF data: %w", err)
	}

	var ogpData interface{} = kifu.OgpImage
	if len(kifu.OgpImage) == 0 {
		ogpData = nil
	}
	var thumbData interface{} = kifu.ThumbnailImage
	if len(kifu.ThumbnailImage) == 0 {
		thumbData = nil
	}

	err = r.db.QueryRow(
		query,
		kifu.ID,
		kifu.Title,
		kifu.BlackPlayer,
		kifu.BlackRank,
		kifu.WhitePlayer,
		kifu.WhiteRank,
		kifu.GameDate,
		kifu.Result,
		kifu.Komi,
		kifu.Handicap,
		compressedSgf,
		kifu.UploadedBy,
		kifu.IsPrivate,
		ogpData,
		thumbData,
	).Scan(&kifu.CreatedAt, &kifu.UpdatedAt)

	if err != nil {
		return fmt.Errorf("failed to save kifu: %w", err)
	}

	if ogpData != nil {
		kifu.HasOgp = true
	}

	return nil
}

func scanKifuSummary(s rowScanner) (*model.Kifu, error) {
	k := &model.Kifu{}
	var gameDate string
	err := s.Scan(
		&k.ID, &k.Title, &k.BlackPlayer, &k.BlackRank, &k.WhitePlayer, &k.WhiteRank,
		&gameDate, &k.Result, &k.Komi, &k.Handicap, &k.UploadedBy, &k.ShareToken, &k.ShareExpiresAt, &k.IsPrivate, &k.CreatedAt, &k.UpdatedAt,
		&k.HasOgp,
	)
	if err != nil {
		return nil, err
	}
	if len(gameDate) >= 10 {
		k.GameDate = gameDate[:10]
	} else {
		k.GameDate = gameDate
	}
	return k, nil
}

func scanKifuDetail(s rowScanner) (*model.Kifu, error) {
	k := &model.Kifu{}
	var gameDate string
	var rawSgf []byte
	err := s.Scan(
		&k.ID, &k.Title, &k.BlackPlayer, &k.BlackRank, &k.WhitePlayer, &k.WhiteRank,
		&gameDate, &k.Result, &k.Komi, &k.Handicap, &rawSgf, &k.UploadedBy, &k.ShareToken, &k.ShareExpiresAt, &k.IsPrivate, &k.CreatedAt, &k.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	sgfStr, err := sgfcompress.Decompress(rawSgf)
	if err != nil {
		return nil, fmt.Errorf("failed to decompress SGF: %w", err)
	}
	k.SgfData = sgfStr

	if len(gameDate) >= 10 {
		k.GameDate = gameDate[:10]
	} else {
		k.GameDate = gameDate
	}
	return k, nil
}

func (r *KifuRepository) FindAllByUser(userID string) ([]*model.Kifu, error) {
	query := `
	SELECT id, title, black_player, black_rank, white_player, white_rank,
	       game_date, result, komi, handicap, uploaded_by, share_token, share_expires_at, is_private, created_at, updated_at,
	       (ogp_image IS NOT NULL AND octet_length(ogp_image) > 0) AS has_ogp
	FROM kifus
	WHERE uploaded_by = $1
	ORDER BY created_at DESC`

	rows, err := r.db.Query(query, userID)
	if err != nil {
		return nil, fmt.Errorf("failed to find all user kifus: %w", err)
	}
	defer func() { _ = rows.Close() }()

	kifus := []*model.Kifu{}
	for rows.Next() {
		k, err := scanKifuSummary(rows)
		if err != nil {
			return nil, fmt.Errorf("failed to scan kifu row: %w", err)
		}
		kifus = append(kifus, k)
	}

	return kifus, nil
}

func (r *KifuRepository) FindByID(id string) (*model.Kifu, error) {
	query := `
	SELECT id, title, black_player, black_rank, white_player, white_rank,
	       game_date, result, komi, handicap, sgf_data, uploaded_by, share_token, share_expires_at, is_private, created_at, updated_at
	FROM kifus
	WHERE id = $1`

	k, err := scanKifuDetail(r.db.QueryRow(query, id))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil // not found
		}
		return nil, fmt.Errorf("failed to find kifu by id: %w", err)
	}

	return k, nil
}

func (r *KifuRepository) FindByShareToken(token string) (*model.Kifu, error) {
	query := `
	SELECT id, title, black_player, black_rank, white_player, white_rank,
	       game_date, result, komi, handicap, sgf_data, uploaded_by, share_token, share_expires_at, is_private, created_at, updated_at
	FROM kifus
	WHERE share_token = $1`

	k, err := scanKifuDetail(r.db.QueryRow(query, token))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to find kifu by share token: %w", err)
	}

	return k, nil
}

func (r *KifuRepository) FindAllPublicByUser(userID string) ([]*model.Kifu, error) {
	query := `
	SELECT id, title, black_player, black_rank, white_player, white_rank,
	       game_date, result, komi, handicap, uploaded_by, share_token, share_expires_at, is_private, created_at, updated_at,
	       (ogp_image IS NOT NULL AND octet_length(ogp_image) > 0) AS has_ogp
	FROM kifus
	WHERE uploaded_by = $1 AND is_private = false
	ORDER BY created_at DESC`

	rows, err := r.db.Query(query, userID)
	if err != nil {
		return nil, fmt.Errorf("failed to find all public user kifus: %w", err)
	}
	defer func() { _ = rows.Close() }()

	kifus := []*model.Kifu{}
	for rows.Next() {
		k, err := scanKifuSummary(rows)
		if err != nil {
			return nil, fmt.Errorf("failed to scan public kifu row: %w", err)
		}
		kifus = append(kifus, k)
	}

	return kifus, nil
}

func (r *KifuRepository) FindByIDAndUser(id string, userID string) (*model.Kifu, error) {
	query := `
	SELECT id, title, black_player, black_rank, white_player, white_rank,
	       game_date, result, komi, handicap, sgf_data, uploaded_by, share_token, share_expires_at, is_private, created_at, updated_at
	FROM kifus
	WHERE id = $1 AND uploaded_by = $2`

	k, err := scanKifuDetail(r.db.QueryRow(query, id, userID))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil // not found
		}
		return nil, fmt.Errorf("failed to find kifu by id and user: %w", err)
	}

	return k, nil
}

func (r *KifuRepository) UpdateShare(id string, token *string, expiresAt *interface{}) error {
	query := `
	UPDATE kifus
	SET share_token = $1, share_expires_at = $2, updated_at = CURRENT_TIMESTAMP
	WHERE id = $3`

	_, err := r.db.Exec(query, token, expiresAt, id)
	if err != nil {
		return fmt.Errorf("failed to update kifu share settings: %w", err)
	}
	return nil
}

func (r *KifuRepository) UpdatePrivacy(id string, isPrivate bool) error {
	query := `
	UPDATE kifus
	SET is_private = $1, updated_at = CURRENT_TIMESTAMP
	WHERE id = $2`

	_, err := r.db.Exec(query, isPrivate, id)
	if err != nil {
		return fmt.Errorf("failed to update kifu privacy settings: %w", err)
	}
	return nil
}

func (r *KifuRepository) Delete(id string) error {
	query := `DELETE FROM kifus WHERE id = $1`
	_, err := r.db.Exec(query, id)
	if err != nil {
		return fmt.Errorf("failed to delete kifu: %w", err)
	}
	return nil
}

func (r *KifuRepository) UpdateSgfData(id string, sgfData string) error {
	compressedSgf, err := sgfcompress.Compress(sgfData)
	if err != nil {
		return fmt.Errorf("failed to compress SGF data: %w", err)
	}

	query := `UPDATE kifus SET sgf_data = $1, updated_at = CURRENT_TIMESTAMP WHERE id = $2`
	_, err = r.db.Exec(query, compressedSgf, id)
	if err != nil {
		return fmt.Errorf("failed to update kifu SGF data: %w", err)
	}
	return nil
}

func (r *KifuRepository) UpdateMetadata(kifu *model.Kifu) error {
	compressedSgf, err := sgfcompress.Compress(kifu.SgfData)
	if err != nil {
		return fmt.Errorf("failed to compress SGF data: %w", err)
	}

	query := `
	UPDATE kifus
	SET title = $1, black_player = $2, black_rank = $3,
	    white_player = $4, white_rank = $5, game_date = $6,
	    result = $7, komi = $8, handicap = $9,
	    sgf_data = $10, updated_at = CURRENT_TIMESTAMP
	WHERE id = $11`

	_, err = r.db.Exec(query,
		kifu.Title, kifu.BlackPlayer, kifu.BlackRank,
		kifu.WhitePlayer, kifu.WhiteRank, kifu.GameDate,
		kifu.Result, kifu.Komi, kifu.Handicap,
		compressedSgf, kifu.ID,
	)
	if err != nil {
		return fmt.Errorf("failed to update kifu metadata: %w", err)
	}
	return nil
}

func (r *KifuRepository) UpdateOgpImage(id string, ogpData []byte) error {
	query := `UPDATE kifus SET ogp_image = $1, updated_at = CURRENT_TIMESTAMP WHERE id = $2`
	_, err := r.db.Exec(query, ogpData, id)
	if err != nil {
		return fmt.Errorf("failed to update ogp image: %w", err)
	}
	return nil
}

func (r *KifuRepository) GetOgpImage(id string) ([]byte, error) {
	query := `SELECT ogp_image FROM kifus WHERE id = $1`
	var imgData []byte
	err := r.db.QueryRow(query, id).Scan(&imgData)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get ogp image: %w", err)
	}
	return imgData, nil
}

func (r *KifuRepository) GetOgpImageByShareToken(token string) ([]byte, error) {
	query := `SELECT ogp_image FROM kifus WHERE share_token = $1`
	var imgData []byte
	err := r.db.QueryRow(query, token).Scan(&imgData)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get ogp image by share token: %w", err)
	}
	return imgData, nil
}

func (r *KifuRepository) GetThumbnailImage(id string) ([]byte, error) {
	query := `SELECT thumbnail_image FROM kifus WHERE id = $1`
	var imgData []byte
	err := r.db.QueryRow(query, id).Scan(&imgData)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get thumbnail image: %w", err)
	}
	if len(imgData) == 0 {
		return r.GetOgpImage(id)
	}
	return imgData, nil
}

func (r *KifuRepository) GetThumbnailImageByShareToken(token string) ([]byte, error) {
	query := `SELECT thumbnail_image FROM kifus WHERE share_token = $1`
	var imgData []byte
	err := r.db.QueryRow(query, token).Scan(&imgData)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get thumbnail image by share token: %w", err)
	}
	if len(imgData) == 0 {
		return r.GetOgpImageByShareToken(token)
	}
	return imgData, nil
}

func (r *KifuRepository) FindRandomPublic() (*model.Kifu, error) {
	query := `
	SELECT id, title, black_player, black_rank, white_player, white_rank,
	       game_date, result, komi, handicap, sgf_data, uploaded_by, share_token, share_expires_at, is_private, created_at, updated_at
	FROM kifus
	WHERE is_private = false
	ORDER BY RANDOM()
	LIMIT 1`

	k, err := scanKifuDetail(r.db.QueryRow(query))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil // not found
		}
		return nil, fmt.Errorf("failed to find random public kifu: %w", err)
	}

	return k, nil
}

// SitemapEntry represents a minimal public kifu record for sitemap generation.
type SitemapEntry struct {
	ID         string
	UploadedBy string
	UpdatedAt  string
}

// FindPublicSitemapEntries returns only non-private kifus with an owner for sitemap.xml.
// Private kifus (is_private = true) and unowned records are strictly excluded.
func (r *KifuRepository) FindPublicSitemapEntries() ([]SitemapEntry, error) {
	query := `
	SELECT id, uploaded_by, updated_at
	FROM kifus
	WHERE is_private = false AND uploaded_by IS NOT NULL AND uploaded_by <> ''
	ORDER BY updated_at DESC`

	rows, err := r.db.Query(query)
	if err != nil {
		return nil, fmt.Errorf("failed to find public kifus for sitemap: %w", err)
	}
	defer func() { _ = rows.Close() }()

	entries := []SitemapEntry{}
	for rows.Next() {
		var e SitemapEntry
		var updatedAt sql.NullTime
		if err := rows.Scan(&e.ID, &e.UploadedBy, &updatedAt); err != nil {
			return nil, fmt.Errorf("failed to scan sitemap entry: %w", err)
		}
		if updatedAt.Valid {
			e.UpdatedAt = updatedAt.Time.UTC().Format("2006-01-02")
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating sitemap rows: %w", err)
	}

	return entries, nil
}
