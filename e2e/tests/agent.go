//go:build windows

package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// The tests run without administrator rights, as a user's programs do; whatever needs those rights goes to a second, elevated copy of the test program, the agent.
// A test that needs a second user of the machine has a third copy run as that user.
type Sys interface {
	Spawn(request SpawnRequest) (uint32, error)
	Wait(pid uint32, timeout time.Duration) (WaitResult, error)
	// Adopt lets Wait follow a process that another program started.
	Adopt(pid uint32) error
	Kill(pid uint32) error
	Processes() ([]Process, error)
	Windows() ([]Window, error)
	// ChildWindows lists the controls in a window: its buttons, its texts.
	ChildWindows(handle uintptr) ([]Window, error)
	PressButton(handle uintptr) error
	CloseWindow(handle uintptr) error
	MinimizeWindow(handle uintptr) error
	WindowResponds(handle uintptr, timeout time.Duration) (bool, error)
	ClientOrigin(handle uintptr) (Point, error)
	Click(handle uintptr, x, y int32) error
	SetConsentPrompt(prompt bool) error
	Run(exe string, args ...string) (string, error)
}

type localSys struct {
	table processTable
}

func (s *localSys) Spawn(request SpawnRequest) (uint32, error) { return s.table.spawn(request) }
func (s *localSys) Wait(pid uint32, timeout time.Duration) (WaitResult, error) {
	return s.table.wait(pid, timeout)
}
func (s *localSys) Adopt(pid uint32) error           { return s.table.adopt(pid) }
func (s *localSys) Kill(pid uint32) error            { return killProcess(pid) }
func (s *localSys) Processes() ([]Process, error)    { return listProcesses() }
func (s *localSys) Windows() ([]Window, error)       { return listWindows(), nil }
func (s *localSys) PressButton(handle uintptr) error { return pressButton(handle) }
func (s *localSys) ChildWindows(handle uintptr) ([]Window, error) {
	return childWindows(handle), nil
}
func (s *localSys) CloseWindow(handle uintptr) error       { return closeWindow(handle) }
func (s *localSys) MinimizeWindow(handle uintptr) error    { return minimizeWindow(handle) }
func (s *localSys) SetConsentPrompt(prompt bool) error     { return setConsentPrompt(prompt) }
func (s *localSys) Click(handle uintptr, x, y int32) error { return clickAt(handle, x, y) }
func (s *localSys) ClientOrigin(handle uintptr) (Point, error) {
	return clientOrigin(handle)
}
func (s *localSys) WindowResponds(handle uintptr, timeout time.Duration) (bool, error) {
	return windowResponds(handle, timeout), nil
}
func (s *localSys) Run(exe string, args ...string) (string, error) {
	return runTool(exe, args...)
}

const agentTokenHeader = "X-Agent-Token"

type (
	pidRequest  struct{ PID uint32 }
	waitRequest struct {
		PID     uint32
		Timeout time.Duration
	}
	handleRequest struct {
		Handle  uintptr
		Timeout time.Duration
	}
	clickRequest struct {
		Handle uintptr
		X, Y   int32
	}
	consentRequest struct{ Prompt bool }
	runRequest     struct {
		Exe  string
		Args []string
	}
	runResponse struct {
		Output string
		Error  string
	}
	empty struct{}
)

func serveCall[Request, Response any](mux *http.ServeMux, token, path string, handler func(Request) (Response, error)) {
	mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(agentTokenHeader) != token {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var request Request
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		response, err := handler(request)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		json.NewEncoder(w).Encode(response)
	})
}

