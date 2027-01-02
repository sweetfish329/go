package main

import (
	"log"
	"net/http"
	"os"
	"time"

	"github.com/sweetfish329/go/kifu/backend/internal/db"
	"github.com/sweetfish329/go/kifu/backend/internal/handler"
	"github.com/sweetfish329/go/kifu/backend/internal/repository"
)

func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	log.Println("Starting server...")

	// Validate admin credentials env vars at startup to avoid runtime DoS
	if os.Getenv("ADMIN_USERNAME") == "" || os.Getenv("ADMIN_PASSWORD") == "" {
		log.Fatalf("ADMIN_USERNAME and ADMIN_PASSWORD environment variables must be set")
	}

	if os.Getenv("JWT_SECRET") == "" {
		log.Fatalf("JWT_SECRET environment variable must be set")
	}

	if os.Getenv("ENCRYPTION_KEY") == "" {
		log.Fatalf("ENCRYPTION_KEY environment variable must be set")
	}

	if os.Getenv("ALLOWED_ORIGIN") == "" {
		log.Fatalf("ALLOWED_ORIGIN environment variable must be set (wildcard * is disabled for security)")
	}

	// Initialize database
	database, err := db.InitDB()
	if err != nil {
		log.Fatalf("Database initialization failed: %v", err)
	}
	defer func() { _ = database.Close() }()

	// Initialize repositories
	kifuRepo := repository.NewKifuRepository(database)
	reviewRepo := repository.NewReviewRepository(database)
	userRepo := repository.NewUserRepository(database)
	oauthRepo := repository.NewOAuthRepository(database)
	siteSettingRepo := repository.NewSiteSettingRepository(database)
	refreshTokenRepo := repository.NewRefreshTokenRepository(database)
	engineProfileRepo := repository.NewEngineProfileRepository(database)

	// Initialize handlers
	kifuHandler := handler.NewKifuHandler(kifuRepo, siteSettingRepo)
	reviewHandler := handler.NewReviewHandler(reviewRepo, kifuRepo)
	authHandler := handler.NewAuthHandler(userRepo, oauthRepo, siteSettingRepo, refreshTokenRepo)
	adminHandler := handler.NewAdminHandler(oauthRepo, siteSettingRepo)
	engineHandler := handler.NewEngineHandler(engineProfileRepo)
	analysisHandler := handler.NewAnalysisHandler(kifuRepo)

	// Routing setup
	mux := http.NewServeMux()
	kifuHandler.RegisterRoutes(mux)
	reviewHandler.RegisterRoutes(mux)
	authHandler.RegisterRoutes(mux)
	adminHandler.RegisterRoutes(mux)
	engineHandler.RegisterRoutes(mux)
	analysisHandler.RegisterRoutes(mux)

	// Serve static files and assets, but intercept GET "/" exactly to inject OGP tags
	fs := http.FileServer(http.Dir("./dist"))
	mux.HandleFunc("GET /sitemap.xml", kifuHandler.SitemapHandler)
	mux.HandleFunc("GET /{$}", kifuHandler.RootHandler)
	mux.HandleFunc("GET /u/{userId}", kifuHandler.RootHandler)
	mux.HandleFunc("GET /u/{userId}/{kifuId}", kifuHandler.RootHandler)
	mux.HandleFunc("GET /u/{userId}/{kifuId}/sgf", kifuHandler.GetPublicKifuSgf)
	mux.HandleFunc("GET /share/{token}/sgf", kifuHandler.GetSharedSgf)
	mux.Handle("/", fs)

	// Wrap Mux with CORS and CSRF middleware
	handlerWithCORS := enableCORS(mux)
	handlerWithCSRF := handler.CSRFMiddleware(handlerWithCORS)

	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           handlerWithCSRF,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	log.Printf("Server listening on port %s", port)
	if err := srv.ListenAndServe(); err != nil {
		log.Fatalf("Server failed to start: %v", err)
	}
}

// CORS Middleware
func enableCORS(next http.Handler) http.Handler {
	allowedOrigin := os.Getenv("ALLOWED_ORIGIN")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if allowedOrigin != "" {
			if origin == allowedOrigin {
				w.Header().Set("Access-Control-Allow-Origin", origin)
			}
		}
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-CSRF-Token")

		// Handle preflight requests
		if r.Method == "OPTIONS" {
			w.WriteHeader(http.StatusOK)
			return
		}

		next.ServeHTTP(w, r)
	})
}
