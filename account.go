package main

import (
	"crypto/subtle"
	"crypto/tls"
	"errors"
	"fmt"
	"github.com/xdg-go/scram"
	"net"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Each independent group stores one SCRAM verifier on its own host. There
// is no shared directory of lab members or campus network credentials.
const iterations = 600000

// The initial message deadlines remain short. Once a valid challenge has
// been exchanged, allow slow devices time to calculate their login proof.
const proofTimeout = 25 * time.Second

var validAccount = regexp.MustCompile("^[a-z][a-z0-9_.-]{2,31}$")
var loginError = errors.New("登录未通过，请核对账号、密码和组主机")

type accountRecord struct {
	Name        string
	Credentials scram.StoredCredentials
}

func accountInfo(c config) (string, string) {
	if c.Account != nil {
		return c.Account.Name, c.Account.Name
	}
	if c.Parent != nil && c.Parent.Account != "" {
		return c.Parent.Account, c.Parent.Account
	}
	return "", ""
}
func accountName(s string) string { return strings.ToLower(strings.TrimSpace(s)) }
func credentials(name, password, salt string) (scram.StoredCredentials, error) {
	var empty scram.StoredCredentials
	if !validAccount.MatchString(name) {
		return empty, errors.New("账号请用 3 到 32 位英文、数字、点、短横线或下划线，首位为字母")
	}
	if utf8.RuneCountInString(password) < 10 || len(password) > 128 || strings.TrimSpace(password) != password {
		return empty, errors.New("密码至少 10 个字符，最多 128 字节，首尾不能有空格")
	}
	client, err := scram.SHA256.NewClient(name, password, "")
	if err != nil {
		return empty, errors.New("账号或密码格式不受支持")
	}
	return client.GetStoredCredentialsWithError(scram.KeyFactors{Salt: salt, Iters: iterations})
}
func (a *controller) accountSettings(cmd command) (string, error) {
	a.changes.Lock()
	defer a.changes.Unlock()
	a.mu.Lock()
	old, parent := a.cfg.Account, a.cfg.Parent
	a.mu.Unlock()
	if parent != nil {
		return "", errors.New("请在独立组的主机上操作")
	}
	name := accountName(cmd.Account)
	if cmd.Op == "account-create" {
		if old != nil {
			return "", errors.New("此主机已有独立账号")
		}
		if err := checkedListen(cmd.Address); err != nil {
			return "", err
		}
	} else {
		if old == nil {
			return "", errors.New("尚未创建账号")
		}
		name = old.Name
		check, err := credentials(name, cmd.CurrentPassword, old.Credentials.Salt)
		if err != nil || subtle.ConstantTimeCompare(check.StoredKey, old.Credentials.StoredKey) != 1 {
			return "", errors.New("原密码未通过验证")
		}
	}
	var record *accountRecord
	if cmd.Op != "account-close" {
		proof, err := credentials(name, cmd.Password, randText(24))
		if err != nil {
			return "", err
		}
		record = &accountRecord{Name: name, Credentials: proof}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cfg.Parent != nil || old != a.cfg.Account {
		return "", errors.New("此设备的账号已发生变化")
	}
	if old == nil {
		if err := a.listenLocked(cmd.Address); err != nil {
			return "", err
		}
	}
	c := a.cfg.copy()
	c.Account = record
	remove := []string{}
	if old != nil {
		for id, m := range c.Members {
			if m.ViaAccount {
				delete(c.Members, id)
				remove = append(remove, id)
			}
		}
	}
	if record == nil && len(c.Members) == 0 {
		c.Listen = ""
	}
	if err := a.updateLocked(c); err != nil {
		return "", err
	}
	for _, id := range remove {
		if p := a.peers[id]; p != nil {
			delete(a.peers, id)
			go p.session.Close()
		}
		if id == a.target || id == a.pending {
			a.fallbackLocked("账号成员已退出，加速已暂停。")
		}
	}
	if c.Listen == "" && a.hub != nil {
		a.hub.Close()
		a.hub = nil
	}
	a.invitation = invitation{}
	if old == nil {
		a.eventLocked("账号", "已在本机创建独立设备组。")
	} else if record != nil {
		a.eventLocked("账号", "密码已修改，原账号会话已失效，请在其他设备重新登录。")
	} else {
		a.eventLocked("账号", "账号已关闭，已断开通过该账号登录的设备。")
	}
	a.discoveryLocked()
	a.notify()
	return name, nil
}

// Limit attempts per source and per group, without retaining IPs in logs.
type loginLimit struct {
	mu      sync.Mutex
	pending int
	from    map[string]int
	total   int
	reset   time.Time
}

// Leave some of the listener's short handshake slots available for paired
// devices reconnecting while other devices are signing in.
func (l *loginLimit) enter() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.pending >= 8 {
		return false
	}
	l.pending++
	return true
}
func (l *loginLimit) leave() {
	l.mu.Lock()
	l.pending--
	l.mu.Unlock()
}

func (l *loginLimit) take(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if now.After(l.reset) {
		l.from = map[string]int{}
		l.reset = now.Add(time.Minute)
		l.total = 0
	}
	if l.total >= 48 || l.from[ip] >= 8 {
		return false
	}
	l.total++
	l.from[ip]++
	return true
}
func (a *controller) login(l net.Listener, c *tls.Conn, w wire) {
	a.mu.Lock()
	account := a.cfg.Account
	self := a.cfg.Local
	a.mu.Unlock()
	src, _, _ := net.SplitHostPort(c.RemoteAddr().String())
	if account == nil || w.Who.ID == self.ID || !a.auth.take(src) || len(w.Proof) > 1024 {
		return
	}
	if !a.auth.enter() {
		return
	}
	defer a.auth.leave()
	st := c.ConnectionState()
	cb, err := scram.NewTLSExporterBinding(&st)
	if err != nil {
		return
	}
	server, err := scram.SHA256.NewServer(func(id string) (scram.StoredCredentials, error) {
		if id != account.Name {
			return scram.StoredCredentials{}, loginError
		}
		return account.Credentials, nil
	})
	if err != nil {
		return
	}
	conv := server.NewConversationWithChannelBindingRequired(cb)
	first, err := conv.Step(w.Proof)
	if err != nil || conv.Done() || frame(c, wire{Kind: "challenge", Proof: first}) != nil {
		return
	}
	if c.SetDeadline(time.Now().Add(proofTimeout)) != nil {
		return
	}
	answer, err := readFrame(c, 4096)
	if err != nil || answer.Kind != "response" || len(answer.Proof) > 1536 {
		return
	}
	last, err := conv.Step(answer.Proof)
	if err != nil || !conv.Valid() || !conv.Done() || conv.Username() != account.Name {
		return
	}
	a.mu.Lock()
	prior, known := a.cfg.Members[w.Who.ID]
	if l != a.hub || a.cfg.Parent != nil || a.cfg.Account != account || a.ctx.Err() != nil || known && !prior.ViaAccount || !known && len(a.cfg.Members) >= deviceLimit {
		a.mu.Unlock()
		return
	}
	secret := randText(32)
	cfg := a.cfg.copy()
	cfg.Members[w.Who.ID] = member{Identity: w.Who, Digest: digest(secret), Manage: true, ViaAccount: true}
	if a.updateLocked(cfg) != nil {
		a.mu.Unlock()
		return
	}
	if p := a.peers[w.Who.ID]; p != nil {
		delete(a.peers, w.Who.ID)
		go p.session.Close()
	}
	a.eventLocked("账号", w.Who.Name+" 已登录本组")
	a.mu.Unlock()
	_ = frame(c, wire{OK: true, Proof: last, Key: secret, Who: cfg.Local, Manage: true, IsClassic: a.legacy != nil})
}
func authenticate(c *tls.Conn, msg wire) (wire, error) {
	client, err := scram.SHA256.NewClient(msg.Account, msg.password, "")
	if err != nil {
		return wire{}, loginError
	}
	st := c.ConnectionState()
	cb, err := scram.NewTLSExporterBinding(&st)
	if err != nil {
		return wire{}, loginError
	}
	conv := client.WithMinIterations(iterations).NewConversationWithChannelBinding(cb)
	first, err := conv.Step("")
	if err != nil || frame(c, wire{Kind: "login", Who: msg.Who, Proof: first}) != nil {
		return wire{}, loginError
	}
	ch, err := readFrame(c, 4096)
	// The work factor is fixed by protocol, including its upper bound.
	if err != nil || ch.Kind != "challenge" || len(ch.Proof) > 1024 || strings.Count(ch.Proof, ",") != 2 || !strings.HasSuffix(ch.Proof, fmt.Sprintf(",i=%d", iterations)) {
		return wire{}, loginError
	}
	if c.SetDeadline(time.Now().Add(proofTimeout)) != nil {
		return wire{}, loginError
	}
	answer, err := conv.Step(ch.Proof)
	if err != nil || frame(c, wire{Kind: "response", Proof: answer}) != nil {
		return wire{}, loginError
	}
	final, err := readFrame(c, 4096)
	if err != nil || !final.OK {
		return wire{}, loginError
	}
	if _, err = conv.Step(final.Proof); err != nil || !conv.Done() || !conv.Valid() {
		return wire{}, loginError
	}
	return final, nil
}

type issuedLogin struct{ Account, Password string }

// Issue distinct, unregistered local logins. They only become active on
// the recipient's own host, and this console does not keep a copy.
func issueLogins(prefix string, n int) ([]issuedLogin, error) {
	prefix = accountName(prefix)
	if len(prefix) > 16 || !validAccount.MatchString(prefix) || n < 1 || n > 100 {
		return nil, errors.New("前缀需 3 到 16 个字符，以英文字母开头。每次可生成 1 到 100 个账号。")
	}
	out := make([]issuedLogin, n)
	for i := range out {
		out[i] = issuedLogin{fmt.Sprintf("%s-%02d-%s", prefix, i+1, strings.ToLower(randText(5))), randText(18)}
	}
	return out, nil
}
