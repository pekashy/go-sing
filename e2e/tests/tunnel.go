//go:build windows

package e2e

import (
	"encoding/binary"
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

const (
	tunnelWebIP = "203.0.113.80"
	// An unusual port, because some networks answer port 80 of any address themselves.
	tunnelWebPort = "18080"
	tunnelWeb     = tunnelWebIP + ":" + tunnelWebPort
	tunnelDNSIP   = "203.0.113.53"
	// Every name under tunnelDomain resolves to tunnelWebIP, but only for the DNS server behind the tunnel.
	tunnelDomain = "gosing.test"
)

// Tunnel plays everything on the far side of the VPN, at addresses reserved for documentation, so that a request can reach them only by travelling through sing-box.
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

// SingBoxConfig is shaped like the config real users get, a TUN device that takes over routing and DNS; only the way out differs, which is this Tunnel's SOCKS server.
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
