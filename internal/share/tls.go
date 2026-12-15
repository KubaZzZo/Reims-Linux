package share

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"time"
)

func localIP(s string) bool {
	ip, err := netip.ParseAddr(s)
	return err == nil && ip.Zone() == "" && (ip.IsLoopback() || ip.IsPrivate())
}

// Pair creates a fresh directory under a trusted private parent. Each end
// trusts only the other leaf certificate. There is no persistent signing CA.
func Pair(dir, ip string) error {
	if !filepath.IsAbs(dir) || !localIP(ip) {
		return errors.New("expected absolute new directory and loopback or private IP")
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	guest := filepath.Join(dir, "guest")
	if err := os.Mkdir(guest, 0700); err != nil {
		return err
	}
	for _, role := range []string{"host", "guest"} {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return err
		}
		now := time.Now()
		template := &x509.Certificate{Subject: pkix.Name{CommonName: "reims-share-" + role}, NotBefore: now.Add(-5 * time.Minute), NotAfter: now.AddDate(0, 3, 0), KeyUsage: x509.KeyUsageDigitalSignature}
		keydir := dir
		if role == "host" {
			template.IPAddresses = []net.IP{net.ParseIP(ip)}
			template.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		} else {
			keydir = guest
			template.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
		}
		der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
		if err != nil {
			return err
		}
		for _, base := range []string{dir, guest} {
			if err := writePEM(filepath.Join(base, role+".crt"), "CERTIFICATE", der); err != nil {
				return err
			}
		}
		raw, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			return err
		}
		if err := writePEM(filepath.Join(keydir, role+".key"), "PRIVATE KEY", raw); err != nil {
			return err
		}
	}
	return nil
}

func writePEM(path, kind string, der []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	err = pem.Encode(f, &pem.Block{Type: kind, Bytes: der})
	return errors.Join(err, f.Close())
}

func credentials(dir string, server bool) (*tls.Config, error) {
	if !filepath.IsAbs(dir) {
		return nil, errors.New("absolute credential directory required")
	}
	own, peer := "guest", "host"
	if server {
		own, peer = peer, own
	}
	pair, err := tls.LoadX509KeyPair(filepath.Join(dir, own+".crt"), filepath.Join(dir, own+".key"))
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(dir, peer+".crt"))
	if err != nil {
		return nil, err
	}
	block, rest := pem.Decode(data)
	if block == nil || len(rest) != 0 {
		return nil, errors.New("invalid peer certificate")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil || cert.IsCA {
		return nil, errors.New("expected peer leaf certificate")
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	cfg := &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{pair}}
	if server {
		cfg.ClientAuth = tls.RequireAndVerifyClientCert
		cfg.ClientCAs = pool
	} else {
		cfg.RootCAs = pool
	}
	return cfg, nil
}
