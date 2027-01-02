package handler

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/sweetfish329/go/kifu/backend/internal/model"
	"github.com/sweetfish329/go/kifu/backend/internal/repository"
)

func setupEngineAnalysisTestDB(t *testing.T) (*sql.DB, string, string) {
	t.Helper()
	t.Setenv("ENCRYPTION_KEY", "test-encryption-key-for-unit-tests")
	if os.Getenv("JWT_SECRET") == "" {
		t.Setenv("JWT_SECRET", "test-jwt-secret")
	}

	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	schema := `
	CREATE TABLE users (
		id TEXT PRIMARY KEY,
		username VARCHAR(100) UNIQUE NOT NULL,
		password_hash VARCHAR(255),
		created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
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
	CREATE TABLE user_engine_profiles (
		id TEXT PRIMARY KEY,
		user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		name VARCHAR(100) NOT NULL,
		engine_type VARCHAR(30) NOT NULL,
		endpoint_url TEXT NOT NULL,
		auth_token TEXT NOT NULL DEFAULT '',
		default_visits INTEGER NOT NULL DEFAULT 200,
		max_candidates INTEGER NOT NULL DEFAULT 5,
		extra_config TEXT NOT NULL DEFAULT '{}',
		is_default BOOLEAN NOT NULL DEFAULT FALSE,
		created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	);`
	if _, err := db.Exec(schema); err != nil {
		t.Fatalf("init schema: %v", err)
	}

	userRepo := repository.NewUserRepository(db)
	u := &model.User{Username: "owner1"}
	if err := userRepo.Create(u); err != nil {
		t.Fatalf("create user: %v", err)
	}

	kifuRepo := repository.NewKifuRepository(db)
	k := &model.Kifu{
		Title:       "Test Game",
		BlackPlayer: "Black",
		WhitePlayer: "White",
		GameDate:    "2026-01-01",
		Komi:        6.5,
		SgfData:     "(;GM[1]FF[4]SZ[19]KM[6.5];B[pd]C[memo];W[dd])",
		UploadedBy:  &u.ID,
		IsPrivate:   true,
	}
	if err := kifuRepo.Save(k); err != nil {
		t.Fatalf("create kifu: %v", err)
	}

	return db, u.ID, k.ID
}

