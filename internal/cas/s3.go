package cas

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/universal-recovery-engine/ure/internal/config"
	"github.com/universal-recovery-engine/ure/internal/crypto"
	uerr "github.com/universal-recovery-engine/ure/internal/errors"
)

// S3Store implements ObjectStore against any S3-compatible endpoint using pure-Go AWS Signature V4.
// Supports AWS S3, MinIO, Cloudflare R2, Ceph RGW, and S3 Object Lock headers.
type S3Store struct {
	cfg        config.S3Config
	codec      *Codec
	httpClient *http.Client
	nowFunc    func() time.Time
}

func NewS3Store(cfg config.S3Config, codec *Codec) (*S3Store, error) {
	if cfg.Endpoint == "" {
		return nil, uerr.InvalidInput("S3 endpoint is required")
	}
	if cfg.Bucket == "" {
		return nil, uerr.InvalidInput("S3 bucket is required")
	}
	if cfg.Region == "" {
		cfg.Region = "us-east-1"
	}
	if cfg.ObjectLockMode != "" && cfg.ObjectLockMode != "GOVERNANCE" && cfg.ObjectLockMode != "COMPLIANCE" {
		return nil, uerr.InvalidInputf("invalid S3 object_lock_mode %q (must be GOVERNANCE or COMPLIANCE)", cfg.ObjectLockMode)
	}
	return &S3Store{
		cfg:   cfg,
		codec: codec,
		httpClient: &http.Client{
			Timeout: 60 * time.Second,
		},
		nowFunc: func() time.Time { return time.Now().UTC() },
	}, nil
}

func (s *S3Store) objectKey(digest string) (string, error) {
	algo, hexStr, err := crypto.ParseDigest(digest)
	if err != nil {
		return "", err
	}
	prefix := strings.Trim(s.cfg.Prefix, "/")
	key := fmt.Sprintf("objects/%s/%s/%s/%s", algo, hexStr[0:2], hexStr[2:4], hexStr)
	if prefix != "" {
		return prefix + "/" + key, nil
	}
	return key, nil
}

func (s *S3Store) keyToDigest(key string) (string, bool) {
	prefix := strings.Trim(s.cfg.Prefix, "/")
	if prefix != "" {
		key = strings.TrimPrefix(key, prefix+"/")
	}
	key = strings.TrimPrefix(key, "objects/")
	parts := strings.Split(key, "/")
	if len(parts) != 4 {
		return "", false
	}
	candidate := parts[0] + ":" + parts[3]
	if _, _, err := crypto.ParseDigest(candidate); err != nil {
		return "", false
	}
	return candidate, true
}

func (s *S3Store) buildURL(key string, query url.Values) (*url.URL, error) {
	ep := strings.TrimRight(s.cfg.Endpoint, "/")
	u, err := url.Parse(ep)
	if err != nil {
		return nil, uerr.InvalidInputf("invalid S3 endpoint %q: %v", s.cfg.Endpoint, err)
	}
	basePath := strings.TrimRight(u.Path, "/")
	if s.cfg.ForcePathStyle || isIPOrLocal(u.Hostname()) {
		u.Path = basePath + "/" + s.cfg.Bucket
		if key != "" {
			u.Path += "/" + strings.TrimLeft(key, "/")
		}
	} else {
		u.Host = s.cfg.Bucket + "." + u.Host
		u.Path = basePath
		if key != "" {
			u.Path += "/" + strings.TrimLeft(key, "/")
		}
	}
	if u.Path == "" {
		u.Path = "/"
	}
	if len(query) > 0 {
		u.RawQuery = query.Encode()
	}
	return u, nil
}

func isIPOrLocal(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1" || strings.Contains(host, "127.0.0.1")
}