// runAgent serves the tests as administrator, or, with asUser, as the other user that it was started as.
func runAgent(address, token string, parentPID uint32, asUser bool) error {
	if !asUser {
		if !isElevated() {
			return fmt.Errorf("the agent was started without administrator rights")
		}
		// Without it, the processes of another user that a test started stay closed to the agent, which ends
		// whatever a test left.
		enableDebugPrivilege()
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}

	sys := &localSys{}
	done := make(chan struct{})
	var once sync.Once
	finish := func() { once.Do(func() { close(done) }) }
	mux := http.NewServeMux()
	serveCall(mux, token, "/ping", func(empty) (empty, error) { return empty{}, nil })
	serveCall(mux, token, "/exit", func(empty) (empty, error) {
		finish()
		return empty{}, nil
	})
	serveCall(mux, token, "/spawn", sys.Spawn)
	serveCall(mux, token, "/wait", func(r waitRequest) (WaitResult, error) { return sys.Wait(r.PID, r.Timeout) })
	serveCall(mux, token, "/adopt", func(r pidRequest) (empty, error) { return empty{}, sys.Adopt(r.PID) })
	serveCall(mux, token, "/child-windows", func(r handleRequest) ([]Window, error) { return sys.ChildWindows(r.Handle) })
	serveCall(mux, token, "/press-button", func(r handleRequest) (empty, error) { return empty{}, sys.PressButton(r.Handle) })
	serveCall(mux, token, "/kill", func(r pidRequest) (empty, error) { return empty{}, sys.Kill(r.PID) })
	serveCall(mux, token, "/processes", func(empty) ([]Process, error) { return sys.Processes() })
	serveCall(mux, token, "/windows", func(empty) ([]Window, error) { return sys.Windows() })
	serveCall(mux, token, "/close-window", func(r handleRequest) (empty, error) {
		return empty{}, sys.CloseWindow(r.Handle)
	})
	serveCall(mux, token, "/minimize-window", func(r handleRequest) (empty, error) {
		return empty{}, sys.MinimizeWindow(r.Handle)
	})
	serveCall(mux, token, "/window-responds", func(r handleRequest) (bool, error) {
		return sys.WindowResponds(r.Handle, r.Timeout)
	})
	serveCall(mux, token, "/client-origin", func(r handleRequest) (Point, error) { return sys.ClientOrigin(r.Handle) })
	serveCall(mux, token, "/click", func(r clickRequest) (empty, error) {
		return empty{}, sys.Click(r.Handle, r.X, r.Y)
	})
	serveCall(mux, token, "/consent-prompt", func(r consentRequest) (empty, error) {
		return empty{}, sys.SetConsentPrompt(r.Prompt)
	})
	serveCall(mux, token, "/run", func(r runRequest) (runResponse, error) {
		output, err := sys.Run(r.Exe, r.Args...)
		response := runResponse{Output: output}
		if err != nil {
			response.Error = err.Error()
		}
		return response, nil
	})

	go http.Serve(listener, mux)
	go func() {
		// An elevated process must not outlive the tests that asked for it.
		for range time.Tick(2 * time.Second) {
			if !processExists(parentPID) {
				finish()
				return
			}
		}
	}()
	<-done
	return nil
}

func processExists(pid uint32) bool {
	processes, err := listProcesses()
	if err != nil {
		return true
	}
	for _, process := range processes {
		if process.PID == pid {
			return true
		}
	}
	return false
}

type remoteSys struct {
	url    string
	token  string
	client *http.Client
}

func callAgent[Request, Response any](s *remoteSys, path string, request Request) (Response, error) {
	var response Response
	body, err := json.Marshal(request)
	if err != nil {
		return response, err
	}
	httpRequest, err := http.NewRequest(http.MethodPost, s.url+path, bytes.NewReader(body))
	if err != nil {
		return response, err
	}
	httpRequest.Header.Set(agentTokenHeader, s.token)
	httpResponse, err := s.client.Do(httpRequest)
	if err != nil {
		return response, fmt.Errorf("agent %s: %w", path, err)
	}
	defer httpResponse.Body.Close()
	data, err := io.ReadAll(httpResponse.Body)
	if err != nil {
		return response, fmt.Errorf("agent %s: %w", path, err)
	}
	if httpResponse.StatusCode != http.StatusOK {
		return response, fmt.Errorf("agent %s: %s", path, strings.TrimSpace(string(data)))
	}
	return response, json.Unmarshal(data, &response)
}

func (s *remoteSys) Spawn(request SpawnRequest) (uint32, error) {
	return callAgent[SpawnRequest, uint32](s, "/spawn", request)
}

