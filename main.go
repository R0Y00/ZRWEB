package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed web/*
var pages embed.FS

const MiB = 1 << 20
const chunk = 2 * MiB

var zone = time.FixedZone("CST", 8*3600)

func now() string { return time.Now().In(zone).Format(time.RFC3339) }
func id(prefix string) string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return prefix + hex.EncodeToString(b)
}
func digest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }
func equal(x, y string) bool { return x != "" && subtle.ConstantTimeCompare([]byte(x), []byte(y)) == 1 }

type Config struct {
	OrderDesk                                      map[string]deskAccess
	Support                                        supportConfig
	Delivery                                       deliveryConfig
	Listen                                         string
	FileMiB, TotalMiB, Count, QuotaMiB, ReserveMiB int64
	Parallel, TempHours                            int
	Contact, Retention                             string
}

func defaults() Config {
	desk := map[string]deskAccess{"main": defaultDeskAccess(), "branch02": defaultDeskAccess()}
	return Config{desk, supportDefaults(), deliveryDefaults(), "127.0.0.1:8787", 100, 300, 15, 10240, 1024, 3, 24, "如需修改或删除资料，请通过原下单渠道联系店铺。", "资料仅用于处理本单，原件由店铺保管，暂不自动删除。"}
}
func (c Config) valid() bool {
	h, _, err := net.SplitHostPort(c.Listen)
	return err == nil && net.ParseIP(h).IsLoopback() && c.FileMiB > 0 && c.TotalMiB >= c.FileMiB && c.Count >= 1 && c.Count <= 100 && c.QuotaMiB >= c.TotalMiB && c.ReserveMiB > 0 && c.Parallel > 0 && c.TempHours >= 1
}

type bucket struct {
	minute int64
	n      int
}
type app struct {
	help   *support
	center *center
	Config
	dir, pass, key string
	db             *sql.DB
	mu, write      sync.Mutex
	sessions       map[string]time.Time
	buckets        map[string]bucket
	slots          chan struct{}
}

const schema = `
CREATE TABLE IF NOT EXISTS shops(id TEXT PRIMARY KEY,name TEXT UNIQUE,token TEXT UNIQUE,active INTEGER DEFAULT 1);
CREATE TABLE IF NOT EXISTS subs(seq INTEGER PRIMARY KEY AUTOINCREMENT,id TEXT UNIQUE,shop TEXT,number TEXT,okey TEXT,batch TEXT,raw TEXT,req TEXT,stamp TEXT,nonce TEXT,fingerprint TEXT,flags TEXT,review INTEGER,state TEXT DEFAULT 'received',reason TEXT DEFAULT '',updated TEXT,ack TEXT DEFAULT '',UNIQUE(shop,nonce));
CREATE INDEX IF NOT EXISTS orders ON subs(shop,okey,seq);
CREATE INDEX IF NOT EXISTS sync ON subs(state,seq);
CREATE TABLE IF NOT EXISTS files(id TEXT PRIMARY KEY,entry TEXT,name TEXT,size INTEGER,hash TEXT DEFAULT '',touched INTEGER,sub TEXT DEFAULT '',state TEXT DEFAULT 'available');
CREATE INDEX IF NOT EXISTS owner ON files(sub);
CREATE TABLE IF NOT EXISTS events(seq INTEGER PRIMARY KEY,stamp TEXT,subject TEXT,action TEXT);
`

func open(dir string) (*app, error) {
	c := defaults()
	b, e := os.ReadFile(filepath.Join(dir, "config.json"))
	if e != nil {
		return nil, e
	}
	if json.Unmarshal(b, &c) != nil || !c.valid() {
		return nil, errors.New("invalid config.json")
	}
	secrets := []string{}
	for _, name := range []string{"admin", "sync"} {
		b, e = os.ReadFile(filepath.Join(dir, name+".secret"))
		if e != nil || len(strings.TrimSpace(string(b))) < 32 {
			return nil, errors.New("invalid " + name + ".secret")
		}
		secrets = append(secrets, strings.TrimSpace(string(b)))
	}
	if secrets[0] == secrets[1] {
		return nil, errors.New("credentials must differ")
	}
	if e = os.MkdirAll(filepath.Join(dir, "objects"), 0700); e != nil {
		return nil, e
	}
	db, e := sql.Open("sqlite", filepath.Join(dir, "inbox.db"))
	if e != nil {
		return nil, e
	}
	db.SetMaxOpenConns(1)
	if _, e = db.Exec("PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL; PRAGMA busy_timeout=5000;" + schema); e != nil {
		db.Close()
		return nil, e
	}
	for _, s := range [][2]string{{"main", "主店"}, {"branch02", "分店02"}} {
		if _, e = db.Exec("INSERT OR IGNORE INTO shops(id,name,token) VALUES(?,?,?)", s[0], s[1], id("")); e != nil {
			db.Close()
			return nil, e
		}
	}
	return &app{Config: c, dir: dir, pass: secrets[0], key: secrets[1], db: db, sessions: map[string]time.Time{}, buckets: map[string]bucket{}, slots: make(chan struct{}, c.Parallel)}, nil
}
func initialize(dir string) error {
	c := defaults()
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	data, _ := json.MarshalIndent(c, "", "  ")
	for _, p := range [][2]string{{"config.json", string(data)}, {"admin.secret", id("")}, {"sync.secret", id("") + id("")}} {
		f, e := os.OpenFile(filepath.Join(dir, p[0]), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return e
		}
		_, e = f.WriteString(p[1] + "\n")
		err := f.Close()
		if e != nil {
			return e
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// The panel runs the binary directly. Never regenerate credentials if an
// existing data directory lost its config or contains an incomplete restore.
func firstStart(dir string) error {
	if _, err := os.Stat(filepath.Join(dir, "config.json")); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	files, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if len(files) > 0 {
		return fmt.Errorf("missing config.json in nonempty %s: restore the configuration", dir)
	}
	return initialize(dir)
}

func main() {
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	dir := os.Getenv("ZR_DATA")
	if cmd == "migrate-data" {
		if len(os.Args) != 2 || dir != "" {
			log.Fatal("migrate-data 仅用于未指定 ZR_DATA 的宝塔项目，不接受额外参数")
		}
		if err := migrateData(); err != nil {
			log.Fatal(err)
		}
		return
	}
	lab := cmd == "serve-lab"
	if lab {
		if len(os.Args) != 3 || !filepath.IsAbs(os.Args[2]) {
			log.Fatal("serve-lab requires an absolute lab path")
		}
		dir = os.Args[2]
		if _, err := os.Stat(filepath.Join(dir, ".support-lab")); err != nil {
			log.Fatal("not a support lab")
		}
		cmd = "serve"
	} else if dir == "" && cmd != "support-lab" {
		var err error
		dir, err = defaultDataDir()
		if err != nil {
			log.Fatal(err)
		}
	}
	if cmd == "handover" {
		if len(os.Args) != 3 {
			log.Fatal("用法：handover https://站点域名")
		}
		if err := writeHandover(dir, os.Args[2]); err != nil {
			log.Fatalf("未生成新交接文件，请勿发送旧副本：%v", err)
		}
		return
	}
	if cmd == "support-lab" {
		if err := supportLab(dir); err != nil {
			log.Fatal(err)
		}
		fmt.Println("Isolated support lab initialized. Start with serve-lab and the same absolute path.")
		return
	}
	if cmd == "init" {
		if e := initialize(dir); e != nil {
			log.Fatal(e)
		}
		fmt.Println("Created", dir, "(admin.secret, sync.secret, config.json)")
		return
	}
	if cmd == "rotate-admin" || cmd == "rotate-sync" {
		if e := os.WriteFile(filepath.Join(dir, cmd[7:]+".secret"), []byte(id("")+id("")+"\n"), 0600); e != nil {
			log.Fatal(e)
		}
		fmt.Println("Restart the service to apply.")
		return
	}
	if cmd == "serve" && len(os.Args) == 1 {
		if err := firstStart(dir); err != nil {
			log.Fatalf("无法初始化 %s，请检查目录和项目运行用户的写权限：%v", dir, err)
		}
	}
	if cmd == "serve" {
		log.Print("data directory ", dir)
	}
	a, e := open(dir)
	if e != nil {
		log.Fatal(e)
	}
	defer a.db.Close()
	if lab && (a.Support.Mode != "test" || a.Delivery.Mode == "live" || a.Listen != "127.0.0.1:18787") {
		log.Fatal("unsafe support lab configuration")
	}
	if cmd == "links" {
		local := "http://" + a.Listen
		fmt.Println(local + "/admin")
		for _, s := range a.shops(local) {
			fmt.Println(s.Name, s.URL, s.Active)
		}
		return
	}
	if cmd != "serve" {
		log.Fatal("commands: init serve links handover rotate-admin rotate-sync migrate-data support-lab serve-lab")
	}
	if a.Delivery.Mode != "off" {
		a.center, e = newCenter(a)
		if e != nil {
			log.Println("Delivery disabled:", e)
		} else {
			defer a.center.db.Close()
		}
	}
	if a.Support.Mode != "off" {
		a.help, e = openSupport(a)
		if e != nil {
			if lab {
				log.Fatal("cannot load support lab")
			}
			log.Println("Support disabled: check private directory, credentials and configuration")
		} else {
			defer a.help.db.Close()
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if a.help != nil {
		go a.help.maintain(ctx)
	}
	go func() {
		for {
			a.cleanup()
			if a.center != nil {
				a.center.expire()
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Hour):
			}
		}
	}()
	log.Println("listening", a.Listen)
	server := &http.Server{Addr: a.Listen, Handler: a, ReadHeaderTimeout: 8 * time.Second, ReadTimeout: 3 * time.Minute, WriteTimeout: 30 * time.Minute, IdleTimeout: 55 * time.Second, MaxHeaderBytes: 16384}
	go func() {
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatal(err)
		}
	}()
	<-ctx.Done()
	timeout, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if server.Shutdown(timeout) != nil {
		server.Close()
	}
}

type M = map[string]any

func send(w http.ResponseWriter, n int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(n)
	json.NewEncoder(w).Encode(v)
}
func ok(w http.ResponseWriter, v any) { send(w, 200, v) }
func fail(w http.ResponseWriter, n int, msg string) {
	send(w, n, M{"request_id": w.Header().Get("X-Request-ID"), "error": M{"code": n, "message": msg}})
}
func internal(w http.ResponseWriter) { fail(w, 500, "暂时无法保存，请稍后重试") }
func missing(w http.ResponseWriter)  { fail(w, 404, "内容不存在或入口已暂停") }
func read(w http.ResponseWriter, r *http.Request, v any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128*1024))
	d.DisallowUnknownFields()
	if d.Decode(v) != nil || d.Decode(new(any)) != io.EOF {
		fail(w, 400, "请求内容有误，请检查后重试")
		return false
	}
	return true
}
func (a *app) allow(r *http.Request, group string, max int) bool {
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	if s := r.Header.Get("X-Real-IP"); net.ParseIP(s) != nil {
		ip = s
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	m := time.Now().Unix() / 60
	if len(a.buckets) > 8192 {
		for k, v := range a.buckets {
			if v.minute != m {
				delete(a.buckets, k)
			}
		}
		if len(a.buckets) > 8192 {
			return false
		}
	}
	k := ip + group
	b := a.buckets[k]
	if b.minute != m {
		b = bucket{m, 0}
	}
	b.n++
	a.buckets[k] = b
	return b.n <= max
}
func busy(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "5")
	fail(w, 429, "请求较多，请稍后重试")
}
func (a *app) slot(w http.ResponseWriter) bool {
	select {
	case a.slots <- struct{}{}:
		return true
	default:
		busy(w)
		return false
	}
}
func (a *app) release() { <-a.slots }

// BaoTa owns the domain mapping. Use the Host preserved by the reverse proxy
// for this request only. Do not persist it or trust forwarded host headers.
func requestOrigin(r *http.Request) string {
	host := strings.ToLower(r.Host)
	u, err := url.Parse("https://" + host)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Host != host || strings.HasSuffix(host, ":") {
		return ""
	}
	if r.TLS == nil && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()) {
		return "http://" + strings.TrimSuffix(host, ":80")
	}
	return "https://" + strings.TrimSuffix(host, ":443")
}

func (a *app) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("X-Request-ID", id("req_"))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; object-src 'none'; base-uri 'none'; form-action 'self'")
	origin := requestOrigin(r)
	if strings.HasPrefix(r.URL.Path, "/api/v1/support/") || strings.HasPrefix(r.URL.Path, "/help/") || r.URL.Path == "/help" {
		if a.help == nil {
			if strings.HasPrefix(r.URL.Path, "/api/v1/support/order-desk/") {
				deskProblem(w, 404)
				return
			}
			missing(w)
			return
		}
		a.help.handle(w, r, "")
		return
	}
	if origin == "" {
		fail(w, 421, "站点地址无效")
		return
	}
	if r.Method != "GET" && r.Method != "POST" && !(r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/api/v1/uploads/")) {
		fail(w, 405, "方法不支持")
		return
	}
	if r.Method != "GET" && r.Header.Get("Origin") != "" && r.Header.Get("Origin") != origin {
		fail(w, 403, "来源无效")
		return
	}
	p := r.URL.Path
	if p == "/health" {
		if a.db.Ping() != nil {
			internal(w)
			return
		}
		ok(w, M{"ok": true})
		return
	}
	if !a.allow(r, "all", 600) {
		busy(w)
		return
	}
	switch p {
	case "/support.js", "/support.css", "/workbench.js", "/support-client.js", "/order-desk.js", "/order-desk.css":
		http.ServeFileFS(w, r, pages, "web"+p)
		return
	case "/style.css", "/form.js", "/admin.js", "/mark.svg", "/icons.svg", "/folio.svg", "/delivery.js", "/pickup.js", "/delivery.css":
		http.ServeFileFS(w, r, pages, "web"+p)
		return
	case "/admin":
		http.ServeFileFS(w, r, pages, "web/admin.html")
		return
	}
	if strings.HasPrefix(p, "/d/") || strings.HasPrefix(p, "/api/v1/deliveries") || strings.HasPrefix(p, "/api/v1/uploads/") {
		if a.center == nil {
			missing(w)
			return
		}
		a.center.route(w, r, false)
		return
	}
	if strings.HasPrefix(p, "/s/") {
		a.public(w, r)
		return
	}
	if strings.HasPrefix(p, "/manage/") {
		a.manage(w, r, origin)
		return
	}
	if strings.HasPrefix(p, "/api/v1/") {
		if !equal(r.Header.Get("Authorization"), "Bearer "+a.key) {
			fail(w, 401, "同步凭据无效")
			return
		}
		a.api(w, r, strings.TrimPrefix(p, "/api/v1/"))
		return
	}
	missing(w)
}