func TestEngineHandler_MultiProfileLifecycle(t *testing.T) {
	db, userID, _ := setupEngineAnalysisTestDB(t)
	defer func() { _ = db.Close() }()

	h := NewEngineHandler(repository.NewEngineProfileRepository(db))

	// Create first profile (auto-default)
	body1 := `{"name":"Local KataGo","engine_type":"katago_ws","endpoint_url":"ws://127.0.0.1:8080","auth_token":"secret-1","default_visits":200,"max_candidates":5}`
	req1 := httptest.NewRequest(http.MethodPost, "/api/engine-profiles", bytes.NewBufferString(body1))
	req1 = req1.WithContext(context.WithValue(req1.Context(), UserIDKey, userID))
	w1 := httptest.NewRecorder()
	h.Create(w1, req1)
	if w1.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w1.Code, w1.Body.String())
	}
	var p1 model.UserEngineProfile
	_ = json.Unmarshal(w1.Body.Bytes(), &p1)
	if !p1.IsDefault || !p1.HasAuthToken {
		t.Fatalf("expected first profile default & has token, got %+v", p1)
	}

	// Verify DB stores encrypted token (not plaintext)
	var rawToken string
	if err := db.QueryRow(`SELECT auth_token FROM user_engine_profiles WHERE id = ?`, p1.ID).Scan(&rawToken); err != nil {
		t.Fatalf("query raw token: %v", err)
	}
	if rawToken == "secret-1" || rawToken == "" {
		t.Fatalf("expected encrypted token in DB, got %q", rawToken)
	}

	// Create second profile as default
	body2 := `{"name":"HTTP Server","engine_type":"katago_http","endpoint_url":"https://example.com/analyze","is_default":true}`
	req2 := httptest.NewRequest(http.MethodPost, "/api/engine-profiles", bytes.NewBufferString(body2))
	req2 = req2.WithContext(context.WithValue(req2.Context(), UserIDKey, userID))
	w2 := httptest.NewRecorder()
	h.Create(w2, req2)
	if w2.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w2.Code, w2.Body.String())
	}
	var p2 model.UserEngineProfile
	_ = json.Unmarshal(w2.Body.Bytes(), &p2)

	// Invalid scheme for ws type must fail
	badReq := httptest.NewRequest(http.MethodPost, "/api/engine-profiles", bytes.NewBufferString(`{"name":"Bad","engine_type":"katago_ws","endpoint_url":"http://127.0.0.1:8080"}`))
	badReq = badReq.WithContext(context.WithValue(badReq.Context(), UserIDKey, userID))
	badW := httptest.NewRecorder()
	h.Create(badW, badReq)
	if badW.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for wrong scheme, got %d", badW.Code)
	}

	// Hostname-empty URL like ws://:8080 must fail
	emptyHostReq := httptest.NewRequest(http.MethodPost, "/api/engine-profiles", bytes.NewBufferString(`{"name":"EmptyHost","engine_type":"katago_ws","endpoint_url":"ws://:8080"}`))
	emptyHostReq = emptyHostReq.WithContext(context.WithValue(emptyHostReq.Context(), UserIDKey, userID))
	emptyHostW := httptest.NewRecorder()
	h.Create(emptyHostW, emptyHostReq)
	if emptyHostW.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty hostname, got %d", emptyHostW.Code)
	}

	// List must include Cache-Control: no-store and return p2 first (default), p1 second (not default)
	listReq := httptest.NewRequest(http.MethodGet, "/api/engine-profiles", nil)
	listReq = listReq.WithContext(context.WithValue(listReq.Context(), UserIDKey, userID))
	listW := httptest.NewRecorder()
	h.List(listW, listReq)
	if listW.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected Cache-Control: no-store header, got %q", listW.Header().Get("Cache-Control"))
	}
	var list []model.UserEngineProfile
	_ = json.Unmarshal(listW.Body.Bytes(), &list)
	if len(list) != 2 || list[0].ID != p2.ID || !list[0].IsDefault || list[1].IsDefault {
		t.Fatalf("unexpected profile list ordering/defaults: %+v", list)
	}

	// Delete default profile -> p1 promoted back to default
	delReq := httptest.NewRequest(http.MethodDelete, "/api/engine-profiles/"+p2.ID, nil)
	delReq.SetPathValue("id", p2.ID)
	delReq = delReq.WithContext(context.WithValue(delReq.Context(), UserIDKey, userID))
	delW := httptest.NewRecorder()
	h.Delete(delW, delReq)
	if delW.Code != http.StatusOK {
		t.Fatalf("expected 200 on delete, got %d", delW.Code)
	}

	listReq2 := httptest.NewRequest(http.MethodGet, "/api/engine-profiles", nil)
	listReq2 = listReq2.WithContext(context.WithValue(listReq2.Context(), UserIDKey, userID))
	listW2 := httptest.NewRecorder()
	h.List(listW2, listReq2)
	var list2 []model.UserEngineProfile
	_ = json.Unmarshal(listW2.Body.Bytes(), &list2)
	if len(list2) != 1 || list2[0].ID != p1.ID || !list2[0].IsDefault {
		t.Fatalf("expected p1 auto-promoted to default, got %+v", list2)
	}
}

