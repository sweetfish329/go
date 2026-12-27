package handler

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/sweetfish329/go/kifu/backend/internal/model"
	"github.com/sweetfish329/go/kifu/backend/internal/repository"
)

func TestPrepareKifuFromSgf(t *testing.T) {
	sgfData := `(;GM[1]FF[4]SZ[19]KM[6.5]PB[Honinbo Shusaku]PW[Honinbo Shuwa];B[qd];W[dc])`

	kifu, err := PrepareKifuFromSgf(sgfData, "Custom Title", "user-1", false)
	if err != nil {
		t.Fatalf("PrepareKifuFromSgf failed: %v", err)
	}

	if kifu.Title != "Custom Title" {
		t.Errorf("Expected title 'Custom Title', got %q", kifu.Title)
	}
	if kifu.BlackPlayer != "Honinbo Shusaku" {
		t.Errorf("Expected black player 'Honinbo Shusaku', got %q", kifu.BlackPlayer)
	}
	if kifu.WhitePlayer != "Honinbo Shuwa" {
		t.Errorf("Expected white player 'Honinbo Shuwa', got %q", kifu.WhitePlayer)
	}
	if kifu.UploadedBy == nil || *kifu.UploadedBy != "user-1" {
		t.Errorf("Expected uploaded_by 'user-1', got %v", kifu.UploadedBy)
	}
	if !kifu.IsPrivate {
		t.Error("Expected default is_private to be true")
	}
	if !kifu.HasOgp || len(kifu.OgpImage) == 0 {
		t.Error("Expected OgpImage to be auto-generated and HasOgp true")
	}
	// Verify OgpImage is valid PNG (starts with \x89PNG\r\n\x1a\n)
	if len(kifu.OgpImage) < 8 || !bytes.Equal(kifu.OgpImage[:8], []byte("\x89PNG\r\n\x1a\n")) {
		t.Error("Expected OgpImage to be in PNG format")
	}
	if len(kifu.ThumbnailImage) == 0 {
		t.Error("Expected ThumbnailImage to be auto-generated")
	}
	// Verify ThumbnailImage is valid WebP (starts with RIFF....WEBP)
	if len(kifu.ThumbnailImage) < 12 || !bytes.Equal(kifu.ThumbnailImage[:4], []byte("RIFF")) || !bytes.Equal(kifu.ThumbnailImage[8:12], []byte("WEBP")) {
		t.Error("Expected ThumbnailImage to be in WebP format")
	}
}

func TestPrepareKifuFromSgf_AutoTitle(t *testing.T) {
	sgfData := `(;GM[1]FF[4]SZ[19]KM[6.5]PB[Alpha]PW[Beta];B[qd];W[dc])`

	kifu, err := PrepareKifuFromSgf(sgfData, "", "user-1", true)
	if err != nil {
		t.Fatalf("PrepareKifuFromSgf failed: %v", err)
	}

	if kifu.Title != "Alpha vs Beta" {
		t.Errorf("Expected auto-generated title 'Alpha vs Beta', got %q", kifu.Title)
	}
	if kifu.UploadedBy != nil {
		t.Errorf("Expected uploaded_by nil for admin, got %v", kifu.UploadedBy)
	}
}

func TestBuildKifuOgpMeta(t *testing.T) {
	kifu := &model.Kifu{
		Title:       "Test Match",
		BlackPlayer: "Player A",
		WhitePlayer: "Player B",
		Result:      "B+R",
		IsPrivate:   false,
		UpdatedAt:   time.Unix(1700000000, 0),
	}

	meta := BuildKifuOgpMeta(kifu, "u-123", "k-456", "https", "example.com", "kifu_store")
	if !strings.Contains(meta, `og:title" content="Test Match | kifu_store"`) {
		t.Errorf("Expected og:title to contain 'Test Match | kifu_store', got: %s", meta)
	}
	if !strings.Contains(meta, `og:url" content="https://example.com/u/u-123/k-456"`) {
		t.Errorf("Expected og:url to contain public path, got: %s", meta)
	}
	if !strings.Contains(meta, `robots" content="index, follow"`) {
		t.Errorf("Expected robots index, follow for public kifu, got: %s", meta)
	}
}

func TestBuildSharedKifuOgpMeta(t *testing.T) {
	kifu := &model.Kifu{
		Title:       "Secret Match",
		BlackPlayer: "Player A",
		WhitePlayer: "Player B",
		Result:      "W+1.5",
		IsPrivate:   true,
		UpdatedAt:   time.Unix(1700000000, 0),
	}

	meta := BuildSharedKifuOgpMeta(kifu, "share-token-abc", "https", "example.com", "kifu_store")
	if !strings.Contains(meta, `robots" content="noindex, nofollow"`) {
		t.Errorf("Expected robots noindex, nofollow for shared kifu, got: %s", meta)
	}
	if !strings.Contains(meta, `share=share-token-abc`) {
		t.Errorf("Expected share token in URL, got: %s", meta)
	}
}

