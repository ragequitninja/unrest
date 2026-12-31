package dest

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/ragequitninja/unrest/internal/restic"
)

// s3Client makes path-style requests signed with AWS's version 4, for what
// restic can't do: write a test's file and take it away again, and delete
// what is stored.
type s3Client struct {
	http           *http.Client
	scheme         string
	d              *S3Details
	access, secret string
	region         string
	now            func() time.Time
}

func (s *Store) s3Client(d *S3Details, secret string, roots *x509.CertPool) *s3Client {
	scheme := "https"
	if d.Connection == ConnHTTP {
		scheme = "http"
	}
	tr := &http.Transport{
		DialContext:     s.o.Dial,
		TLSClientConfig: &tls.Config{RootCAs: roots},
	}
	region := d.Region
	if region == "" {
		region = regionOf(d.Address)
	}
	return &s3Client{
		http:   &http.Client{Transport: tr, Timeout: time.Minute},
		scheme: scheme, d: d, access: d.AccessKeyID, secret: secret, region: region, now: s.o.Now,
	}
}

// regionOf reads the region from the provider's address, where the named
// ones carry it: s3.eu-central-003.backblazeb2.com.
func regionOf(addr string) string {
	host, _, _ := strings.Cut(addr, ":")
	if strings.HasSuffix(host, ".r2.cloudflarestorage.com") {
		return "auto"
	}
	if l := strings.Split(host, "."); len(l) >= 4 && l[0] == "s3" {
		return l[1]
	}
	return "us-east-1"
}

// s3Response is what S3 answers with when it refuses.
type s3Response struct {
	status  int
	Code    string `xml:"Code"`
	Message string `xml:"Message"`
	Region  string `xml:"Region"`
}

func (e *s3Response) Error() string {
	return fmt.Sprintf("s3: %d %s: %s", e.status, e.Code, e.Message)
}

// do makes one request for key in the bucket, and follows S3 once to the
// region it names.
func (c *s3Client) do(ctx context.Context, method, key string, query url.Values, body []byte) ([]byte, error) {
	b, err := c.once(ctx, method, key, query, body)
	var r *s3Response
	if errors.As(err, &r) && r.Region != "" && r.Region != c.region {
		c.region = r.Region
		return c.once(ctx, method, key, query, body)
	}
	return b, err
}

func (c *s3Client) once(ctx context.Context, method, key string, query url.Values, body []byte) ([]byte, error) {
	p := "/" + escape(c.d.Bucket, false)
	if key != "" {
		p += "/" + escape(key, true)
	}
	u := c.scheme + "://" + c.d.Address + p
	if len(query) > 0 {
		u += "?" + canonicalQuery(query)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	sign(req, body, c.access, c.secret, c.region, c.now())
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		r := &s3Response{status: resp.StatusCode}
		_ = xml.Unmarshal(out, r)
		if r.Region == "" {
			r.Region = resp.Header.Get("X-Amz-Bucket-Region")
		}
		return nil, r
	}
	return out, nil
}

// prefix is what the names of the objects in d's folder begin with.
func (d *S3Details) prefix() string {
	if d.Folder == "" {
		return ""
	}
	return d.Folder + "/"
}

// keys names the objects the bucket holds under prefix.
func (c *s3Client) keys(ctx context.Context, prefix string) ([]string, error) {
	var out []string
	token := ""
	for {
		q := url.Values{"list-type": {"2"}, "prefix": {prefix}}
		if token != "" {
			q.Set("continuation-token", token)
		}
		b, err := c.do(ctx, http.MethodGet, "", q, nil)
		if err != nil {
			return nil, err
		}
		var l struct {
			Contents              []struct{ Key string }
			IsTruncated           bool
			NextContinuationToken string
		}
		if err := xml.Unmarshal(b, &l); err != nil {
			return nil, fmt.Errorf("s3: a listing: %w", err)
		}
		for _, o := range l.Contents {
			out = append(out, o.Key)
		}
		if !l.IsTruncated || l.NextContinuationToken == "" {
			return out, nil
		}
		token = l.NextContinuationToken
	}
}

// sign adds AWS's version 4 signature to req, signing its host and every
// header set on it.
func sign(req *http.Request, body []byte, access, secret, region string, now time.Time) {
	now = now.UTC()
	amzDate := now.Format("20060102T150405Z")
	day := now.Format("20060102")
	sum := sha256.Sum256(body)
	payload := hex.EncodeToString(sum[:])
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payload)

	headers := map[string]string{"host": req.URL.Host}
	for k, v := range req.Header {
		headers[strings.ToLower(k)] = strings.TrimSpace(strings.Join(v, ","))
	}
	names := make([]string, 0, len(headers))
	for k := range headers {
		names = append(names, k)
	}
	slices.Sort(names)
	var canon strings.Builder
	for _, k := range names {
		canon.WriteString(k + ":" + headers[k] + "\n")
	}
	signed := strings.Join(names, ";")
	request := strings.Join([]string{
		req.Method, req.URL.EscapedPath(), canonicalQuery(req.URL.Query()), canon.String(), signed, payload,
	}, "\n")
	scope := day + "/" + region + "/s3/aws4_request"
	rsum := sha256.Sum256([]byte(request))
	toSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + hex.EncodeToString(rsum[:])
	key := []byte("AWS4" + secret)
	for _, part := range []string{day, region, "s3", "aws4_request"} {
		key = mac(key, part)
	}
	req.Header.Set("Authorization", fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		access, scope, signed, hex.EncodeToString(mac(key, toSign))))
}

