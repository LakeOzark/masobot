package adapter

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

)

const (
	kalshiBase  = "https://api.elections.kalshi.com/trade-api/v2"
	kalshiKeyID = "a7614a86-cb1e-4bd3-8c54-835046d28c21"
)

// Kalshi is the single writer to kalshi_* tables. Owns market_results too.
// Runs collector + reconciliation in its Run loop.
type Kalshi struct {
	db     *sql.DB
	key    *rsa.PrivateKey
	keyID  string
	client *http.Client
	mu     sync.Mutex // serializes Kalshi-bound HTTP calls (rate limit politeness)
}


// kalshiHTTPClient returns an http.Client with keep-alive and connection
// pooling configured for repeated requests to api.kalshi.com.
// Added 2026-05-28: drops per-request latency from ~150ms to ~30ms by
// reusing TCP/TLS connections instead of handshaking on every call.
func kalshiHTTPClient() *http.Client {
	t := &http.Transport{
		MaxIdleConns:        20,
		MaxIdleConnsPerHost: 10,
		MaxConnsPerHost:     20,
		IdleConnTimeout:     90 * time.Second,
		DisableKeepAlives:   false,
		ForceAttemptHTTP2:   true,
	}
	return &http.Client{Transport: t, Timeout: 15 * time.Second}
}

func NewKalshi(db *sql.DB) (*Kalshi, error) {
	keyPath := os.Getenv("KALSHI_KEY_PATH")
	if keyPath == "" {
		keyPath = "/home/sean/autobet/kalshi.key" // v2 location, reused
	}
	b, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, fmt.Errorf("read kalshi key: %w", err)
	}
	block, _ := pem.Decode(b)
	if block == nil {
		return nil, fmt.Errorf("no PEM block in key file")
	}
	priv, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		// Try PKCS1 fallback
		priv2, err2 := x509.ParsePKCS1PrivateKey(block.Bytes)
		if err2 != nil {
			return nil, fmt.Errorf("parse key (both PKCS8 and PKCS1 failed): %v / %v", err, err2)
		}
		return &Kalshi{db: db, key: priv2, keyID: kalshiKeyID, client: kalshiHTTPClient()}, nil
	}
	rsaKey, ok := priv.(*rsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("key is not RSA")
	}
	return &Kalshi{db: db, key: rsaKey, keyID: kalshiKeyID, client: kalshiHTTPClient()}, nil
}

// sign produces (timestamp_ms, base64_signature) headers per Kalshi auth spec.
func (k *Kalshi) sign(method, path string) (string, string, error) {
	ts := strconv.FormatInt(time.Now().UnixMilli(), 10)
	msg := []byte(ts + method + path)
	hash := sha256.Sum256(msg)
	sig, err := rsa.SignPSS(rand.Reader, k.key, crypto.SHA256, hash[:], &rsa.PSSOptions{
		SaltLength: rsa.PSSSaltLengthEqualsHash,
	})
	if err != nil {
		return "", "", err
	}
	return ts, base64.StdEncoding.EncodeToString(sig), nil
}

func (k *Kalshi) Get(path string) (int, []byte, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	fullPath := "/trade-api/v2" + path
	ts, sig, err := k.sign("GET", fullPath)
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequest("GET", kalshiBase+path, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("KALSHI-ACCESS-KEY", k.keyID)
	req.Header.Set("KALSHI-ACCESS-TIMESTAMP", ts)
	req.Header.Set("KALSHI-ACCESS-SIGNATURE", sig)
	req.Header.Set("Accept", "application/json")
	resp, err := k.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return resp.StatusCode, body, err
}

func (k *Kalshi) Post(path string, body any) (int, []byte, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	fullPath := "/trade-api/v2" + path
	ts, sig, err := k.sign("POST", fullPath)
	if err != nil {
		return 0, nil, err
	}
	jb, err := json.Marshal(body)
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequest("POST", kalshiBase+path, bytes.NewReader(jb))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("KALSHI-ACCESS-KEY", k.keyID)
	req.Header.Set("KALSHI-ACCESS-TIMESTAMP", ts)
	req.Header.Set("KALSHI-ACCESS-SIGNATURE", sig)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := k.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	rb, err := io.ReadAll(resp.Body)
	return resp.StatusCode, rb, err
}


// Delete mirrors Get/Post for `DELETE /portfolio/orders/<order_id>`.
func (k *Kalshi) Delete(path string) (int, []byte, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	fullPath := "/trade-api/v2" + path
	ts, sig, err := k.sign("DELETE", fullPath)
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequest("DELETE", kalshiBase+path, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("KALSHI-ACCESS-KEY", k.keyID)
	req.Header.Set("KALSHI-ACCESS-TIMESTAMP", ts)
	req.Header.Set("KALSHI-ACCESS-SIGNATURE", sig)
	req.Header.Set("Accept", "application/json")
	resp, err := k.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	rb, err := io.ReadAll(resp.Body)
	return resp.StatusCode, rb, err
}