func TestAnalysisHandler_MergeAndDelete(t *testing.T) {
	db, userID, kifuID := setupEngineAnalysisTestDB(t)
	defer func() { _ = db.Close() }()

	kifuRepo := repository.NewKifuRepository(db)
	h := NewAnalysisHandler(kifuRepo)

	payload := `{"engine_label":"KataGo","items":[{"move_number":1,"winrate":55.0,"score_lead":1.2,"loss":0.0,"visits":150,"best_move":"Q16","turn_color":"B","candidates":[{"move":"Q16","winrate":55.0,"score_lead":1.2,"loss":0.0,"visits":150,"rank":1,"pv":["Q16","D16"]}]}]}`
	req := httptest.NewRequest(http.MethodPost, "/api/kifus/"+kifuID+"/analysis/merge", bytes.NewBufferString(payload))
	req.SetPathValue("id", kifuID)
	req = req.WithContext(context.WithValue(req.Context(), UserIDKey, userID))
	w := httptest.NewRecorder()
	h.Merge(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	saved, err := kifuRepo.FindByID(kifuID)
	if err != nil || saved == nil {
		t.Fatalf("reload kifu: %v", err)
	}
	if !bytes.Contains([]byte(saved.SgfData), []byte("memo")) || !bytes.Contains([]byte(saved.SgfData), []byte("勝率：黒 55.0%")) {
		t.Fatalf("unexpected merged SGF: %s", saved.SgfData)
	}

	delReq := httptest.NewRequest(http.MethodDelete, "/api/kifus/"+kifuID+"/analysis", nil)
	delReq.SetPathValue("id", kifuID)
	delReq = delReq.WithContext(context.WithValue(delReq.Context(), UserIDKey, userID))
	delW := httptest.NewRecorder()
	h.Delete(delW, delReq)
	if delW.Code != http.StatusOK {
		t.Fatalf("expected 200 on delete, got %d", delW.Code)
	}

	cleaned, err := kifuRepo.FindByID(kifuID)
	if err != nil || cleaned == nil {
		t.Fatalf("reload cleaned kifu: %v", err)
	}
	if !bytes.Contains([]byte(cleaned.SgfData), []byte("memo")) || bytes.Contains([]byte(cleaned.SgfData), []byte("---AI分析")) {
		t.Fatalf("unexpected cleaned SGF: %s", cleaned.SgfData)
	}
}

func TestEngineHandler_TokenKeepAndClearAndLimit(t *testing.T) {
	db, userID, _ := setupEngineAnalysisTestDB(t)
	defer func() { _ = db.Close() }()

	h := NewEngineHandler(repository.NewEngineProfileRepository(db))

	createBody := `{"name":"P1","engine_type":"katago_http","endpoint_url":"https://example.com/analyze","auth_token":"initial-secret"}`
	req := httptest.NewRequest(http.MethodPost, "/api/engine-profiles", bytes.NewBufferString(createBody))
	req = req.WithContext(context.WithValue(req.Context(), UserIDKey, userID))
	w := httptest.NewRecorder()
	h.Create(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("create failed: %d %s", w.Code, w.Body.String())
	}
	var created model.UserEngineProfile
	_ = json.Unmarshal(w.Body.Bytes(), &created)

	// Update with empty auth_token and clear_token=false -> keep existing token
	updKeep := `{"name":"P1-updated","engine_type":"katago_http","endpoint_url":"https://example.com/analyze","auth_token":"","clear_token":false}`
	uReq := httptest.NewRequest(http.MethodPut, "/api/engine-profiles/"+created.ID, bytes.NewBufferString(updKeep))
	uReq.SetPathValue("id", created.ID)
	uReq = uReq.WithContext(context.WithValue(uReq.Context(), UserIDKey, userID))
	uW := httptest.NewRecorder()
	h.Update(uW, uReq)
	if uW.Code != http.StatusOK {
		t.Fatalf("update keep failed: %d %s", uW.Code, uW.Body.String())
	}
	var afterKeep model.UserEngineProfile
	_ = json.Unmarshal(uW.Body.Bytes(), &afterKeep)
	if !afterKeep.HasAuthToken || afterKeep.AuthToken != "initial-secret" {
		t.Fatalf("expected token preserved, got %+v", afterKeep)
	}

	// Update with clear_token=true -> clear token
	updClear := `{"name":"P1-updated","engine_type":"katago_http","endpoint_url":"https://example.com/analyze","clear_token":true}`
	cReq := httptest.NewRequest(http.MethodPut, "/api/engine-profiles/"+created.ID, bytes.NewBufferString(updClear))
	cReq.SetPathValue("id", created.ID)
	cReq = cReq.WithContext(context.WithValue(cReq.Context(), UserIDKey, userID))
	cW := httptest.NewRecorder()
	h.Update(cW, cReq)
	if cW.Code != http.StatusOK {
		t.Fatalf("update clear failed: %d %s", cW.Code, cW.Body.String())
	}
	var afterClear model.UserEngineProfile
	_ = json.Unmarshal(cW.Body.Bytes(), &afterClear)
	if afterClear.HasAuthToken || afterClear.AuthToken != "" {
		t.Fatalf("expected token cleared, got %+v", afterClear)
	}

	// Fill up to limit (20 total; already have 1)
	for i := 2; i <= maxEngineProfilesPerUser; i++ {
		b := fmt.Sprintf(`{"name":"P%d","engine_type":"katago_http","endpoint_url":"https://example.com/%d"}`, i, i)
		r := httptest.NewRequest(http.MethodPost, "/api/engine-profiles", bytes.NewBufferString(b))
		r = r.WithContext(context.WithValue(r.Context(), UserIDKey, userID))
		rw := httptest.NewRecorder()
		h.Create(rw, r)
		if rw.Code != http.StatusCreated {
			t.Fatalf("expected 201 for profile %d, got %d: %s", i, rw.Code, rw.Body.String())
		}
	}

	// 21st profile must fail with 400
	overReq := httptest.NewRequest(http.MethodPost, "/api/engine-profiles", bytes.NewBufferString(`{"name":"P21","engine_type":"katago_http","endpoint_url":"https://example.com/21"}`))
	overReq = overReq.WithContext(context.WithValue(overReq.Context(), UserIDKey, userID))
	overW := httptest.NewRecorder()
	h.Create(overW, overReq)
	if overW.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when exceeding profile limit, got %d", overW.Code)
	}
}