func TestBuildDefaultOgpMeta(t *testing.T) {
	meta := BuildDefaultOgpMeta("kifu_store", "https://example.com/", "https://example.com/ogp-default.png")
	if !strings.Contains(meta, `og:image" content="https://example.com/ogp-default.png"`) {
		t.Errorf("Expected og:image to contain default OGP image url, got: %s", meta)
	}
	if !strings.Contains(meta, `twitter:card" content="summary_large_image"`) {
		t.Errorf("Expected twitter:card to be summary_large_image, got: %s", meta)
	}
	if !strings.Contains(meta, `twitter:image" content="https://example.com/ogp-default.png"`) {
		t.Errorf("Expected twitter:image to contain default OGP image url, got: %s", meta)
	}
}

func TestBuildUserListOgpMeta(t *testing.T) {
	meta := BuildUserListOgpMeta("kifu_store", "https://example.com/u/user1", "https://example.com/ogp-default.png")
	if !strings.Contains(meta, `og:image" content="https://example.com/ogp-default.png"`) {
		t.Errorf("Expected og:image in user list OGP, got: %s", meta)
	}
	if !strings.Contains(meta, `twitter:card" content="summary_large_image"`) {
		t.Errorf("Expected twitter:card to be summary_large_image, got: %s", meta)
	}
	if !strings.Contains(meta, `link rel="canonical" href="https://example.com/u/user1"`) {
		t.Errorf("Expected canonical link in user list OGP, got: %s", meta)
	}
}

func TestBuildKifuOgpMeta_CanonicalAndPrivate(t *testing.T) {
	pub := &model.Kifu{Title: "Public", IsPrivate: false, UpdatedAt: time.Unix(1700000000, 0)}
	pubMeta := BuildKifuOgpMeta(pub, "u-1", "k-1", "https", "example.com", "kifu_store")
	if !strings.Contains(pubMeta, `link rel="canonical" href="https://example.com/u/u-1/k-1"`) {
		t.Errorf("Expected canonical link for public kifu, got: %s", pubMeta)
	}

	priv := &model.Kifu{Title: "Private", IsPrivate: true, UpdatedAt: time.Unix(1700000000, 0)}
	privMeta := BuildKifuOgpMeta(priv, "u-1", "k-2", "https", "example.com", "kifu_store")
	if strings.Contains(privMeta, `rel="canonical"`) {
		t.Errorf("Expected no canonical link for private kifu, got: %s", privMeta)
	}
	if !strings.Contains(privMeta, `robots" content="noindex, nofollow"`) {
		t.Errorf("Expected noindex, nofollow for private kifu, got: %s", privMeta)
	}
}

func TestBuildSitemapXML(t *testing.T) {
	entries := []repository.SitemapEntry{
		{ID: "k-1", UploadedBy: "u-1", UpdatedAt: "2026-12-20"},
		{ID: "k-2", UploadedBy: "u-1", UpdatedAt: "2026-12-21"},
		{ID: "", UploadedBy: "u-empty", UpdatedAt: "2026-12-21"},
	}

	xmlBytes, err := BuildSitemapXML("https", "kifu.sweetfish.me", entries)
	if err != nil {
		t.Fatalf("BuildSitemapXML failed: %v", err)
	}
	xmlStr := string(xmlBytes)

	if !strings.Contains(xmlStr, "<loc>https://kifu.sweetfish.me/</loc>") {
		t.Errorf("Expected homepage URL in sitemap, got: %s", xmlStr)
	}
	if strings.Count(xmlStr, "<loc>https://kifu.sweetfish.me/u/u-1</loc>") != 1 {
		t.Errorf("Expected deduplicated user URL in sitemap, got: %s", xmlStr)
	}
	if !strings.Contains(xmlStr, "<loc>https://kifu.sweetfish.me/u/u-1/k-1</loc>") ||
		!strings.Contains(xmlStr, "<loc>https://kifu.sweetfish.me/u/u-1/k-2</loc>") {
		t.Errorf("Expected public kifu URLs in sitemap, got: %s", xmlStr)
	}
	if strings.Contains(xmlStr, "u-empty") {
		t.Errorf("Expected invalid entry without kifu ID to be excluded, got: %s", xmlStr)
	}
}