func (s *remoteSys) Wait(pid uint32, timeout time.Duration) (WaitResult, error) {
	// Asked in slices, so that a long wait does not outlast the HTTP client's patience.
	const slice = 20 * time.Second
	for {
		step := min(timeout, slice)
		result, err := callAgent[waitRequest, WaitResult](s, "/wait", waitRequest{PID: pid, Timeout: step})
		timeout -= step
		if err != nil || result.Exited || timeout <= 0 {
			return result, err
		}
	}
}

func (s *remoteSys) Adopt(pid uint32) error {
	_, err := callAgent[pidRequest, empty](s, "/adopt", pidRequest{PID: pid})
	return err
}

func (s *remoteSys) Kill(pid uint32) error {
	_, err := callAgent[pidRequest, empty](s, "/kill", pidRequest{PID: pid})
	return err
}

func (s *remoteSys) ChildWindows(handle uintptr) ([]Window, error) {
	return callAgent[handleRequest, []Window](s, "/child-windows", handleRequest{Handle: handle})
}

func (s *remoteSys) PressButton(handle uintptr) error {
	_, err := callAgent[handleRequest, empty](s, "/press-button", handleRequest{Handle: handle})
	return err
}

func (s *remoteSys) Processes() ([]Process, error) {
	return callAgent[empty, []Process](s, "/processes", empty{})
}

func (s *remoteSys) Windows() ([]Window, error) {
	return callAgent[empty, []Window](s, "/windows", empty{})
}

func (s *remoteSys) CloseWindow(handle uintptr) error {
	_, err := callAgent[handleRequest, empty](s, "/close-window", handleRequest{Handle: handle})
	return err
}

func (s *remoteSys) MinimizeWindow(handle uintptr) error {
	_, err := callAgent[handleRequest, empty](s, "/minimize-window", handleRequest{Handle: handle})
	return err
}

func (s *remoteSys) WindowResponds(handle uintptr, timeout time.Duration) (bool, error) {
	return callAgent[handleRequest, bool](s, "/window-responds", handleRequest{Handle: handle, Timeout: timeout})
}

func (s *remoteSys) ClientOrigin(handle uintptr) (Point, error) {
	return callAgent[handleRequest, Point](s, "/client-origin", handleRequest{Handle: handle})
}

func (s *remoteSys) Click(handle uintptr, x, y int32) error {
	_, err := callAgent[clickRequest, empty](s, "/click", clickRequest{Handle: handle, X: x, Y: y})
	return err
}

func (s *remoteSys) SetConsentPrompt(prompt bool) error {
	_, err := callAgent[consentRequest, empty](s, "/consent-prompt", consentRequest{Prompt: prompt})
	return err
}

func (s *remoteSys) Run(exe string, args ...string) (string, error) {
	response, err := callAgent[runRequest, runResponse](s, "/run", runRequest{Exe: exe, Args: args})
	if err != nil {
		return "", err
	}
	if response.Error != "" {
		return response.Output, fmt.Errorf("%s", response.Error)
	}
	return response.Output, nil
}

func startAgent() (*remoteSys, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	address := listener.Addr().String()
	listener.Close()

	token := randomToken()
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	args := fmt.Sprintf("-e2e.agent=%s -e2e.token=%s -e2e.parent=%d", address, token, os.Getpid())
	if err := runElevated(exe, args, ""); err != nil {
		return nil, fmt.Errorf("start the elevated agent: %w", err)
	}

	agent := &remoteSys{
		url:    "http://" + address,
		token:  token,
		client: &http.Client{Timeout: 60 * time.Second},
	}
	if err := agent.awaitPing(60 * time.Second); err != nil {
		return nil, fmt.Errorf("the elevated agent did not come up: %w", err)
	}
	return agent, nil
}

func (s *remoteSys) awaitPing(patience time.Duration) error {
	deadline := time.Now().Add(patience)
	for {
		_, err := callAgent[empty, empty](s, "/ping", empty{})
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return err
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func (s *remoteSys) stop() {
	callAgent[empty, empty](s, "/exit", empty{})
}