func (s *S3Store) PutChunk(ctx context.Context, digest string, plaintext []byte) (int64, bool, error) {
	if err := crypto.VerifyDigest(digest, plaintext); err != nil {
		return 0, false, err
	}
	exists, err := s.HasChunk(ctx, digest)
	if err != nil {
		return 0, false, err
	}
	encoded, err := s.codec.Encode(digest, plaintext)
	if err != nil {
		return 0, false, err
	}
	if exists {
		// Not downloaded again to re-check it: the object store guards its own data, unlike a local disk.
		return int64(len(encoded)), true, nil
	}
	key, err := s.objectKey(digest)
	if err != nil {
		return 0, false, err
	}
	u, err := s.buildURL(key, nil)
	if err != nil {
		return 0, false, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u.String(), bytes.NewReader(encoded))
	if err != nil {
		return 0, false, uerr.IO("build S3 PUT request", err)
	}
	req.ContentLength = int64(len(encoded))
	req.Header.Set("Content-Type", "application/octet-stream")

	if s.cfg.ObjectLockMode != "" {
		hours := s.cfg.ObjectLockRetainHours
		if hours <= 0 {
			hours = 24
		}
		retainUntil := s.nowFunc().Add(time.Duration(hours) * time.Hour).Format(time.RFC3339)
		req.Header.Set("x-amz-object-lock-mode", s.cfg.ObjectLockMode)
		req.Header.Set("x-amz-object-lock-retain-until-date", retainUntil)
		md5Sum := md5.Sum(encoded)
		req.Header.Set("Content-MD5", base64.StdEncoding.EncodeToString(md5Sum[:]))
	}

	s.signRequest(req, encoded)
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return 0, false, uerr.IO("S3 PUT "+digest, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return 0, false, uerr.IO(fmt.Sprintf("S3 PUT %s returned HTTP %d: %s", digest, resp.StatusCode, string(body)), nil)
	}
	return int64(len(encoded)), false, nil
}

type s3Retention struct {
	XMLName         xml.Name `xml:"Retention"`
	Mode            string   `xml:"Mode"`
	RetainUntilDate string   `xml:"RetainUntilDate"`
}

// SetRetention extends the Object Lock of a chunk to retainUntil, never shortening an existing lock.
// The configured object_lock_mode applies. Without one the bucket is not assumed to support Object Lock,
// and the WORM period is enforced by URE's own metadata only.
func (s *S3Store) SetRetention(ctx context.Context, digest string, retainUntil time.Time, _ string) error {
	if s.cfg.ObjectLockMode == "" {
		return nil
	}
	key, err := s.objectKey(digest)
	if err != nil {
		return err
	}
	u, err := s.buildURL(key, url.Values{"retention": {""}})
	if err != nil {
		return err
	}
	send := func(method string, body []byte) (int, []byte, error) {
		req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
		if err != nil {
			return 0, nil, uerr.IO("build S3 retention request", err)
		}
		if body != nil {
			sum := md5.Sum(body)
			req.Header.Set("Content-MD5", base64.StdEncoding.EncodeToString(sum[:]))
			req.Header.Set("Content-Type", "application/xml")
		}
		s.signRequest(req, body)
		resp, err := s.httpClient.Do(req)
		if err != nil {
			return 0, nil, uerr.IO("S3 retention "+digest, err)
		}
		defer resp.Body.Close()
		out, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return resp.StatusCode, out, err
	}

	// Chunks are shared between checkpoints, so another one may already hold a longer lock.
	status, out, err := send(http.MethodGet, nil)
	if err != nil {
		return err
	}
	if status == http.StatusOK {
		var cur s3Retention
		if xml.Unmarshal(out, &cur) == nil {
			if t, perr := time.Parse(time.RFC3339, cur.RetainUntilDate); perr == nil && !t.Before(retainUntil.Truncate(time.Second)) {
				return nil
			}
		}
	}
	body, err := xml.Marshal(s3Retention{Mode: s.cfg.ObjectLockMode, RetainUntilDate: retainUntil.UTC().Format(time.RFC3339)})
	if err != nil {
		return uerr.Internal("marshal S3 retention", err)
	}
	status, out, err = send(http.MethodPut, body)
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return uerr.IO(fmt.Sprintf("S3 retention for %s returned HTTP %d: %s", digest, status, out), nil)
	}
	return nil
}

