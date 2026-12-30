//go:build windows

package e2e

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"
)

func randomToken() string {
	raw := make([]byte, 8)
	rand.Read(raw)
	return hex.EncodeToString(raw)
}

// Delivery mirrors the delivery config that go-sing downloads.
type Delivery struct {
	DefaultSubscriptionURL string `json:"default_subscription_url"`
	SingBoxLicenseFile     string `json:"sing_box_license_file"`
	SingBoxZipURL          string `json:"sing_box_zip_url"`
	SingBoxZipSHA256       string `json:"sing_box_zip_sha256"`
	SingBoxVersion         string `json:"sing_box_version"`
	InArchiveExecPath      string `json:"in_archive_exec_path"`
}

// ContentServer plays the web servers go-sing talks to: the one with the delivery
// config, the one with the sing-box release, and the subscription page.
type ContentServer struct {
	URL string
	// Latency delays every answer, as distance does for a real server.
	Latency time.Duration

	listener net.Listener
	mutex    sync.Mutex
	routes   map[string]http.HandlerFunc
	hits     map[string][]time.Time
}

func newContentServer() (*ContentServer, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	server := &ContentServer{
		URL:      "http://" + listener.Addr().String(),
		Latency:  defaultLatency,
		listener: listener,
		routes:   map[string]http.HandlerFunc{},
		hits:     map[string][]time.Time{},
	}
	go http.Serve(listener, http.HandlerFunc(server.serve))
	return server, nil
}

func (s *ContentServer) serve(w http.ResponseWriter, r *http.Request) {
	s.mutex.Lock()
	s.hits[r.URL.Path] = append(s.hits[r.URL.Path], time.Now())
	handler := s.routes[r.URL.Path]
	latency := s.Latency
	s.mutex.Unlock()

	time.Sleep(latency)
	if handler == nil {
		http.NotFound(w, r)
		return
	}
	handler(w, r)
}

// defaultLatency is roughly what a request to a server in another country costs.
const defaultLatency = 300 * time.Millisecond

func (s *ContentServer) Close() { s.listener.Close() }

func (s *ContentServer) SetLatency(latency time.Duration) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.Latency = latency
}

func (s *ContentServer) Handle(path string, handler http.HandlerFunc) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.routes[path] = handler
}

func (s *ContentServer) Hits(path string) int {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return len(s.hits[path])
}

func (s *ContentServer) HitsSince(path string, since time.Time) int {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	count := 0
	for _, at := range s.hits[path] {
		if at.After(since) {
			count++
		}
	}
	return count
}

func (s *ContentServer) ServeJSON(path string, value any) {
	body, _ := json.MarshalIndent(value, "", "  ")
	s.Handle(path, serveBytes(body, "application/json"))
}

func serveBytes(body []byte, contentType string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.Write(body)
	}
}

func serveStatus(code int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, http.StatusText(code), code)
	}
}

// serveHang accepts the request and then says nothing, like a server behind a
// firewall that silently drops packets, until released.
func serveHang(release <-chan struct{}) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}
}

// serveCutOff promises the whole body and breaks the connection part-way through.
func serveCutOff(body []byte, sent int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		connection, buffer, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer connection.Close()
		fmt.Fprintf(buffer, "HTTP/1.1 200 OK\r\nContent-Type: application/zip\r\nContent-Length: %d\r\n\r\n", len(body))
		buffer.Write(body[:sent])
		buffer.Flush()
	}
}

func makeZip(pathInArchive string, content []byte) []byte {
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	file, _ := writer.Create(pathInArchive)
	file.Write(content)
	writer.Close()
	return buffer.Bytes()
}
