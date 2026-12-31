package dest

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ragequitninja/unrest/internal/restic"
)

func TestSign(t *testing.T) {
	// AWS's own example of a signed GET.
	req, _ := http.NewRequest("GET", "https://examplebucket.s3.amazonaws.com/test.txt", nil)
	req.Header.Set("Range", "bytes=0-9")
	sign(req, nil, "AKIAIOSFODNN7EXAMPLE", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", "us-east-1", time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC))
	want := "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request, SignedHeaders=host;range;x-amz-content-sha256;x-amz-date, Signature=f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"
	if got := req.Header.Get("Authorization"); got != want {
		t.Errorf("%s", got)
	}
	for addr, region := range map[string]string{
		"s3.eu-central-003.backblazeb2.com": "eu-central-003", "s3.eu-west-2.amazonaws.com": "eu-west-2",
		"abc.r2.cloudflarestorage.com": "auto", "minio.home:9000": "us-east-1",
	} {
		if got := regionOf(addr); got != region {
			t.Errorf("%s: %s", addr, got)
		}
	}
}

// fakeS3 is a bucket called b, answering access key "good" only.
type fakeS3 struct {
	mu      sync.Mutex
	objects map[string][]byte
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	refuse := func(status int, code string) {
		w.WriteHeader(status)
		_ = xml.NewEncoder(w).Encode(struct {
			XMLName xml.Name `xml:"Error"`
			Code    string
		}{Code: code})
	}
	if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=good/") {
		refuse(http.StatusForbidden, "InvalidAccessKeyId")
		return
	}
	bucket, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if bucket != "b" {
		refuse(http.StatusNotFound, "NoSuchBucket")
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case key == "" && r.URL.Query().Get("list-type") == "2":
		names := ""
		for k := range f.objects {
			if strings.HasPrefix(k, r.URL.Query().Get("prefix")) {
				names += "<Contents><Key>" + k + "</Key></Contents>"
			}
		}
		_, _ = fmt.Fprintf(w, "<ListBucketResult>%s<IsTruncated>false</IsTruncated></ListBucketResult>", names)
	case r.Method == "PUT":
		b, _ := io.ReadAll(r.Body)
		f.objects[key] = b
	case r.Method == "GET" && f.objects[key] != nil:
		_, _ = w.Write(f.objects[key])
	case r.Method == "DELETE":
		delete(f.objects, key)
		w.WriteHeader(http.StatusNoContent)
	default:
		refuse(http.StatusNotFound, "NoSuchKey")
	}
}

