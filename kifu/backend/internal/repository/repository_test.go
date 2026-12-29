package repository

import (
	"database/sql"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/sweetfish329/go/kifu/backend/internal/model"
)

func setupTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("Failed to open in-memory sqlite: %v", err)
	}

	schema := `
	CREATE TABLE users (
		id TEXT PRIMARY KEY,
		username VARCHAR(100) UNIQUE NOT NULL,
		password_hash VARCHAR(255),
		created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	);
	CREATE TABLE user_oauths (
		id TEXT PRIMARY KEY,
		user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		provider VARCHAR(50) NOT NULL,
		provider_user_id VARCHAR(255) NOT NULL,
		created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		CONSTRAINT unique_provider_user UNIQUE (provider, provider_user_id)
	);
	CREATE TABLE kifus (
		id TEXT PRIMARY KEY,
		title VARCHAR(255) NOT NULL,
		black_player VARCHAR(100) NOT NULL,
		black_rank VARCHAR(20) NOT NULL,
		white_player VARCHAR(100) NOT NULL,
		white_rank VARCHAR(20) NOT NULL,
		game_date TEXT NOT NULL,
		result VARCHAR(50) NOT NULL,
		komi NUMERIC(3, 1) NOT NULL DEFAULT 6.5,
		handicap INTEGER NOT NULL DEFAULT 0,
		sgf_data TEXT NOT NULL,
		uploaded_by TEXT REFERENCES users(id) ON DELETE SET NULL,
		share_token VARCHAR(100) UNIQUE,
		share_expires_at TIMESTAMP,
		is_private BOOLEAN NOT NULL DEFAULT TRUE,
		ogp_image BLOB,
		thumbnail_image BLOB,
		created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	);
	CREATE TABLE reviews (
		id TEXT PRIMARY KEY,
		kifu_id TEXT NOT NULL REFERENCES kifus(id) ON DELETE CASCADE,
		user_id TEXT REFERENCES users(id) ON DELETE SET NULL,
		move_number INTEGER NOT NULL,
		node_path VARCHAR(255) NOT NULL,
		reviewer_name VARCHAR(100) NOT NULL,
		comment TEXT NOT NULL,
		variations TEXT NOT NULL DEFAULT '',
		created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	);
	CREATE TABLE oauth_settings (
		provider VARCHAR(50) PRIMARY KEY,
		client_id TEXT NOT NULL,
		client_secret TEXT NOT NULL,
		redirect_url TEXT NOT NULL,
		enabled BOOLEAN NOT NULL DEFAULT true,
		updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	);
	CREATE TABLE site_settings (
		key VARCHAR(100) PRIMARY KEY,
		value TEXT NOT NULL,
		updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	);
	CREATE TABLE refresh_tokens (
		id TEXT PRIMARY KEY,
		user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		token_hash TEXT UNIQUE NOT NULL,
		family_id TEXT NOT NULL,
		expires_at TIMESTAMP NOT NULL,
		revoked_at TIMESTAMP,
		replaced_by TEXT,
		user_agent TEXT NOT NULL DEFAULT '',
		created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	);
	`

	if _, err := db.Exec(schema); err != nil {
		t.Fatalf("Failed to initialize test schema: %v", err)
	}

	return db
}

func TestUserRepository(t *testing.T) {
	db := setupTestDB(t)
	defer func() { _ = db.Close() }()

	repo := NewUserRepository(db)

	pwdHash := "hash123"
	user := &model.User{
		Username:     "tester",
		PasswordHash: &pwdHash,
	}

	if err := repo.Create(user); err != nil {
		t.Fatalf("Create user failed: %v", err)
	}
	if user.ID == "" {
		t.Fatal("Expected non-empty user ID")
	}

	// FindByID
	found, err := repo.FindByID(user.ID)
	if err != nil {
		t.Fatalf("FindByID failed: %v", err)
	}
	if found == nil || found.Username != "tester" {
		t.Errorf("Expected username 'tester', got %v", found)
	}

	// UpdateUsername
	if err := repo.UpdateUsername(user.ID, "tester_new"); err != nil {
		t.Fatalf("UpdateUsername failed: %v", err)
	}
	found, _ = repo.FindByID(user.ID)
	if found.Username != "tester_new" {
		t.Errorf("Expected username 'tester_new', got %q", found.Username)
	}

	// CreateWithOAuth
	oauthUser := &model.User{Username: "oauth_tester"}
	oauth := &model.UserOAuth{Provider: "google", ProviderUserID: "g-12345"}
	if err := repo.CreateWithOAuth(oauthUser, oauth); err != nil {
		t.Fatalf("CreateWithOAuth failed: %v", err)
	}

	foundOAuth, err := repo.FindByOAuth("google", "g-12345")
	if err != nil {
		t.Fatalf("FindByOAuth failed: %v", err)
	}
	if foundOAuth == nil || foundOAuth.Username != "oauth_tester" {
		t.Errorf("Expected oauth user 'oauth_tester', got %v", foundOAuth)
	}
}

