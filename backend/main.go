package main

import (
	"database/sql"
	"log"
	"math/rand"
	"net/http"
	"os"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	_ "github.com/lib/pq"
)

// ─────────────────────────────────────────────
// Model
// ─────────────────────────────────────────────

type URL struct {
	ID          int       `json:"id"`
	OriginalURL string    `json:"original_url"`
	ShortCode   string    `json:"short_code"`
	Clicks      int       `json:"clicks"`
	CreatedAt   time.Time `json:"created_at"`
}

type ShortenRequest struct {
	URL string `json:"url" binding:"required"`
}

type ShortenResponse struct {
	ShortCode   string `json:"short_code"`
	ShortURL    string `json:"short_url"`
	OriginalURL string `json:"original_url"`
}

// ─────────────────────────────────────────────
// Database
// ─────────────────────────────────────────────

var db *sql.DB

func initDB() {
	var err error
	connStr := os.Getenv("DATABASE_URL")
	if connStr == "" {
		log.Fatal("DATABASE_URL environment variable is required")
	}

	db, err = sql.Open("postgres", connStr)
	if err != nil {
		log.Fatal("Failed to open database:", err)
	}

	if err = db.Ping(); err != nil {
		log.Fatal("Failed to connect to database:", err)
	}

	// Create table if not exists
	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS urls (
			id         SERIAL PRIMARY KEY,
			original_url TEXT NOT NULL,
			short_code VARCHAR(10) UNIQUE NOT NULL,
			clicks     INT DEFAULT 0,
			created_at TIMESTAMP DEFAULT NOW()
		)
	`)
	if err != nil {
		log.Fatal("Failed to create table:", err)
	}

	log.Println("✅ Database connected and ready")
}

// ─────────────────────────────────────────────
// Helpers
// ─────────────────────────────────────────────

const charset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

func generateCode(length int) string {
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	code := make([]byte, length)
	for i := range code {
		code[i] = charset[rng.Intn(len(charset))]
	}
	return string(code)
}

func isValidURL(u string) bool {
	return len(u) > 0 && (len(u) > 7 && (u[:7] == "http://" || u[:8] == "https://"))
}

// ─────────────────────────────────────────────
// Handlers
// ─────────────────────────────────────────────

// POST /api/shorten
func handleShorten(c *gin.Context) {
	var req ShortenRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "URL is required"})
		return
	}

	if !isValidURL(req.URL) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid URL. Must start with http:// or https://"})
		return
	}

	// Check if URL already exists
	var existingCode string
	err := db.QueryRow("SELECT short_code FROM urls WHERE original_url = $1", req.URL).Scan(&existingCode)
	if err == nil {
		baseURL := os.Getenv("BASE_URL")
		c.JSON(http.StatusOK, ShortenResponse{
			ShortCode:   existingCode,
			ShortURL:    baseURL + "/" + existingCode,
			OriginalURL: req.URL,
		})
		return
	}

	// Generate unique short code
	var code string
	for {
		code = generateCode(6)
		var count int
		db.QueryRow("SELECT COUNT(*) FROM urls WHERE short_code = $1", code).Scan(&count)
		if count == 0 {
			break
		}
	}

	// Save to database
	_, err = db.Exec(
		"INSERT INTO urls (original_url, short_code) VALUES ($1, $2)",
		req.URL, code,
	)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to save URL"})
		return
	}

	baseURL := os.Getenv("BASE_URL")
	c.JSON(http.StatusCreated, ShortenResponse{
		ShortCode:   code,
		ShortURL:    baseURL + "/" + code,
		OriginalURL: req.URL,
	})
}

// GET /:code — redirect
func handleRedirect(c *gin.Context) {
	code := c.Param("code")

	var originalURL string
	err := db.QueryRow("SELECT original_url FROM urls WHERE short_code = $1", code).Scan(&originalURL)
	if err == sql.ErrNoRows {
		c.JSON(http.StatusNotFound, gin.H{"error": "Short URL not found"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Database error"})
		return
	}

	// Increment click counter (async, don't block redirect)
	go func() {
		db.Exec("UPDATE urls SET clicks = clicks + 1 WHERE short_code = $1", code)
	}()

	c.Redirect(http.StatusMovedPermanently, originalURL)
}

// GET /api/stats/:code
func handleStats(c *gin.Context) {
	code := c.Param("code")

	var u URL
	err := db.QueryRow(
		"SELECT id, original_url, short_code, clicks, created_at FROM urls WHERE short_code = $1",
		code,
	).Scan(&u.ID, &u.OriginalURL, &u.ShortCode, &u.Clicks, &u.CreatedAt)

	if err == sql.ErrNoRows {
		c.JSON(http.StatusNotFound, gin.H{"error": "Short URL not found"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Database error"})
		return
	}

	baseURL := os.Getenv("BASE_URL")
	c.JSON(http.StatusOK, gin.H{
		"short_code":   u.ShortCode,
		"short_url":    baseURL + "/" + u.ShortCode,
		"original_url": u.OriginalURL,
		"clicks":       u.Clicks,
		"created_at":   u.CreatedAt,
	})
}

// GET /api/health
func handleHealth(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"status": "ok", "message": "URL Shortener is running 🚀"})
}

// ─────────────────────────────────────────────
// Main
// ─────────────────────────────────────────────

func main() {
	initDB()

	r := gin.Default()

	// CORS — allow frontend from Vercel
	r.Use(cors.New(cors.Config{
		AllowOrigins:     []string{"*"},
		AllowMethods:     []string{"GET", "POST", "OPTIONS"},
		AllowHeaders:     []string{"Origin", "Content-Type"},
		ExposeHeaders:    []string{"Content-Length"},
		AllowCredentials: false,
		MaxAge:           12 * time.Hour,
	}))

	// Routes
	r.GET("/health", handleHealth)
	r.POST("/api/shorten", handleShorten)
	r.GET("/api/stats/:code", handleStats)
	r.GET("/:code", handleRedirect)

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	log.Printf("🚀 Server running on port %s\n", port)
	r.Run(":" + port)
}