func (s *S3Store) GetChunk(ctx context.Context, digest string) ([]byte, error) {
	key, err := s.objectKey(digest)
	if err != nil {
		return nil, err
	}
	u, err := s.buildURL(key, nil)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, uerr.IO("build S3 GET request", err)
	}
	s.signRequest(req, nil)
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, uerr.IO("S3 GET "+digest, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, uerr.Integrity("missing S3 CAS chunk "+digest, nil)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, uerr.IO(fmt.Sprintf("S3 GET %s returned HTTP %d: %s", digest, resp.StatusCode, string(body)), nil)
	}
	stored, err := io.ReadAll(io.LimitReader(resp.Body, maxChunkSize+1024*1024))
	if err != nil {
		return nil, uerr.IO("read S3 GET body "+digest, err)
	}
	return s.codec.Decode(digest, stored)
}

func (s *S3Store) HasChunk(ctx context.Context, digest string) (bool, error) {
	key, err := s.objectKey(digest)
	if err != nil {
		return false, err
	}
	u, err := s.buildURL(key, nil)
	if err != nil {
		return false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, u.String(), nil)
	if err != nil {
		return false, uerr.IO("build S3 HEAD request", err)
	}
	s.signRequest(req, nil)
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return false, uerr.IO("S3 HEAD "+digest, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return false, nil
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return true, nil
	}
	return false, uerr.IO(fmt.Sprintf("S3 HEAD %s returned HTTP %d", digest, resp.StatusCode), nil)
}

func (s *S3Store) DeleteChunk(ctx context.Context, digest string) error {
	key, err := s.objectKey(digest)
	if err != nil {
		return err
	}
	u, err := s.buildURL(key, nil)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, u.String(), nil)
	if err != nil {
		return uerr.IO("build S3 DELETE request", err)
	}
	s.signRequest(req, nil)
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return uerr.IO("S3 DELETE "+digest, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || (resp.StatusCode >= 200 && resp.StatusCode < 300) {
		return nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return uerr.IO(fmt.Sprintf("S3 DELETE %s returned HTTP %d: %s", digest, resp.StatusCode, string(body)), nil)
}

type listBucketResultV2 struct {
	XMLName               xml.Name `xml:"ListBucketResult"`
	IsTruncated           bool     `xml:"IsTruncated"`
	NextContinuationToken string   `xml:"NextContinuationToken"`
	Contents              []struct {
		Key string `xml:"Key"`
	} `xml:"Contents"`
}

func (s *S3Store) ListChunks(ctx context.Context) ([]string, error) {
	prefix := "objects/"
	if p := strings.Trim(s.cfg.Prefix, "/"); p != "" {
		prefix = p + "/objects/"
	}
	var digests []string
	token := ""
	for {
		q := url.Values{}
		q.Set("list-type", "2")
		q.Set("prefix", prefix)
		if token != "" {
			q.Set("continuation-token", token)
		}
		u, err := s.buildURL("", q)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, uerr.IO("build S3 ListObjectsV2 request", err)
		}
		s.signRequest(req, nil)
		resp, err := s.httpClient.Do(req)
		if err != nil {
			return nil, uerr.IO("S3 ListObjectsV2", err)
		}
		body, rerr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if rerr != nil {
			return nil, uerr.IO("read S3 ListObjectsV2 response", rerr)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, uerr.IO(fmt.Sprintf("S3 ListObjectsV2 returned HTTP %d: %s", resp.StatusCode, string(body)), nil)
		}
		var result listBucketResultV2
		if err := xml.Unmarshal(body, &result); err != nil {
			return nil, uerr.IO("parse S3 ListObjectsV2 XML", err)
		}
		for _, obj := range result.Contents {
			if d, ok := s.keyToDigest(obj.Key); ok {
				digests = append(digests, d)
			}
		}
		if !result.IsTruncated || result.NextContinuationToken == "" {
			break
		}
		token = result.NextContinuationToken
	}
	sort.Strings(digests)
	return digests, nil
}

