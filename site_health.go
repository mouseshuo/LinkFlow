package main

import (
	"context"
	"errors"
	"hash/maphash"
	"net/netip"
	"strings"
	"time"
)

var (
	errVirtualDNS       = errors.New("only synthetic DNS addresses")
	errProtectedDNS     = errors.New("no public DNS addresses")
	errLookup           = errors.New("DNS lookup failed")
	errExitDestination  = errors.New("exit could not reach destination")
	errPeerUnclassified = errors.New("peer did not classify the connection failure")
	benchmarkRange      = netip.MustParsePrefix("198.18.0.0/15")
	siteSeed            = maphash.MakeSeed()
)

func lookupFailure(parent context.Context) error {
	if err := parent.Err(); err != nil {
		return err
	}
	return errLookup
}

// Keep using usable answers in a mixed set. The optional HTTPS address
// compatibility mode applies only when every single A record is synthetic.
func checkAnswers(ips []netip.Addr) error {
	if len(ips) == 0 {
		return errLookup
	}
	onlyVirtual := true
	for _, ip := range ips {
		ip = ip.Unmap()
		if public(ip) {
			return nil
		}
		if !benchmarkRange.Contains(ip) {
			onlyVirtual = false
		}
	}
	if onlyVirtual {
		return errVirtualDNS
	}
	return errProtectedDNS
}

func issueCode(err error) string {
	switch {
	case errors.Is(err, errVirtualDNS):
		return "virtual"
	case errors.Is(err, errProtectedDNS):
		return "protected"
	case errors.Is(err, errLookup):
		return "lookup"
	}
	return ""
}

func issueError(code string) error {
	switch code {
	case "virtual":
		return errVirtualDNS
	case "protected":
		return errProtectedDNS
	case "lookup":
		return errLookup
	}
	return nil
}

// Short per-destination backoff. Do not retain hostnames or URLs in health
// data, events or snapshots. A failed lookup for one site says nothing about
// whether this exit can reach a different site.
type siteProblem struct {
	reason      string
	until       time.Time
	failedTrial uint64
}

type siteHealth struct {
	recent      string
	reportUntil time.Time
	blocked     map[uint64]siteProblem
}

func siteKey(dest string) uint64 {
	return maphash.String(siteSeed, strings.ToLower(dest))
}

func (h *siteHealth) record(now time.Time, key uint64, kind string, trial uint64) {
	if h.blocked == nil {
		h.blocked = make(map[uint64]siteProblem)
	}
	if len(h.blocked) >= 32 {
		for k, v := range h.blocked {
			if !now.Before(v.until) {
				delete(h.blocked, k)
			}
		}
		if len(h.blocked) >= 32 {
			for k := range h.blocked {
				delete(h.blocked, k)
				break
			}
		}
	}
	ttl := 25 * time.Second
	if kind == "lookup" || kind == "unclassified" {
		ttl = 5 * time.Second
	}
	if kind != "unclassified" && kind != "destination" && kind != "empty" {
		h.recent, h.reportUntil = kind, now.Add(90*time.Second)
	}
	h.blocked[key] = siteProblem{reason: kind, until: now.Add(ttl), failedTrial: trial}
}
func (h *siteHealth) skip(now time.Time, key uint64, trial uint64) bool {
	v, found := h.blocked[key]
	if !found {
		return false
	}
	if !now.Before(v.until) {
		delete(h.blocked, key)
		return false
	}
	return trial == 0 || v.reason != "virtual" || trial == v.failedTrial
}
func (h *siteHealth) canProbe(key uint64) bool {
	v := h.blocked[key]
	return v.reason == "lookup" || v.reason == "unclassified"
}
func (h *siteHealth) issue(now time.Time) string {
	if now.Before(h.reportUntil) {
		return h.recent
	}
	return ""
}