func TestKifuRepository(t *testing.T) {
	db := setupTestDB(t)
	defer func() { _ = db.Close() }()

	userRepo := NewUserRepository(db)
	user := &model.User{Username: "kifu_owner"}
	if err := userRepo.Create(user); err != nil {
		t.Fatalf("Create user failed: %v", err)
	}

	repo := NewKifuRepository(db)
	kifu := &model.Kifu{
		Title:          "Test Match",
		BlackPlayer:    "Player A",
		BlackRank:      "1d",
		WhitePlayer:    "Player B",
		WhiteRank:      "2d",
		GameDate:       "2026-03-19",
		Result:         "B+R",
		Komi:           6.5,
		Handicap:       0,
		SgfData:        "(;GM[1])",
		ThumbnailImage: []byte("original_thumbnail_bytes"),
		UploadedBy:     &user.ID,
		IsPrivate:      true,
	}

	if err := repo.Save(kifu); err != nil {
		t.Fatalf("Save kifu failed: %v", err)
	}
	if kifu.ID == "" {
		t.Fatal("Expected non-empty kifu ID")
	}

	// FindByID
	found, err := repo.FindByID(kifu.ID)
	if err != nil || found == nil {
		t.Fatalf("FindByID failed: %v", err)
	}
	if found.Title != "Test Match" {
		t.Errorf("Expected title 'Test Match', got %q", found.Title)
	}
	if found.SgfData != "(;GM[1])" {
		t.Errorf("Expected SgfData '(;GM[1])', got %q", found.SgfData)
	}

	// Legacy plain text compatibility test
	_, err = db.Exec(`
		INSERT INTO kifus (
			id, title, black_player, black_rank, white_player, white_rank,
			game_date, result, komi, handicap, sgf_data, uploaded_by, is_private
		) VALUES ('legacy-id', 'Legacy Match', 'P1', '1d', 'P2', '2d', '2026-01-01', 'B+R', 6.5, 0, '(;GM[1]SZ[19])', $1, true)
	`, user.ID)
	if err != nil {
		t.Fatalf("Failed to insert legacy plain text kifu: %v", err)
	}
	legacyFound, err := repo.FindByID("legacy-id")
	if err != nil || legacyFound == nil {
		t.Fatalf("Failed to find legacy kifu: %v", err)
	}
	if legacyFound.SgfData != "(;GM[1]SZ[19])" {
		t.Errorf("Expected legacy SgfData '(;GM[1]SZ[19])', got %q", legacyFound.SgfData)
	}

	// UpdateShare & FindByShareToken
	token := "share-token-xyz"
	var exp interface{} = time.Now().Add(24 * time.Hour)
	if err := repo.UpdateShare(kifu.ID, &token, &exp); err != nil {
		t.Fatalf("UpdateShare failed: %v", err)
	}

	shared, err := repo.FindByShareToken(token)
	if err != nil || shared == nil {
		t.Fatalf("FindByShareToken failed: %v", err)
	}
	if shared.ID != kifu.ID {
		t.Errorf("Expected shared kifu ID %q, got %q", kifu.ID, shared.ID)
	}

	// UpdatePrivacy & FindAllPublicByUser
	if err := repo.UpdatePrivacy(kifu.ID, false); err != nil {
		t.Fatalf("UpdatePrivacy failed: %v", err)
	}
	publicKifus, err := repo.FindAllPublicByUser(user.ID)
	if err != nil {
		t.Fatalf("FindAllPublicByUser failed: %v", err)
	}
	if len(publicKifus) != 1 {
		t.Errorf("Expected 1 public kifu, got %d", len(publicKifus))
	}

	// UpdateOgpImage should update ogp_image without overwriting thumbnail_image
	ogpData := []byte("fake_ogp_image_bytes")
	if err := repo.UpdateOgpImage(kifu.ID, ogpData); err != nil {
		t.Fatalf("UpdateOgpImage failed: %v", err)
	}
	gotOgp, err := repo.GetOgpImage(kifu.ID)
	if err != nil || string(gotOgp) != "fake_ogp_image_bytes" {
		t.Errorf("GetOgpImage failed, got: %s", string(gotOgp))
	}
	gotThumb, err := repo.GetThumbnailImage(kifu.ID)
	if err != nil || string(gotThumb) != "original_thumbnail_bytes" {
		t.Errorf("GetThumbnailImage should remain unchanged, got: %s", string(gotThumb))
	}

	// UpdateMetadata should update metadata columns and sgf_data without touching ogp_image or thumbnail_image
	kifu.Title = "Updated Title"
	kifu.BlackPlayer = "Black Pro"
	kifu.BlackRank = "9p"
	kifu.WhitePlayer = "White Pro"
	kifu.WhiteRank = "9p"
	kifu.GameDate = "2026-11-03"
	kifu.Result = "B+R"
	kifu.Komi = 7.5
	kifu.Handicap = 0
	kifu.SgfData = "(;GM[1]PB[Black Pro]PW[White Pro]RE[B+R])"

	if err := repo.UpdateMetadata(kifu); err != nil {
		t.Fatalf("UpdateMetadata failed: %v", err)
	}

	foundUpdated, err := repo.FindByID(kifu.ID)
	if err != nil || foundUpdated == nil {
		t.Fatalf("FindByID after UpdateMetadata failed: %v", err)
	}
	if foundUpdated.Title != "Updated Title" {
		t.Errorf("Expected title 'Updated Title', got %q", foundUpdated.Title)
	}
	if foundUpdated.BlackPlayer != "Black Pro" {
		t.Errorf("Expected BlackPlayer 'Black Pro', got %q", foundUpdated.BlackPlayer)
	}
	if foundUpdated.BlackRank != "9p" {
		t.Errorf("Expected BlackRank '9p', got %q", foundUpdated.BlackRank)
	}
	if foundUpdated.WhitePlayer != "White Pro" {
		t.Errorf("Expected WhitePlayer 'White Pro', got %q", foundUpdated.WhitePlayer)
	}
	if foundUpdated.WhiteRank != "9p" {
		t.Errorf("Expected WhiteRank '9p', got %q", foundUpdated.WhiteRank)
	}
	if foundUpdated.GameDate != "2026-11-03" {
		t.Errorf("Expected GameDate '2026-11-03', got %q", foundUpdated.GameDate)
	}
	if foundUpdated.Result != "B+R" {
		t.Errorf("Expected Result 'B+R', got %q", foundUpdated.Result)
	}
	if foundUpdated.Komi != 7.5 {
		t.Errorf("Expected Komi 7.5, got %f", foundUpdated.Komi)
	}
	if foundUpdated.Handicap != 0 {
		t.Errorf("Expected Handicap 0, got %d", foundUpdated.Handicap)
	}
	if foundUpdated.SgfData != "(;GM[1]PB[Black Pro]PW[White Pro]RE[B+R])" {
		t.Errorf("Expected updated SgfData, got %q", foundUpdated.SgfData)
	}

	// Verify images are still preserved after UpdateMetadata
	gotOgpAfterMeta, err := repo.GetOgpImage(kifu.ID)
	if err != nil || string(gotOgpAfterMeta) != "fake_ogp_image_bytes" {
		t.Errorf("GetOgpImage should remain unchanged after metadata update, got: %s", string(gotOgpAfterMeta))
	}
	gotThumbAfterMeta, err := repo.GetThumbnailImage(kifu.ID)
	if err != nil || string(gotThumbAfterMeta) != "original_thumbnail_bytes" {
		t.Errorf("GetThumbnailImage should remain unchanged after metadata update, got: %s", string(gotThumbAfterMeta))
	}

	// Delete
	if err := repo.Delete(kifu.ID); err != nil {
		t.Fatalf("Delete kifu failed: %v", err)
	}
	foundAfterDelete, _ := repo.FindByID(kifu.ID)
	if foundAfterDelete != nil {
		t.Errorf("Expected nil after delete, got %v", foundAfterDelete)
	}
}