func mac(key []byte, s string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(s))
	return h.Sum(nil)
}

func canonicalQuery(q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var parts []string
	for _, k := range keys {
		for _, v := range q[k] {
			parts = append(parts, escape(k, false)+"="+escape(v, false))
		}
	}
	return strings.Join(parts, "&")
}

// escape encodes s as AWS signs it: every byte but letters, digits and
// -._~ as %XX, and the slashes too unless keepSlash.
func escape(s string, keepSlash bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', strings.IndexByte("-._~", c) >= 0:
			b.WriteByte(c)
		case c == '/' && keepSlash:
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// presented returns the certificates a TLS server shows, without judging
// them.
func (s *Store) presented(ctx context.Context, addr string) ([]*x509.Certificate, error) {
	if rem := s.o.Remote; rem != nil {
		return []*x509.Certificate{rem.Cert}, rem.Fail(addr)
	}
	conn, err := s.o.Dial(ctx, "tcp", withPort(addr, "443"))
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	host, _, _ := strings.Cut(addr, ":")
	tc := tls.Client(conn, &tls.Config{ServerName: host, InsecureSkipVerify: true})
	_ = tc.SetDeadline(time.Now().Add(20 * time.Second))
	if err := tc.HandshakeContext(ctx); err != nil {
		return nil, err
	}
	return tc.ConnectionState().PeerCertificates, nil
}

// dialS3 connects to S3 storage the way restic will: TCP for HTTP, and TLS
// trusting roots, or the system's authorities when roots is nil.
func (s *Store) dialS3(ctx context.Context, d *S3Details, roots *x509.CertPool) error {
	port := "443"
	if d.Connection == ConnHTTP {
		port = "80"
	}
	conn, err := s.o.Dial(ctx, "tcp", withPort(d.Address, port))
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if d.Connection == ConnHTTP {
		return nil
	}
	host, _, _ := strings.Cut(d.Address, ":")
	tc := tls.Client(conn, &tls.Config{ServerName: host, RootCAs: roots})
	_ = tc.SetDeadline(time.Now().Add(20 * time.Second))
	err = tc.HandshakeContext(ctx)
	var hostErr x509.HostnameError
	var invalid x509.CertificateInvalidError
	switch {
	case errors.As(err, &hostErr):
		return failed("the certificate of "+d.Address+" is made for another address", err)
	case errors.As(err, &invalid) && invalid.Reason == x509.Expired:
		return failed("the certificate of "+d.Address+" has expired", err)
	}
	return err
}

func withPort(addr, port string) string {
	if _, _, err := net.SplitHostPort(addr); err == nil {
		return addr
	}
	return net.JoinHostPort(addr, port)
}

// certFingerprint is how the owner is shown a certificate:
// SHA256:7B:1E:94:….
func certFingerprint(c *x509.Certificate) string {
	sum := sha256.Sum256(c.Raw)
	h := strings.ToUpper(hex.EncodeToString(sum[:]))
	parts := make([]string, 0, len(sum))
	for i := 0; i < len(h); i += 2 {
		parts = append(parts, h[i:i+2])
	}
	return "SHA256:" + strings.Join(parts, ":")
}

// sameFingerprint compares two certificate fingerprints however they are
// written.
func sameFingerprint(a, b string) bool {
	norm := func(s string) string {
		s = strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(s)), "SHA256:")
		return strings.NewReplacer(":", "", " ", "").Replace(s)
	}
	return a != "" && norm(a) == norm(b)
}

// s3Why words an S3 answer for the owner.
func s3Why(d *S3Details, err error, writing bool) error {
	var r *s3Response
	if !errors.As(err, &r) {
		return err
	}
	switch {
	case r.Code == "NoSuchBucket":
		return failed("there's no bucket called "+d.Bucket, err)
	case r.Code == "InvalidAccessKeyId" || r.Code == "SignatureDoesNotMatch" || r.status == http.StatusUnauthorized:
		return &reachError{reason: restic.Auth, err: err}
	case r.status == http.StatusForbidden && writing:
		return failed("the access key can't write to "+d.Bucket, err)
	case r.status == http.StatusForbidden:
		return failed("the access key can't open "+d.Bucket, err)
	}
	msg := r.Message
	if msg == "" {
		msg = http.StatusText(r.status)
	}
	return failed("the storage refused: "+msg, err)
}