func (s *S3Store) Close() error {
	if s.codec != nil {
		s.codec.Close()
	}
	return nil
}

// signRequest applies AWS Signature Version 4 (AWS4-HMAC-SHA256).
func (s *S3Store) signRequest(req *http.Request, payload []byte) {
	now := s.nowFunc()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")

	payloadSum := sha256.Sum256(payload)
	payloadHash := hex.EncodeToString(payloadSum[:])

	req.Header.Set("x-amz-date", amzDate)
	req.Header.Set("x-amz-content-sha256", payloadHash)
	if s.cfg.SessionToken != "" {
		req.Header.Set("x-amz-security-token", s.cfg.SessionToken)
	}
	if req.Host == "" {
		req.Host = req.URL.Host
	}

	// Build canonical headers (lowercase, sorted).
	hdrMap := map[string]string{
		"host": req.Host,
	}
	for k, vals := range req.Header {
		lk := strings.ToLower(k)
		if lk == "content-type" || lk == "content-md5" || strings.HasPrefix(lk, "x-amz-") {
			trimmed := make([]string, len(vals))
			for i, v := range vals {
				trimmed[i] = strings.Join(strings.Fields(strings.TrimSpace(v)), " ")
			}
			hdrMap[lk] = strings.Join(trimmed, ",")
		}
	}
	keys := make([]string, 0, len(hdrMap))
	for k := range hdrMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var canonHeaders strings.Builder
	for _, k := range keys {
		canonHeaders.WriteString(k)
		canonHeaders.WriteByte(':')
		canonHeaders.WriteString(hdrMap[k])
		canonHeaders.WriteByte('\n')
	}
	signedHeaders := strings.Join(keys, ";")

	// Canonical URI encoding per AWS SigV4 (encode path segments, preserve '/').
	canonURI := awsEncodePath(req.URL.EscapedPath())
	if canonURI == "" {
		canonURI = "/"
	}

	// Canonical query string sorted by key then value.
	q := req.URL.Query()
	qKeys := make([]string, 0, len(q))
	for k := range q {
		qKeys = append(qKeys, k)
	}
	sort.Strings(qKeys)
	var qPairs []string
	for _, k := range qKeys {
		vals := append([]string(nil), q[k]...)
		sort.Strings(vals)
		ek := awsPercentEncode(k)
		for _, v := range vals {
			qPairs = append(qPairs, ek+"="+awsPercentEncode(v))
		}
	}
	canonQuery := strings.Join(qPairs, "&")

	canonReq := strings.Join([]string{
		req.Method,
		canonURI,
		canonQuery,
		canonHeaders.String(),
		signedHeaders,
		payloadHash,
	}, "\n")

	canonReqHash := crypto.SHA256Hex([]byte(canonReq))
	scope := fmt.Sprintf("%s/%s/s3/aws4_request", dateStamp, s.cfg.Region)
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		canonReqHash,
	}, "\n")

	kDate := hmacSHA256([]byte("AWS4"+s.cfg.SecretAccessKey), dateStamp)
	kRegion := hmacSHA256(kDate, s.cfg.Region)
	kService := hmacSHA256(kRegion, "s3")
	kSigning := hmacSHA256(kService, "aws4_request")
	signature := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))

	authHeader := fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		s.cfg.AccessKeyID, scope, signedHeaders, signature)
	req.Header.Set("Authorization", authHeader)
}

func hmacSHA256(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(data))
	return h.Sum(nil)
}

func awsEncodePath(p string) string {
	unescaped, err := url.PathUnescape(p)
	if err != nil {
		unescaped = p
	}
	segs := strings.Split(unescaped, "/")
	for i, seg := range segs {
		segs[i] = awsPercentEncode(seg)
	}
	return strings.Join(segs, "/")
}

func awsPercentEncode(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}