func TestReviewRepository(t *testing.T) {
	db := setupTestDB(t)
	defer func() { _ = db.Close() }()

	userRepo := NewUserRepository(db)
	user := &model.User{Username: "reviewer"}
	_ = userRepo.Create(user)

	kifuRepo := NewKifuRepository(db)
	kifu := &model.Kifu{
		Title:          "Review Game",
		BlackPlayer:    "A",
		WhitePlayer:    "B",
		GameDate:       "2026-03-19",
		Result:         "B+R",
		SgfData:        "(;GM[1])",
		ThumbnailImage: []byte("original_thumbnail_bytes"),
		UploadedBy:     &user.ID,
		IsPrivate:      true,
	}
	_ = kifuRepo.Save(kifu)

	reviewRepo := NewReviewRepository(db)
	review := &model.Review{
		KifuID:       kifu.ID,
		UserID:       &user.ID,
		MoveNumber:   10,
		NodePath:     "0_10",
		ReviewerName: "Sensei",
		Comment:      "Nice move here",
		Variations:   "W[dp]",
	}

	if err := reviewRepo.Save(review); err != nil {
		t.Fatalf("Save review failed: %v", err)
	}
	if review.ID == "" {
		t.Fatal("Expected non-empty review ID")
	}

	// FindByKifuID
	reviews, err := reviewRepo.FindByKifuID(kifu.ID)
	if err != nil {
		t.Fatalf("FindByKifuID failed: %v", err)
	}
	if len(reviews) != 1 || reviews[0].Comment != "Nice move here" {
		t.Errorf("Expected 1 review with 'Nice move here', got %v", reviews)
	}

	// Update
	review.Comment = "Even better move"
	if err := reviewRepo.Update(review); err != nil {
		t.Fatalf("Update review failed: %v", err)
	}
	found, _ := reviewRepo.FindByID(review.ID)
	if found.Comment != "Even better move" {
		t.Errorf("Expected comment 'Even better move', got %q", found.Comment)
	}

	// Delete
	if err := reviewRepo.Delete(review.ID); err != nil {
		t.Fatalf("Delete review failed: %v", err)
	}
	foundAfterDelete, _ := reviewRepo.FindByID(review.ID)
	if foundAfterDelete != nil {
		t.Errorf("Expected nil after delete, got %v", foundAfterDelete)
	}
}

