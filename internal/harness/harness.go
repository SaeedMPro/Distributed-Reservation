// Package harness starts the real service binaries on free ports with
// temporary databases, so experiments never touch a running system.
package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"travelsaga/internal/api"
	"travelsaga/internal/tpm"
)

type process struct {
	name, addr string
	env        []string
	cmd        *exec.Cmd
}

type System struct {
	Clients map[api.Service]*tpm.Client
	dir     string
	bin     string
	procs   map[string]*process
	http    *http.Client
}

// Start launches three servers and the TPM. env is added to all of them.
func Start(bin string, env ...string) (*System, error) {
	dir, err := os.MkdirTemp("", "travelsaga-")
	if err != nil {
		return nil, err
	}
	s := &System{dir: dir, bin: bin, procs: map[string]*process{}, Clients: map[api.Service]*tpm.Client{},
		http: &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 256}}}
	var urls []string
	for _, name := range []string{"flight", "hotel", "conference", "tpm"} {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			s.Stop()
			return nil, err
		}
		addr := l.Addr().String()
		l.Close()
		p := &process{name: name, addr: addr}
		p.env = append(append(os.Environ(), env...), "ADDR="+addr, "DEMO_MODE=true", "DB_PATH="+filepath.Join(dir, name+".db"))
		if name == "tpm" {
			p.env = append(p.env, urls...)
		} else {
			urls = append(urls, strings.ToUpper(name)+"_URL=http://"+addr)
			s.Clients[api.Service(name)] = tpm.NewClient(api.Service(name), "http://"+addr, 10*time.Second)
		}
		s.procs[name] = p
	}
	for name := range s.procs {
		if err := s.StartProcess(name); err != nil {
			s.Stop()
			return nil, err
		}
	}
	return s, nil
}

// StartProcess (re)starts one process on its old port and database.
func (s *System) StartProcess(name string) error {
	p := s.procs[name]
	log, err := os.OpenFile(filepath.Join(s.dir, name+".log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer log.Close()
	p.cmd = exec.Command(filepath.Join(s.bin, name))
	p.cmd.Env, p.cmd.Stderr = p.env, log
	if err := p.cmd.Start(); err != nil {
		p.cmd = nil
		return err
	}
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		resp, err := s.http.Get("http://" + p.addr + "/healthz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
	}
	out, _ := os.ReadFile(log.Name())
	return fmt.Errorf("%s did not become healthy:\n%s", name, out)
}

// Kill ends a process with SIGKILL, which it cannot handle: a real crash.
func (s *System) Kill(name string) {
	if p := s.procs[name]; p.cmd != nil {
		_ = p.cmd.Process.Kill()
		_ = p.cmd.Wait()
		p.cmd = nil
	}
}

func (s *System) Stop() {
	for name := range s.procs {
		s.Kill(name)
	}
	os.RemoveAll(s.dir)
}

func (s *System) call(method, path string, in, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(method, "http://"+s.procs["tpm"].addr+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%s %s: %s %s", method, path, resp.Status, data)
	}
	return json.Unmarshal(data, out)
}

func (s *System) Submit(r api.BookingRequest) (string, error) {
	var out struct{ ID string }
	err := s.call(http.MethodPost, "/v1/transactions", r, &out)
	return out.ID, err
}

func (s *System) Get(id string) (t api.Transaction, err error) {
	err = s.call(http.MethodGet, "/v1/transactions/"+id, nil, &t)
	return t, err
}

// Await polls until ok accepts the transaction.
func (s *System) Await(id string, limit, every time.Duration, ok func(api.Transaction) bool) (t api.Transaction, err error) {
	for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(every) {
		if t, err = s.Get(id); err == nil && ok(t) {
			return t, nil
		}
	}
	return t, fmt.Errorf("%s still %s after %s (last error: %v)", id, t.State, limit, err)
}

func Final(t api.Transaction) bool { return t.State.Final() }

// Usage is what one server has given out.
type Usage struct {
	Units, Held, Confirmed int
	Overbooked             bool
}

func (s *System) Usage() (map[api.Service]Usage, error) {
	out := map[api.Service]Usage{}
	for sv, c := range s.Clients {
		inv, err := c.Inventory(context.Background(), url.Values{})
		if err != nil {
			return nil, err
		}
		u := Usage{Held: inv.Reservations[api.Held], Confirmed: inv.Reservations[api.Confirmed]}
		for _, it := range inv.Items {
			u.Units += it.Reserved
			u.Overbooked = u.Overbooked || it.Reserved > it.Capacity
		}
		out[sv] = u
	}
	return out, nil
}

func (s *System) Fault(sv api.Service, f api.Fault) error {
	return s.Clients[sv].SetFault(context.Background(), f)
}

func Day(n int) string { return time.Now().AddDate(0, 0, n).Format(api.DateLayout) }

// Booking is a request that succeeds on a fresh system. It uses two nights.
func Booking() api.BookingRequest {
	return api.BookingRequest{
		Flight:     api.FlightDetails{Origin: "THR", Destination: "MHD", Date: Day(5)},
		Hotel:      api.HotelDetails{City: "MHD", CheckIn: Day(5), CheckOut: Day(7)},
		Conference: api.ConferenceDetails{ConferenceID: "CONF-DS"},
	}
}

// Machine describes the computer, for the reports.
func Machine() string {
	model := runtime.GOARCH
	if b, err := os.ReadFile("/proc/cpuinfo"); err == nil {
		for line := range strings.Lines(string(b)) {
			if k, v, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(k) == "model name" {
				model = strings.TrimSpace(v)
				break
			}
		}
	}
	return fmt.Sprintf("%s, %d threads, %s, %s", model, runtime.NumCPU(), runtime.GOOS, runtime.Version())
}

// Report writes text to stdout and, if path is set, to a file.
func Report(path, text string) error {
	fmt.Print(text)
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(text), 0o644)
}

// Parallel runs fn(0..n-1) with the given number of workers.
func Parallel(n, workers int, fn func(int)) {
	next := make(chan int)
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for i := range next {
				fn(i)
			}
		})
	}
	for i := range n {
		next <- i
	}
	close(next)
	wg.Wait()
}
