package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"errors"
	qrcode "github.com/skip2/go-qrcode"
	"net/netip"
	"strings"
)

const connectPrefix = "lfc1."

func compactInvite(addr, key string, cert []byte) string {
	ep := netip.MustParseAddrPort(addr)
	ip := ep.Addr().As4()
	pin := sha256.Sum256(cert)
	secret, _ := base64.RawURLEncoding.DecodeString(key)
	packed := append(ip[:], byte(ep.Port()>>8), byte(ep.Port()))
	packed = append(packed, pin[:16]...)
	packed = append(packed, secret...)
	return connectPrefix + base64.RawURLEncoding.EncodeToString(packed)
}
func (a *controller) decodeLink(code string) (inviteCode, error) {
	code = strings.TrimSpace(code)
	if strings.HasPrefix(code, mobilePrefix) {
		return a.decodeMobile(code)
	}
	if !strings.HasPrefix(code, connectPrefix) {
		return parseInvite(code)
	}
	data, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(code, connectPrefix))
	if err != nil || len(code) != 77 || len(data) != 54 {
		return inviteCode{}, errors.New("请完整粘贴连接码")
	}
	addr := netip.AddrPortFrom(netip.AddrFrom4([4]byte(data[:4])), binary.BigEndian.Uint16(data[4:6])).String()
	i, err := a.queryCertificate(addr)
	if err != nil {
		return inviteCode{}, err
	}
	pin := sha256.Sum256(i.Certificate)
	if subtle.ConstantTimeCompare(pin[:16], data[6:22]) != 1 {
		return inviteCode{}, errors.New("主机身份与连接码不符")
	}
	i.Token = base64.RawURLEncoding.EncodeToString(data[22:])
	return i, nil
}
func qrCode(code string) string {
	png, err := qrcode.Encode(code, qrcode.Medium, -8)
	if err != nil {
		return ""
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
}
