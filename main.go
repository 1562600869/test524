package main

import (
	"crypto/rand"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

var db *sql.DB

type Lottery struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Options   []string  `json:"options"`
	CreatedAt time.Time `json:"created_at"`
}

type CreateRequest struct {
	Title   string   `json:"title"`
	Options []string `json:"options"`
}

type CreateResponse struct {
	ID  string `json:"id"`
	URL string `json:"url"`
}

type DrawRequest struct {
	N int `json:"n"`
}

type DrawResponse struct {
	SelectedIndices []int    `json:"selected_indices"`
	SelectedOptions []string `json:"selected_options"`
}

func generateID() string {
	b := make([]byte, 6)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func randUint64() (uint64, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint64(b[:]), nil
}

func randIntn(n int) (int, error) {
	if n <= 0 {
		return 0, fmt.Errorf("n must be positive")
	}
	max := uint64((1 << 63) - 1 - (1<<63)%uint64(n))
	for {
		v, err := randUint64()
		if err != nil {
			return 0, err
		}
		v &= (1 << 63) - 1
		if v <= max {
			return int(v % uint64(n)), nil
		}
	}
}

func shuffleIndices(n int) ([]int, error) {
	indices := make([]int, n)
	for i := range indices {
		indices[i] = i
	}
	for i := n - 1; i > 0; i-- {
		j, err := randIntn(i + 1)
		if err != nil {
			return nil, err
		}
		indices[i], indices[j] = indices[j], indices[i]
	}
	return indices, nil
}

func initDB() {
	var err error
	db, err = sql.Open("sqlite3", "./lottery.db")
	if err != nil {
		log.Fatal(err)
	}

	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS lotteries (
			id TEXT PRIMARY KEY,
			title TEXT NOT NULL,
			options TEXT NOT NULL,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)
	`)
	if err != nil {
		log.Fatal(err)
	}
}

func createLottery(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req CreateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	if req.Title == "" {
		http.Error(w, "Title is required", http.StatusBadRequest)
		return
	}
	if len(req.Options) < 2 {
		http.Error(w, "At least 2 options are required", http.StatusBadRequest)
		return
	}
	for _, opt := range req.Options {
		if strings.TrimSpace(opt) == "" {
			http.Error(w, "Options cannot be empty", http.StatusBadRequest)
			return
		}
	}

	optionsJSON, err := json.Marshal(req.Options)
	if err != nil {
		http.Error(w, "Failed to marshal options", http.StatusInternalServerError)
		return
	}

	id := generateID()
	_, err = db.Exec("INSERT INTO lotteries (id, title, options) VALUES (?, ?, ?)",
		id, req.Title, string(optionsJSON))
	if err != nil {
		http.Error(w, "Failed to create lottery", http.StatusInternalServerError)
		return
	}

	resp := CreateResponse{
		ID:  id,
		URL: fmt.Sprintf("/lottery/%s", id),
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

func getLottery(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	path := strings.TrimPrefix(r.URL.Path, "/api/lottery/")
	id := strings.Trim(path, "/")
	if id == "" {
		http.Error(w, "Lottery ID is required", http.StatusBadRequest)
		return
	}

	var title, optionsStr string
	var createdAt time.Time
	err := db.QueryRow("SELECT title, options, created_at FROM lotteries WHERE id = ?", id).
		Scan(&title, &optionsStr, &createdAt)
	if err == sql.ErrNoRows {
		http.Error(w, "Lottery not found", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, "Failed to query lottery", http.StatusInternalServerError)
		return
	}

	var options []string
	if err := json.Unmarshal([]byte(optionsStr), &options); err != nil {
		http.Error(w, "Failed to parse options", http.StatusInternalServerError)
		return
	}

	lottery := Lottery{
		ID:        id,
		Title:     title,
		Options:   options,
		CreatedAt: createdAt,
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(lottery)
}

func drawLottery(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	path := strings.TrimPrefix(r.URL.Path, "/api/draw/")
	id := strings.Trim(path, "/")
	if id == "" {
		http.Error(w, "Lottery ID is required", http.StatusBadRequest)
		return
	}

	var req DrawRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	var optionsStr string
	err := db.QueryRow("SELECT options FROM lotteries WHERE id = ?", id).Scan(&optionsStr)
	if err == sql.ErrNoRows {
		http.Error(w, "Lottery not found", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, "Failed to query lottery", http.StatusInternalServerError)
		return
	}

	var options []string
	if err := json.Unmarshal([]byte(optionsStr), &options); err != nil {
		http.Error(w, "Failed to parse options", http.StatusInternalServerError)
		return
	}

	n := req.N
	if n <= 0 || n > len(options) {
		http.Error(w, "抽取数量超过选项总数", http.StatusBadRequest)
		return
	}

	indices, err := shuffleIndices(len(options))
	if err != nil {
		http.Error(w, "Failed to shuffle", http.StatusInternalServerError)
		return
	}

	selectedIndices := indices[:n]
	selectedOptions := make([]string, n)
	for i, idx := range selectedIndices {
		selectedOptions[i] = options[idx]
	}

	resp := DrawResponse{
		SelectedIndices: selectedIndices,
		SelectedOptions: selectedOptions,
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

func router(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path

	if path == "/" {
		http.ServeFile(w, r, "./static/index.html")
		return
	}

	if strings.HasPrefix(path, "/api/create") {
		createLottery(w, r)
		return
	}

	if strings.HasPrefix(path, "/api/lottery/") {
		getLottery(w, r)
		return
	}

	if strings.HasPrefix(path, "/api/draw/") {
		drawLottery(w, r)
		return
	}

	if strings.HasPrefix(path, "/lottery/") {
		http.ServeFile(w, r, "./static/lottery.html")
		return
	}

	if strings.HasPrefix(path, "/static/") {
		http.StripPrefix("/static/", http.FileServer(http.Dir("./static"))).ServeHTTP(w, r)
		return
	}

	http.NotFound(w, r)
}

func main() {
	initDB()
	defer db.Close()

	os.MkdirAll("./static", 0755)

	port := ":8080"
	fmt.Printf("Server starting on http://localhost%s\n", port)
	log.Fatal(http.ListenAndServe(port, http.HandlerFunc(router)))
}
