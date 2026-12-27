//go:build windows

package e2e

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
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

// Hits is how many requests have arrived for a path.
func (s *ContentServer) Hits(path string) int {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return len(s.hits[path])
}

// HitsSince counts the requests for a path that arrived after a moment.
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

const (
	tunnelWebIP = "203.0.113.80"
	// An unusual port, because some networks answer port 80 of any address themselves.
	tunnelWebPort = "18080"
	tunnelWeb     = tunnelWebIP + ":" + tunnelWebPort
	tunnelDNSIP   = "203.0.113.53"
	// Every name under tunnelDomain resolves to tunnelWebIP, but only for the DNS server behind the tunnel.
	tunnelDomain = "gosing.test"
)

// Tunnel plays everything on the far side of the VPN: a SOCKS5 server for sing-box
// to connect out to, and behind it a web site and a DNS server that exist nowhere
// else. Their addresses are in a range reserved for documentation, so a request
// can reach them only by travelling through sing-box.
type Tunnel struct {
	SocksPort int
	// Greeting is what the web site answers with; it differs for every Tunnel.
	Greeting string

	listeners []net.Listener
	backends  map[string]string
	mutex     sync.Mutex
	connects  []string
	queries   []string
}

func newTunnel() (*Tunnel, error) {
	tunnel := &Tunnel{Greeting: "through-the-tunnel-" + randomToken(), backends: map[string]string{}}

	listen := func() (net.Listener, error) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err == nil {
			tunnel.listeners = append(tunnel.listeners, listener)
		}
		return listener, err
	}

	web, err := listen()
	if err != nil {
		return nil, err
	}
	go http.Serve(web, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s host=%s", tunnel.Greeting, r.Host)
	}))

	dns, err := listen()
	if err != nil {
		tunnel.Close()
		return nil, err
	}
	go acceptLoop(dns, tunnel.serveDNS)

	socks, err := listen()
	if err != nil {
		tunnel.Close()
		return nil, err
	}
	go acceptLoop(socks, tunnel.serveSocks)

	tunnel.SocksPort = socks.Addr().(*net.TCPAddr).Port
	tunnel.backends[tunnelWeb] = web.Addr().String()
	tunnel.backends[tunnelDNSIP+":53"] = dns.Addr().String()
	return tunnel, nil
}

func acceptLoop(listener net.Listener, serve func(net.Conn)) {
	for {
		connection, err := listener.Accept()
		if err != nil {
			return
		}
		go serve(connection)
	}
}

func (t *Tunnel) Close() {
	for _, listener := range t.listeners {
		listener.Close()
	}
}

// Connects lists the destinations sing-box has asked the SOCKS server for.
func (t *Tunnel) Connects() []string {
	t.mutex.Lock()
	defer t.mutex.Unlock()
	return append([]string(nil), t.connects...)
}

func (t *Tunnel) ConnectCount(target string) int {
	count := 0
	for _, connect := range t.Connects() {
		if connect == target {
			count++
		}
	}
	return count
}

// Queries lists the names the DNS server behind the tunnel was asked for.
func (t *Tunnel) Queries() []string {
	t.mutex.Lock()
	defer t.mutex.Unlock()
	return append([]string(nil), t.queries...)
}

func (t *Tunnel) serveSocks(connection net.Conn) {
	defer connection.Close()
	connection.SetDeadline(time.Now().Add(20 * time.Second))

	read := func(n int) []byte {
		buffer := make([]byte, n)
		if _, err := io.ReadFull(connection, buffer); err != nil {
			return nil
		}
		return buffer
	}

	greeting := read(2)
	if greeting == nil || greeting[0] != 5 || read(int(greeting[1])) == nil {
		return
	}
	connection.Write([]byte{5, 0})

	request := read(4)
	if request == nil {
		return
	}
	var host string
	switch request[3] {
	case 1:
		address := read(4)
		if address == nil {
			return
		}
		host = net.IP(address).String()
	case 3:
		length := read(1)
		if length == nil {
			return
		}
		name := read(int(length[0]))
		if name == nil {
			return
		}
		host = string(name)
	case 4:
		address := read(16)
		if address == nil {
			return
		}
		host = net.IP(address).String()
	default:
		return
	}
	port := read(2)
	if port == nil {
		return
	}
	target := net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(port))))

	reply := func(code byte) {
		connection.Write([]byte{5, code, 0, 1, 0, 0, 0, 0, 0, 0})
	}
	const (
		succeeded           = 0
		hostUnreachable     = 4
		connectionRefused   = 5
		commandNotSupported = 7
	)
	if request[1] != 1 {
		reply(commandNotSupported)
		return
	}

	t.mutex.Lock()
	t.connects = append(t.connects, target)
	backend, known := t.backends[target]
	if !known && strings.HasSuffix(host, "."+tunnelDomain) && strings.HasSuffix(target, ":"+tunnelWebPort) {
		backend, known = t.backends[tunnelWeb]
	}
	t.mutex.Unlock()
	if !known {
		reply(hostUnreachable)
		return
	}

	upstream, err := net.Dial("tcp", backend)
	if err != nil {
		reply(connectionRefused)
		return
	}
	defer upstream.Close()
	reply(succeeded)
	connection.SetDeadline(time.Time{})

	go func() {
		io.Copy(upstream, connection)
		upstream.(*net.TCPConn).CloseWrite()
	}()
	io.Copy(connection, upstream)
}

