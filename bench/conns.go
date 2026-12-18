package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/0xfakeSpike/ollupi/auth"
	"github.com/0xfakeSpike/ollupi/catalog"
	"github.com/0xfakeSpike/ollupi/gateway"
	"github.com/0xfakeSpike/ollupi/host"
	"github.com/0xfakeSpike/ollupi/router"
	"github.com/coder/websocket"
	"golang.org/x/time/rate"
)

const initialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"clientInfo":{"name":"bench","version":"1"}}}`

func conns(args []string) {
	fs := flag.NewFlagSet("conns", flag.ExitOnError)
	steps := fs.String("n", "1000,2000,4000", "connections held at each step, one user each")
	viaRouter := fs.Bool("router", false, "clients reach the shard through a router")
	idle := fs.Duration("idle", 35*time.Second, "how long each step holds its connections idle before measuring; longer than the gateway's ping interval, so pings are counted")
	lastIdle := fs.Duration("last-idle", 0, "override the final hold time for a longer soak (0 uses -idle)")
	wait := fs.Duration("wait", 10*time.Minute, "how long a step may take to connect before the experiment stops")
	storm := fs.Bool("storm", false, "after the last step, kill the shard, start it again and time the clients' return")
	listeners := fs.Int("listeners", 1, "loopback TCP ports on the same gateway (and router), sharing one admission budget")
	ramp := fs.Int("ramp", 0, "new clients per second, excluding retries and storm (0 starts each step at once)")
	maxDials := fs.Int("max-dials", 0, "bound concurrent client handshakes including retries (0 unbounded)")
	admit := fs.Int("admit", 0, "benchmark gateway admissions/s; 0 keeps the production default")
	diag := fs.Duration("diagnostics", 0, "per-process interval for runtime and gateway diagnostics on stderr (0 disables)")
	progress := fs.Duration("progress", 0, "interval for reporting live client counts to stderr (0 disables)")
	ports := fs.String("source-ports", "", "explicit loopback port range, e.g. 20000-31999, reusable across listeners")
	sources := fs.String("sources", "", "local addresses clients dial from, in turn")
	fs.Parse(args)
	if *diag < 0 || *maxDials < 0 || *listeners < 1 || *ramp < 0 || *admit < 0 || *progress < 0 || *lastIdle < 0 || *idle <= 0 || *wait <= 0 {
		log.Fatal("invalid listener count, rate or duration")
	}
	var ns []int
	for _, s := range strings.Split(*steps, ",") {
		n, err := strconv.Atoi(s)
		if err != nil || n <= 0 || len(ns) > 0 && n <= ns[len(ns)-1] {
			log.Fatalf("-n %s: steps must be positive and growing", *steps)
		}
		ns = append(ns, n)
	}

	var clients []*http.Client
	for _, source := range strings.Split(*sources, ",") {
		dial, err := benchDialer(source, *ports)
		if err != nil {
			log.Fatal(err)
		}
		clients = append(clients, &http.Client{Transport: &http.Transport{DialContext: dial}})
	}

	dir := tempHome()
	defer os.RemoveAll(dir)
	shardAddrs := loopbackAddresses(*listeners)
	startShard := func() *child {
		return startChild("connsshard", "-dir", dir, "-addr", strings.Join(shardAddrs, ","), "-diagnostics", diag.String(), "-admit", strconv.Itoa(*admit))
	}
	shard := startShard()
	defer func() { shard.stop() }()
	targets, via := shardAddrs, "shard"
	var router *child
	if *viaRouter {
		targets, via = loopbackAddresses(*listeners), "router"
		router = startChild("connsrouter", "-addr", strings.Join(targets, ","), "-diagnostics", diag.String(), "-source-ports", *ports, "-shard", "http://"+strings.Join(shardAddrs, ",http://"))
		defer router.stop()
	}
	f := &fleet{}
	if *maxDials > 0 {
		f.dials = make(chan struct{}, *maxDials)
	}
	baseShard := shard.stats()
	var baseRouter map[string]float64
	if router != nil {
		baseRouter = router.stats()
	}
	driver := monitor(*diag, "driver", nil)
	ctx, cancel := context.WithCancel(context.Background())
	if *progress > 0 {
		go f.report(ctx, *progress)
	}
	var pace *rate.Limiter
	if *ramp > 0 {
		pace = rate.NewLimiter(rate.Limit(*ramp), max(1, *ramp/20))
	}
	var batches []*clientBatch
	// Stop all retries before tearing down any clients. Keep the
	// gateway alive until every batch has closed its own sockets.
	defer func() {
		cancel()
		driver.sample("teardown")
		for _, b := range batches {
			b.stop()
			b.wg.Wait()
		}
		driver.stop()
		driver.sample("done")
	}()
	held := 0
	for _, n := range ns {
		at, refused, failed := time.Now(), f.refused.Load(), f.failed.Load()
		deadline := at.Add(*wait)
		for ; held < n; held++ {
			if time.Now().After(deadline) {
				break
			}
			if pace != nil {
				if err := pace.Wait(ctx); err != nil {
					return
				}
			}
			client := clients[(held/len(targets))%len(clients)]
			if held%128 == 0 {
				batchCtx, stop := context.WithCancel(context.Background())
				batches = append(batches, &clientBatch{ctx: batchCtx, stop: stop})
			}
			b := batches[len(batches)-1]
			user, url := fmt.Sprintf("user%06d", held), "ws://"+targets[held%len(targets)]
			b.wg.Go(func() { f.hold(ctx, b.ctx, user, url, client) })
		}
		connected := until(time.Until(deadline), func() bool { return f.ready.Load() == int64(n) })
		line := fmt.Sprintf("step n=%d via=%s connected=%d connect_s=%.1f refused=%d failed=%d listeners=%d ramp=%d admit=%d max_dials=%d", n, via, f.ready.Load(),
			time.Since(at).Seconds(), f.refused.Load()-refused, f.failed.Load()-failed, *listeners, *ramp, *admit, *maxDials)
		if !connected {
			fmt.Println(line + " stopped=not_all_connected")
			if last := f.lastErr.Load(); last != nil {
				log.Printf("conns: the last connection that failed: %s", *last)
			}
			return
		}
		drops, idleFailed, idleRefused := f.drops.Load(), f.failed.Load(), f.refused.Load()
		shardCPU := shard.stats()["cpu_ms"]
		var routerCPU float64
		if router != nil {
			routerCPU = router.stats()["cpu_ms"]
		}
		hold := *idle
		if n == ns[len(ns)-1] && *lastIdle > 0 {
			hold = *lastIdle
		}
		time.Sleep(hold)
		line += fmt.Sprintf(" idle_s=%.3f", hold.Seconds())
		stats := shard.stats()
		line += costs("shard", baseShard, stats, shardCPU, n, hold)
		if router != nil {
			line += costs("router", baseRouter, router.stats(), routerCPU, n, hold)
		}
		live := f.ready.Load()
		line += fmt.Sprintf(" live=%d server_live=%.0f idle_drops=%d driver_rss_mb=%.1f", live, stats["online"], f.drops.Load()-drops, rssMB())
		line += fmt.Sprintf(" idle_failed=%d idle_refused=%d", f.failed.Load()-idleFailed, f.refused.Load()-idleRefused)
		if live != int64(n) || int(stats["online"]) != n {
			fmt.Println(line + " stopped=not_all_live")
			return
		}
		fmt.Println(line)
	}
	if !*storm {
		return
	}

	n := ns[len(ns)-1]
	refused, failed := f.refused.Load(), f.failed.Load()
	killedAt := f.recovery.begin()
	shard.stop()
	shard = startShard()
	restart := time.Since(killedAt)
	back := until(*wait, func() bool {
		return f.ready.Load() == int64(n) && f.recovery.count() == n
	})
	allBack := time.Since(killedAt)
	took := f.recovery.times()
	online := int(shard.stats()["online"])
	live := f.ready.Load()
	back = back && live == int64(n) && online == n
	fmt.Printf("storm n=%d via=%s restart_ms=%d back=%d all_back=%t all_back_s=%.1f p50_s=%.1f p95_s=%.1f p99_s=%.1f refused=%d failed=%d live=%d server_live=%d\n",
		n, via, restart.Milliseconds(), len(took), back, allBack.Seconds(), pct(took, .5).Seconds(), pct(took, .95).Seconds(), pct(took, .99).Seconds(),
		f.refused.Load()-refused, f.failed.Load()-failed, live, online)
}

func costs(name string, base, now map[string]float64, cpuBefore float64, n int, idle time.Duration) string {
	perConn := func(k string) float64 { return (now[k] - base[k]) / float64(n) }
	var b strings.Builder
	for _, f := range []struct {
		key    string
		format string
		value  float64
	}{
		{"rss_mb", "%.1f", now["rss_mb"]},
		{"heap_mb", "%.1f", now["heap_mb"]},
		{"kb_per_conn", "%.1f", perConn("rss_mb") * 1024},
		{"heap_kb_per_conn", "%.1f", perConn("heap_mb") * 1024},
		{"goroutines", "%.0f", now["goroutines"]},
		{"goroutines_per_conn", "%.2f", perConn("goroutines")},
		{"fds", "%.0f", now["fds"]},
		{"fds_per_conn", "%.2f", perConn("fds")},
		{"idle_cpu_ms_per_s", "%.1f", (now["cpu_ms"] - cpuBefore) / idle.Seconds()},
	} {
		fmt.Fprintf(&b, " %s_%s="+f.format, name, f.key, f.value)
	}
	return b.String()
}

func until(d time.Duration, done func() bool) bool {
	for deadline := time.Now().Add(d); !done(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			return false
		}
	}
	return true
}

// A single cancellation for 100k sockets can exhaust OS threads in
// concurrent close syscalls. Only teardown is batched, never the storm.
type clientBatch struct {
	ctx  context.Context
	stop context.CancelFunc
	wg   sync.WaitGroup
}

type fleet struct {
	dials             chan struct{}
	ready, drops      atomic.Int64
	refused, failed   atomic.Int64
	lastErr, lastDrop atomic.Pointer[string]
	recovery          recoveryTimes
}

// One observation per user, timed from the restart, including detection delay.
type recoveryTimes struct {
	mu    sync.Mutex
	start time.Time
	first map[string]time.Duration
}

func (r *recoveryTimes) begin() time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.first = make(map[string]time.Duration)
	r.start = time.Now()
	return r.start
}

func (r *recoveryTimes) record(user string, lostAt time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.first == nil || lostAt.Before(r.start) {
		return
	}
	if _, ok := r.first[user]; !ok {
		r.first[user] = time.Since(r.start)
	}
}

func (r *recoveryTimes) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.first)
}

func (r *recoveryTimes) times() []time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	took := make([]time.Duration, 0, len(r.first))
	for _, d := range r.first {
		took = append(took, d)
	}
	slices.Sort(took)
	return took
}

func (f *fleet) report(ctx context.Context, every time.Duration) {
	var drops, failures int64
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			d, n := f.drops.Load(), f.failed.Load()
			log.Printf("live=%d drops=%d refused=%d failed=%d back=%d", f.ready.Load(), d, f.refused.Load(), n, f.recovery.count())
			if msg := f.lastDrop.Load(); d != drops && msg != nil {
				log.Printf("sample_disconnect=%q", *msg)
			}
			if msg := f.lastErr.Load(); n != failures && msg != nil {
				log.Printf("sample_failure=%q", *msg)
			}
			drops, failures = d, n
		}
	}
}

func (f *fleet) hold(attempts, session context.Context, user, url string, client *http.Client) {
	var lostAt time.Time
	for {
		ws := f.connect(attempts, user, url, client)
		if ws == nil {
			return
		}
		if !lostAt.IsZero() {
			f.recovery.record(user, lostAt)
		}
		f.ready.Add(1)
		for {
			if _, _, err := ws.Read(session); err != nil {
				msg := err.Error()
				f.lastDrop.Store(&msg)
				break
			}
		}
		lostAt = time.Now()
		f.ready.Add(-1)
		f.drops.Add(1)
		ws.CloseNow()
	}
}

func (f *fleet) connect(ctx context.Context, user, url string, client *http.Client) *websocket.Conn {
	backoff := 100 * time.Millisecond
	for ctx.Err() == nil {
		ws, retryAfter, err := f.dial(ctx, user, url, client)
		if err == nil {
			return ws
		}
		wait := rand.N(backoff)
		backoff = min(2*backoff, 5*time.Second)
		if retryAfter > 0 {
			f.refused.Add(1)
			wait = retryAfter
		} else if ctx.Err() == nil {
			msg := err.Error()
			f.lastErr.Store(&msg)
			f.failed.Add(1)
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
		}
	}
	return nil
}

func (f *fleet) dial(ctx context.Context, user, url string, client *http.Client) (*websocket.Conn, time.Duration, error) {
	if f.dials != nil {
		select {
		case <-ctx.Done():
			return nil, 0, ctx.Err()
		case f.dials <- struct{}{}:
			defer func() { <-f.dials }()
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ws, res, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPClient: client, HTTPHeader: http.Header{"Authorization": {"Bearer " + user}}})
	if err != nil {
		if res != nil && res.StatusCode == http.StatusServiceUnavailable {
			if seconds, convErr := strconv.Atoi(res.Header.Get("Retry-After")); convErr == nil && seconds > 0 {
				return nil, time.Duration(seconds) * time.Second, err
			}
		}
		return nil, 0, err
	}
	if err := ws.Write(ctx, websocket.MessageText, []byte(initialize)); err != nil {
		ws.CloseNow()
		return nil, 0, err
	}
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			ws.CloseNow()
			return nil, 0, err
		}
		var m struct {
			ID    json.RawMessage `json:"id"`
			Error json.RawMessage `json:"error"`
		}
		if json.Unmarshal(data, &m) == nil && string(m.ID) == "1" {
			if m.Error != nil {
				ws.CloseNow()
				return nil, 0, fmt.Errorf("initialize: %s", m.Error)
			}
			return ws, 0, nil
		}
	}
}

func freeAddress() string { return loopbackAddresses(1)[0] }

// Reserve the whole set together so no two listeners receive the same port.
func loopbackAddresses(n int) []string {
	var addrs []string
	for range n {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			log.Fatal(err)
		}
		defer ln.Close()
		addrs = append(addrs, ln.Addr().String())
	}
	return addrs
}

type child struct {
	cmd   *exec.Cmd
	in    io.WriteCloser
	lines <-chan string
}

func startChild(args ...string) *child {
	exe, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	cmd := exec.Command(exe, args...)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		log.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		log.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		log.Fatal(err)
	}
	lines := make(chan string, 4)
	go func() {
		defer close(lines)
		for s := bufio.NewScanner(out); s.Scan(); {
			lines <- s.Text()
		}
	}()
	c := &child{cmd: cmd, in: in, lines: lines}
	c.await("ready")
	return c
}

func (c *child) await(prefix string) string {
	for line := range c.lines {
		if strings.HasPrefix(line, prefix) {
			return line
		}
	}
	log.Fatalf("%s ended before it said %q", c.cmd.Args[1], prefix)
	return ""
}

func (c *child) stats() map[string]float64 {
	if _, err := fmt.Fprintln(c.in, "stats"); err != nil {
		log.Fatalf("%s: %v", c.cmd.Args[1], err)
	}
	stats := map[string]float64{}
	for _, field := range strings.Fields(c.await("stats "))[1:] {
		if k, v, ok := strings.Cut(field, "="); ok {
			stats[k], _ = strconv.ParseFloat(v, 64)
		}
	}
	return stats
}

func (c *child) stop() {
	_ = c.cmd.Process.Kill()
	_ = c.cmd.Wait()
}

func answerStats() { serveStats(nil, nil) }

func serveStats(online func() int, diag *diagnostics) {
	defer diag.stop()
	fmt.Println("ready")
	for s := bufio.NewScanner(os.Stdin); s.Scan(); {
		if s.Text() != "stats" {
			continue
		}
		diag.sample("stats")
		rss, heap := memory()
		// /dev/fd is only a diagnostic. On hosted macOS runners an entry may
		// disappear while ReadDir asks for its metadata, which makes the whole
		// read fail with EBADF. Keep the benchmark running and report that the
		// count was unavailable.
		fds := -1
		if entries, err := os.ReadDir("/dev/fd"); err == nil {
			fds = len(entries)
		}
		count := -1
		if online != nil {
			count = online()
		}
		fmt.Printf("stats online=%d rss_mb=%.1f heap_mb=%.1f goroutines=%d fds=%d cpu_ms=%d\n", count, rss, heap, runtime.NumGoroutine(),
			fds, cpu().Milliseconds())
	}
}

func benchUser(_ context.Context, token string) (auth.Identity, error) {
	if !strings.HasPrefix(token, "user") {
		return auth.Identity{}, auth.ErrUnknownToken
	}
	return auth.Identity{User: token}, nil
}

// signUp stands in for a deployment's sign-up service: a user a shard has
// not seen is made on their first connection.
func signUp(e **engine) auth.Authenticate {
	var once sync.Map
	return func(ctx context.Context, token string) (auth.Identity, error) {
		id, err := benchUser(ctx, token)
		if err != nil {
			return auth.Identity{}, err
		}
		made, _ := once.LoadOrStore(id.User, new(sync.Once))
		made.(*sync.Once).Do(func() { (*e).addUser(id.User) })
		return id, nil
	}
}

func quiet() {
}

func connsShard(args []string) {
	fs := flag.NewFlagSet("connsshard", flag.ExitOnError)
	dir := fs.String("dir", "", "the shard's home")
	addr := fs.String("addr", "", "address to listen on")
	diag := fs.Duration("diagnostics", 0, "diagnostic interval")
	admit := fs.Int("admit", 0, "benchmark admissions/s override")
	fs.Parse(args)
	quiet()
	limits := gateway.DefaultConnections
	if *admit > 0 {
		limits.Rate = rate.Limit(*admit)
	}
	var e *engine
	e = newEngine(host.Config{
		Home: *dir, Dial: fakeDial(&model{}),
		Gateway: &gateway.Options{Authenticate: signUp(&e), Connections: limits},
	})
	defer e.stop()
	e.run()
	for _, address := range strings.Split(*addr, ",") {
		ln, err := net.Listen("tcp", address)
		if err != nil {
			log.Fatal(err)
		}
		go func() {
			if err := e.Gateway.Serve(e.ctx, ln); err != nil {
				log.Fatal(err)
			}
		}()
	}
	serveStats(e.Gateway.Connections, monitor(*diag, "shard", e.Gateway.ConnectionStats))
}

type shardsByUser struct {
	catalog.Catalog
	addresses []string
}

func (s shardsByUser) Locate(_ context.Context, user string) (string, string, error) {
	n, err := strconv.Atoi(strings.TrimPrefix(user, "user"))
	if err != nil {
		return "", "", err
	}
	i := n % len(s.addresses)
	return fmt.Sprintf("s%d", i), s.addresses[i], nil
}

func connsRouter(args []string) {
	fs := flag.NewFlagSet("connsrouter", flag.ExitOnError)
	addr := fs.String("addr", "", "address to listen on")
	diag := fs.Duration("diagnostics", 0, "diagnostic interval")
	ports := fs.String("source-ports", "", "loopback port range to reuse for upstream connections")
	shards := fs.String("shard", "", "the shards' URLs, separated by commas; user N goes to shard N modulo their number")
	fs.Parse(args)
	quiet()
	locator, err := router.NewLocator(benchUser, shardsByUser{addresses: strings.Split(*shards, ",")})
	if err != nil {
		log.Fatal(err)
	}
	if *ports != "" {
		// This dedicated benchmark process uses the same port pool for
		// the router-to-shard leg. NewRouter clones the default transport.
		dial, err := benchDialer("", *ports)
		if err != nil {
			log.Fatal(err)
		}
		http.DefaultTransport.(*http.Transport).DialContext = dial
	}
	front := router.NewRouter(locator)
	for _, address := range strings.Split(*addr, ",") {
		ln, err := net.Listen("tcp", address)
		if err != nil {
			log.Fatal(err)
		}
		go func() {
			srv := &http.Server{Handler: front, ReadHeaderTimeout: 5 * time.Second}
			if err := srv.Serve(ln); err != nil {
				log.Fatal(err)
			}
		}()
	}
	serveStats(nil, monitor(*diag, "router", nil))
}