func TestS3OwnCertificate(t *testing.T) {
	f := &fakeS3{objects: map[string][]byte{"server/snapshots/1": {1}, "server/snapshots/2": {2}}}
	srv := httptest.NewTLSServer(f)
	defer srv.Close()
	addr := srv.Listener.Addr().String()
	w := newWorld(t)
	w.s.o.Dial = func(ctx context.Context, network, a string) (net.Conn, error) {
		if strings.HasPrefix(a, "nowhere.test:") {
			return nil, &net.DNSError{Err: "no such host", Name: "nowhere.test", IsNotFound: true}
		}
		return (&net.Dialer{}).DialContext(ctx, network, a)
	}
	ctx := context.Background()
	in := Input{Name: "MinIO", Kind: S3, S3: &S3Details{Provider: "other", Address: addr, Bucket: "b", Folder: "server", AccessKeyID: "good", SecretAccessKey: "secret", Connection: ConnOwn}}

	res, msgs, err := runWork(w.s.Test(TestInput{Destination: in}))
	fp := certFingerprint(srv.Certificate())
	if err != nil || res["trust"].(*Trust).Fingerprint != fp || res["trust"].(*Trust).Kind != "certificate" || len(msgs) != 1 || msgs[0] != "Connect to "+addr {
		t.Fatalf("%v %q %v", res, msgs, err)
	}
	if _, err := w.s.Create(ctx, NewInput{Input: in}); detail(err) != "Test it first, and trust its certificate." {
		t.Errorf("untrusted: %v", err)
	}

	in.S3.Fingerprint = strings.ToLower(strings.TrimPrefix(fp, "SHA256:"))
	res, msgs, err = runWork(w.s.Test(TestInput{Destination: in}))
	if err != nil || res["existing"] != false || len(msgs) != 4 || len(f.objects) != 2 {
		t.Fatalf("%v %q %v", res, msgs, err)
	}
	out, err := w.s.Create(ctx, NewInput{Input: in})
	if err != nil {
		t.Fatal(err)
	}
	id := out.Destination.ID
	if _, err := w.s.ConfirmKey(ctx, id, ""); err != nil {
		t.Fatal(err)
	}
	repo, _ := w.s.Repo(id)
	if repo.S3.CACert != w.s.certFile(id) || repo.S3.Endpoint != addr || out.Destination.S3.Fingerprint != fp {
		t.Errorf("%+v", repo.S3)
	}
	if fi, err := os.Stat(repo.S3.CACert); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("certificate: %v", err)
	}
	if res, _, err := runWork(w.s.TestSaved(id)); err != nil || res["existing"] != true || res["count"] != 2 {
		t.Errorf("saved: %v %v", res, err)
	}

	for name, c := range map[string]struct {
		change func(*S3Details)
		want   string
	}{
		"wrong key":     {func(d *S3Details) { d.AccessKeyID = "bad" }, "The access key was refused."},
		"no bucket":     {func(d *S3Details) { d.Bucket = "nope" }, "There's no bucket called nope."},
		"no address":    {func(d *S3Details) { d.Address = "nowhere.test:9000" }, "The address nowhere.test can't be found."},
		"another cert":  {func(d *S3Details) { d.Fingerprint = "SHA256:00" }, ""},
		"known roots":   {func(d *S3Details) { d.Connection = ConnHTTPS }, "The certificate of " + addr + " isn't from a known authority."},
		"not tls there": {func(d *S3Details) { d.Connection = ConnHTTP }, "The storage refused: Bad Request."},
	} {
		d := *in.S3
		c.change(&d)
		x := in
		x.S3 = &d
		res, _, err := runWork(w.s.Test(TestInput{Destination: x}))
		if detail(err) != c.want || c.want == "" && res["trust"] == nil {
			t.Errorf("%s: %v %v", name, res, err)
		}
	}

	// The restic side, with the extra options.
	in.ExtraOptions = "-o s3.connections=2"
	w.rs.Fail = func(op string, r restic.Repo) error {
		if r.Extra != "" {
			return &restic.Error{Op: op, Kind: restic.Failed, Message: "unknown option s3.connections"}
		}
		return nil
	}
	if _, msgs, err := runWork(w.s.Test(TestInput{Destination: in, ID: id})); detail(err) != "The extra options didn't work: unknown option s3.connections." ||
		msgs[3] != "Look for an existing backup, with the extra options" {
		t.Errorf("%q %v", msgs, err)
	}
}

// What restic made is removed, and what else is in the bucket stays.
func TestClearS3(t *testing.T) {
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	f := &fakeS3{objects: map[string][]byte{"t/config": nil, "t/keys/" + a: nil, "t/index/" + b: nil, "t/keys/mine": nil, "config": nil, "keys/" + a: nil}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	w := newWorld(t)
	w.s.recs = []*record{{ID: "s3", secret: "x", Input: Input{Name: "S3", Kind: S3, S3: &S3Details{
		Address: srv.Listener.Addr().String(), Bucket: "b", Folder: "t", AccessKeyID: "good", Connection: ConnHTTP,
	}}}}
	f.objects["t/locks/"+a] = nil
	if err := w.s.Clear(context.Background(), "s3"); err == nil || len(f.objects) != 7 {
		t.Errorf("in use: %v, %d left", err, len(f.objects))
	}
	delete(f.objects, "t/locks/"+a)
	if err := w.s.Clear(context.Background(), "s3"); err != nil {
		t.Fatal(err)
	}
	if got := slices.Sorted(maps.Keys(f.objects)); !slices.Equal(got, []string{"config", "keys/" + a, "t/keys/mine"}) {
		t.Errorf("left %q", got)
	}
}
