package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/wabarc/go-catbox"
)

const (
	ListenAddr    = ":80"
	MaxUploadSize = 1024 * 1024 * 1024 // 1 GB
)

type Response struct {
	Success  bool   `json:"success"`
	URL      string `json:"url,omitempty"`
	Filename string `json:"filename,omitempty"`
	Size     int64  `json:"size,omitempty"`
	Error    string `json:"error,omitempty"`
}

func main() {
	mux := http.NewServeMux()

	mux.HandleFunc("/health", healthHandler)
	mux.HandleFunc("/upload", uploadHandler)
	mux.HandleFunc("/upload/raw", rawUploadHandler)
	mux.HandleFunc("/fetch", fetchHandler)

	fmt.Println("Listening on http://localhost" + ListenAddr)

	server := &http.Server{
		Addr:    ListenAddr,
		Handler: cors(mux),
	}

	if err := server.ListenAndServe(); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
}

func healthHandler(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"status": "ok",
	})
}

func uploadHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		errorJSON(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, MaxUploadSize)

	if err := r.ParseMultipartForm(MaxUploadSize); err != nil {
		errorJSON(w, http.StatusBadRequest, err.Error())
		return
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		errorJSON(w, http.StatusBadRequest, "missing form field 'file'")
		return
	}
	defer file.Close()

	tmp, err := os.CreateTemp("", "catbox-*"+filepath.Ext(header.Filename))
	if err != nil {
		errorJSON(w, http.StatusInternalServerError, err.Error())
		return
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	size, err := io.Copy(tmp, file)
	tmp.Close()

	if err != nil {
		errorJSON(w, http.StatusInternalServerError, err.Error())
		return
	}

	url, err := catbox.New(nil).Upload(tmpPath)
	if err != nil {
		errorJSON(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, Response{
		Success:  true,
		URL:      url,
		Filename: header.Filename,
		Size:     size,
	})
}

func rawUploadHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		errorJSON(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, MaxUploadSize)

	filename := r.URL.Query().Get("filename")
	if filename == "" {
		filename = "upload.bin"
	}

	tmp, err := os.CreateTemp("", "catbox-*"+filepath.Ext(filename))
	if err != nil {
		errorJSON(w, http.StatusInternalServerError, err.Error())
		return
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	size, err := io.Copy(tmp, r.Body)
	tmp.Close()

	if err != nil {
		errorJSON(w, http.StatusInternalServerError, err.Error())
		return
	}

	url, err := catbox.New(nil).Upload(tmpPath)
	if err != nil {
		errorJSON(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, Response{
		Success:  true,
		URL:      url,
		Filename: filename,
		Size:     size,
	})
}

func fetchHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		errorJSON(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	rawURL := r.URL.Query().Get("url")
	if rawURL == "" {
		errorJSON(w, http.StatusBadRequest, "missing query parameter 'url'")
		return
	}

	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || !allowedFetchHost(parsed.Hostname()) {
		errorJSON(w, http.StatusBadRequest, "unsupported fetch url")
		return
	}

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, parsed.String(), nil)
	if err != nil {
		errorJSON(w, http.StatusBadRequest, err.Error())
		return
	}
	req.Header.Set("Accept", "*/*")
	req.Header.Set("User-Agent", "catmoe-proxy/1.0")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		errorJSON(w, http.StatusBadGateway, err.Error())
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errorJSON(w, http.StatusBadGateway, fmt.Sprintf("download failed with HTTP %d", resp.StatusCode))
		return
	}

	if resp.ContentLength > MaxUploadSize {
		errorJSON(w, http.StatusRequestEntityTooLarge, "file is too large")
		return
	}

	contentType := resp.Header.Get("Content-Type")
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	w.Header().Set("Content-Type", contentType)
	if resp.ContentLength >= 0 {
		w.Header().Set("Content-Length", fmt.Sprintf("%d", resp.ContentLength))
	}
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")

	if r.Method == http.MethodHead {
		return
	}

	_, _ = io.Copy(w, io.LimitReader(resp.Body, MaxUploadSize))
}

func allowedFetchHost(host string) bool {
	switch strings.ToLower(host) {
	case "files.catbox.moe", "litter.catbox.moe":
		return true
	default:
		return false
	}
}

func cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "POST, GET, HEAD, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "*")
		w.Header().Set("Access-Control-Expose-Headers", "Content-Length, Content-Type")

		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func errorJSON(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, Response{
		Success: false,
		Error:   msg,
	})
}