// serveDNS speaks DNS over TCP: each message is preceded by its length.
func (t *Tunnel) serveDNS(connection net.Conn) {
	defer connection.Close()
	for {
		connection.SetDeadline(time.Now().Add(30 * time.Second))
		var length [2]byte
		if _, err := io.ReadFull(connection, length[:]); err != nil {
			return
		}
		query := make([]byte, binary.BigEndian.Uint16(length[:]))
		if _, err := io.ReadFull(connection, query); err != nil {
			return
		}
		answer, err := t.answerDNS(query)
		if err != nil {
			return
		}
		binary.BigEndian.PutUint16(length[:], uint16(len(answer)))
		if _, err := connection.Write(append(length[:], answer...)); err != nil {
			return
		}
	}
}

func (t *Tunnel) answerDNS(query []byte) ([]byte, error) {
	var parser dnsmessage.Parser
	header, err := parser.Start(query)
	if err != nil {
		return nil, err
	}
	questions, err := parser.AllQuestions()
	if err != nil {
		return nil, err
	}

	answer := dnsmessage.Message{
		Header: dnsmessage.Header{
			ID:                 header.ID,
			Response:           true,
			RecursionDesired:   header.RecursionDesired,
			RecursionAvailable: true,
		},
		Questions: questions,
	}
	for _, question := range questions {
		name := strings.ToLower(question.Name.String())
		t.mutex.Lock()
		t.queries = append(t.queries, strings.TrimSuffix(name, "."))
		t.mutex.Unlock()

		if !strings.HasSuffix(name, "."+tunnelDomain+".") {
			answer.Header.RCode = dnsmessage.RCodeNameError
			continue
		}
		if question.Type == dnsmessage.TypeA {
			answer.Answers = append(answer.Answers, dnsmessage.Resource{
				Header: dnsmessage.ResourceHeader{
					Name:  question.Name,
					Type:  dnsmessage.TypeA,
					Class: dnsmessage.ClassINET,
					TTL:   30,
				},
				Body: &dnsmessage.AResource{A: [4]byte{203, 0, 113, 80}},
			})
		}
	}
	return answer.Pack()
}

// SingBoxConfig is a sing-box configuration shaped like the one real users get: a
// TUN device that takes over the routing table and the DNS, and one way out. Only
// the way out differs: it is this Tunnel's SOCKS server and not a real VPN server.
func (t *Tunnel) SingBoxConfig() string {
	config := map[string]any{
		"log": map[string]any{"level": "info", "timestamp": true},
		"dns": map[string]any{
			"servers": []any{
				map[string]any{"type": "tcp", "tag": "proxy-dns", "server": tunnelDNSIP, "detour": "proxy-out"},
				map[string]any{"type": "local", "tag": "local"},
			},
			"final":    "proxy-dns",
			"strategy": "prefer_ipv4",
		},
		"inbounds": []any{
			map[string]any{
				"type":           "tun",
				"tag":            "tun-in",
				"interface_name": tunInterface,
				"address":        []string{"172.19.0.1/30", "fdfe:dcba:9876::1/126"},
				"mtu":            1330,
				"stack":          "gvisor",
				"auto_route":     true,
				"strict_route":   true,
			},
		},
		"outbounds": []any{
			map[string]any{"type": "socks", "tag": "proxy-out", "server": "127.0.0.1", "server_port": t.SocksPort, "version": "5"},
			map[string]any{"type": "direct", "tag": "direct-out"},
		},
		"route": map[string]any{
			"rules": []any{
				map[string]any{"action": "sniff"},
				map[string]any{"protocol": "dns", "action": "hijack-dns"},
				map[string]any{"ip_is_private": true, "outbound": "direct-out"},
			},
			"final":                   "proxy-out",
			"auto_detect_interface":   true,
			"default_domain_resolver": "local",
		},
	}
	body, _ := json.MarshalIndent(config, "", "  ")
	return string(body)
}

const tunInterface = "gosing1"