func TestAnalysisHandler_ForbiddenAndValidationAndConcurrentMerge(t *testing.T) {
	db, userID, kifuID := setupEngineAnalysisTestDB(t)
	defer func() { _ = db.Close() }()

	kifuRepo := repository.NewKifuRepository(db)
	h := NewAnalysisHandler(kifuRepo)

	// Non-owner merge & delete must return 403
	otherReq := httptest.NewRequest(http.MethodPost, "/api/kifus/"+kifuID+"/analysis/merge", bytes.NewBufferString(`{"engine_label":"AI","items":[{"move_number":1,"winrate":50,"score_lead":0,"loss":0,"visits":10}]}`))
	otherReq.SetPathValue("id", kifuID)
	otherReq = otherReq.WithContext(context.WithValue(otherReq.Context(), UserIDKey, "other-user"))
	otherW := httptest.NewRecorder()
	h.Merge(otherW, otherReq)
	if otherW.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on non-owner merge, got %d", otherW.Code)
	}

	otherDel := httptest.NewRequest(http.MethodDelete, "/api/kifus/"+kifuID+"/analysis", nil)
	otherDel.SetPathValue("id", kifuID)
	otherDel = otherDel.WithContext(context.WithValue(otherDel.Context(), UserIDKey, "other-user"))
	otherDelW := httptest.NewRecorder()
	h.Delete(otherDelW, otherDel)
	if otherDelW.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on non-owner delete, got %d", otherDelW.Code)
	}

	// Out-of-range candidate winrate must return 400
	badCand := `{"engine_label":"AI","items":[{"move_number":1,"winrate":50,"score_lead":0,"loss":0,"visits":10,"candidates":[{"move":"Q16","winrate":150,"score_lead":0,"loss":0,"visits":10,"rank":1}]}]}`
	badReq := httptest.NewRequest(http.MethodPost, "/api/kifus/"+kifuID+"/analysis/merge", bytes.NewBufferString(badCand))
	badReq.SetPathValue("id", kifuID)
	badReq = badReq.WithContext(context.WithValue(badReq.Context(), UserIDKey, userID))
	badW := httptest.NewRecorder()
	h.Merge(badW, badReq)
	if badW.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid candidate winrate, got %d", badW.Code)
	}

	// Concurrent merges for move 1 and move 2 must both persist (no lost update)
	var wg sync.WaitGroup
	wg.Add(2)
	runMerge := func(moveNum int, wr float64) {
		defer wg.Done()
		body := fmt.Sprintf(`{"engine_label":"KataGo","items":[{"move_number":%d,"winrate":%.1f,"score_lead":0.5,"loss":0.0,"visits":100}]}`, moveNum, wr)
		req := httptest.NewRequest(http.MethodPost, "/api/kifus/"+kifuID+"/analysis/merge", bytes.NewBufferString(body))
		req.SetPathValue("id", kifuID)
		req = req.WithContext(context.WithValue(req.Context(), UserIDKey, userID))
		rw := httptest.NewRecorder()
		h.Merge(rw, req)
		if rw.Code != http.StatusOK {
			t.Errorf("concurrent merge move %d failed: %d %s", moveNum, rw.Code, rw.Body.String())
		}
	}
	go runMerge(1, 56.0)
	go runMerge(2, 44.0)
	wg.Wait()

	saved, err := kifuRepo.FindByID(kifuID)
	if err != nil || saved == nil {
		t.Fatalf("reload kifu after concurrent merge: %v", err)
	}
	if !bytes.Contains([]byte(saved.SgfData), []byte("勝率：黒 56.0%")) || !bytes.Contains([]byte(saved.SgfData), []byte("勝率：白 56.0%")) {
		t.Fatalf("lost update detected in concurrent merge SGF: %s", saved.SgfData)
	}
}