func TestSiteSettingRepository(t *testing.T) {
	db := setupTestDB(t)
	defer func() { _ = db.Close() }()

	repo := NewSiteSettingRepository(db)
	if err := repo.Save("title", "Custom Title"); err != nil {
		t.Fatalf("Save site setting failed: %v", err)
	}

	settings, err := repo.FindAll()
	if err != nil {
		t.Fatalf("FindAll site settings failed: %v", err)
	}
	if settings["title"] != "Custom Title" {
		t.Errorf("Expected title 'Custom Title', got %q", settings["title"])
	}
}

func TestRefreshTokenRepository(t *testing.T) {
	db := setupTestDB(t)
	defer func() { _ = db.Close() }()

	userRepo := NewUserRepository(db)
	rtRepo := NewRefreshTokenRepository(db)

	user := &model.User{Username: "refresh_user"}
	if err := userRepo.Create(user); err != nil {
		t.Fatalf("Failed to create user: %v", err)
	}

	rt1 := &model.RefreshToken{
		UserID:    user.ID,
		TokenHash: "hash-1",
		ExpiresAt: time.Now().Add(24 * time.Hour),
		UserAgent: "test-agent",
	}
	if err := rtRepo.Create(rt1); err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if rt1.FamilyID == "" {
		t.Fatal("Expected FamilyID to be generated")
	}

	found, err := rtRepo.FindByTokenHash("hash-1")
	if err != nil || found == nil {
		t.Fatalf("FindByTokenHash failed: %v, found=%v", err, found)
	}

	// Rotate rt1 -> rt2
	rt2 := &model.RefreshToken{
		UserID:    user.ID,
		TokenHash: "hash-2",
		FamilyID:  rt1.FamilyID,
		ExpiresAt: time.Now().Add(24 * time.Hour),
		UserAgent: "test-agent",
	}
	if err := rtRepo.Rotate(rt1.ID, rt2); err != nil {
		t.Fatalf("Rotate failed: %v", err)
	}

	// Re-rotating rt1 must return ErrRefreshTokenAlreadyUsed
	rt3 := &model.RefreshToken{
		UserID:    user.ID,
		TokenHash: "hash-3",
		FamilyID:  rt1.FamilyID,
		ExpiresAt: time.Now().Add(24 * time.Hour),
	}
	if err := rtRepo.Rotate(rt1.ID, rt3); err != ErrRefreshTokenAlreadyUsed {
		t.Fatalf("Expected ErrRefreshTokenAlreadyUsed, got %v", err)
	}

	// Revoke family must revoke rt2 as well
	if err := rtRepo.RevokeFamily(rt1.FamilyID); err != nil {
		t.Fatalf("RevokeFamily failed: %v", err)
	}
	found2, err := rtRepo.FindByTokenHash("hash-2")
	if err != nil || found2 == nil || found2.RevokedAt == nil {
		t.Fatalf("Expected hash-2 to be revoked, got %+v (err=%v)", found2, err)
	}
}
