package s3

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The expected signatures come from the AWS documentation ("Signature Calculations for the
// Authorization Header" examples and the SigV4 test suite).
func TestSignatureVectors(t *testing.T) {
	const docSecret = "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"
	docTime := time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		name string
		in   signInput
		want string
	}{
		{"suite get-vanilla", signInput{
			Method: "GET", Path: "/", Headers: map[string]string{"host": "example.amazonaws.com", "x-amz-date": "20150830T123600Z"},
			Signed: []string{"host", "x-amz-date"}, PayloadHash: EmptySHA256,
			Time: time.Date(2015, 8, 30, 12, 36, 0, 0, time.UTC), Region: "us-east-1", Service: "service",
			AccessKey: "AKIDEXAMPLE", SecretKey: "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY",
		}, "5fa00fa31553b73ebf1942676e86291e8372ff2a2260956d9b8aae1d763fbf31"},
		{"s3 GET object with Range", signInput{
			Method: "GET", Path: "/test.txt", Headers: map[string]string{
				"host": "examplebucket.s3.amazonaws.com", "range": "bytes=0-9", "x-amz-content-sha256": EmptySHA256, "x-amz-date": "20130524T000000Z"},
			Signed: []string{"host", "range", "x-amz-content-sha256", "x-amz-date"}, PayloadHash: EmptySHA256,
			Time: docTime, Region: "us-east-1", Service: "s3", AccessKey: "AKIAIOSFODNN7EXAMPLE", SecretKey: docSecret,
		}, "f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"},
		{"s3 PUT object with special character", signInput{
			Method: "PUT", Path: "/" + uriEncode("test$file.text", true), Headers: map[string]string{
				"date": "Fri, 24 May 2013 00:00:00 GMT", "host": "examplebucket.s3.amazonaws.com",
				"x-amz-content-sha256": "44ce7dd67c959e0d3524ffac1771dfbba87d2b6b4b4e99e42034a8b803f8b072",
				"x-amz-date":           "20130524T000000Z", "x-amz-storage-class": "REDUCED_REDUNDANCY"},
			Signed:      []string{"date", "host", "x-amz-content-sha256", "x-amz-date", "x-amz-storage-class"},
			PayloadHash: "44ce7dd67c959e0d3524ffac1771dfbba87d2b6b4b4e99e42034a8b803f8b072",
			Time:        docTime, Region: "us-east-1", Service: "s3", AccessKey: "AKIAIOSFODNN7EXAMPLE", SecretKey: docSecret,
		}, "98ad721746da40c64f1a55b78f14c238d841ea1380cd77a1b5971af0ece108bd"},
		{"s3 GET bucket lifecycle", signInput{
			Method: "GET", Path: "/", Query: url.Values{"lifecycle": {""}}, Headers: map[string]string{
				"host": "examplebucket.s3.amazonaws.com", "x-amz-content-sha256": EmptySHA256, "x-amz-date": "20130524T000000Z"},
			Signed: []string{"host", "x-amz-content-sha256", "x-amz-date"}, PayloadHash: EmptySHA256,
			Time: docTime, Region: "us-east-1", Service: "s3", AccessKey: "AKIAIOSFODNN7EXAMPLE", SecretKey: docSecret,
		}, "fea454ca298b7da1c68078a5d1bdbfbbe0d65c699e0f91ac7a200a0136783543"},
		{"s3 list objects", signInput{
			Method: "GET", Path: "/", Query: url.Values{"max-keys": {"2"}, "prefix": {"J"}}, Headers: map[string]string{
				"host": "examplebucket.s3.amazonaws.com", "x-amz-content-sha256": EmptySHA256, "x-amz-date": "20130524T000000Z"},
			Signed: []string{"host", "x-amz-content-sha256", "x-amz-date"}, PayloadHash: EmptySHA256,
			Time: docTime, Region: "us-east-1", Service: "s3", AccessKey: "AKIAIOSFODNN7EXAMPLE", SecretKey: docSecret,
		}, "34b48302e7b5fa45bde8084f4b7868a86f0a534bc59db6670ed5711ef69dc6f7"},
	}
	for _, tc := range tests {
		got := authorization(tc.in)
		if !strings.HasSuffix(got, "Signature="+tc.want) {
			t.Errorf("%s: %s, quero assinatura %s", tc.name, got, tc.want)
		}
	}
}

func TestURIEncode(t *testing.T) {
	if got := uriEncode("a b/c$d~é", true); got != "a%20b/c%24d~%C3%A9" {
		t.Errorf("path: %q", got)
	}
	if got := uriEncode("a/b", false); got != "a%2Fb" {
		t.Errorf("query: %q", got)
	}
}

// fakeS3 is a path-style S3 that verifies every signature with the code under test and also with a
// fixed expectation of the access key, and stores objects in memory.
type fakeS3 struct {
	t        *testing.T
	secure   bool
	bucket   string
	mu       sync.Mutex
	objs     map[string][]byte
	mtimes   map[string]time.Time
	uploads  map[string]map[int][]byte
	parts    int
	puts     int
	badSig   int
	failKey  string // PUT of this key answers 500
	failPart int    // this part number answers 500
	hashes   []string
}

func newFake(t *testing.T) *fakeS3 {
	return &fakeS3{t: t, bucket: "bkt", objs: map[string][]byte{}, mtimes: map[string]time.Time{}, uploads: map[string]map[int][]byte{}}
}

func (f *fakeS3) verify(r *http.Request) bool {
	auth := r.Header.Get("Authorization")
	i := strings.Index(auth, "SignedHeaders=")
	if i < 0 {
		return false
	}
	rest := auth[i+len("SignedHeaders="):]
	signed := strings.Split(rest[:strings.Index(rest, ",")], ";")
	hdr := map[string]string{"host": r.Host}
	for _, h := range signed[1:] {
		hdr[h] = r.Header.Get(h)
	}
	stamp := r.Header.Get("x-amz-date")
	ts, err := time.Parse("20060102T150405Z", stamp)
	if err != nil {
		return false
	}
	want := authorization(signInput{
		Method: r.Method, Path: r.URL.EscapedPath(), Query: r.URL.Query(), Headers: hdr, Signed: signed,
		PayloadHash: r.Header.Get("x-amz-content-sha256"), Time: ts, Region: "eu-test-1", Service: "s3",
		AccessKey: "AKTEST", SecretKey: "segredo/de+teste",
	})
	return want == auth
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.verify(r) {
		f.badSig++
		w.WriteHeader(403)
		io.WriteString(w, `<Error><Code>SignatureDoesNotMatch</Code><Message>nope</Message></Error>`)
		return
	}
	body, _ := io.ReadAll(r.Body)
	ph := r.Header.Get("x-amz-content-sha256")
	f.hashes = append(f.hashes, ph)
	if ph != UnsignedPayload {
		sum := sha256.Sum256(body)
		if ph != hex.EncodeToString(sum[:]) {
			w.WriteHeader(400)
			io.WriteString(w, `<Error><Code>XAmzContentSHA256Mismatch</Code></Error>`)
			return
		}
	} else if f.secure == false {
		f.t.Errorf("UNSIGNED-PAYLOAD sobre http")
	}
	path := strings.TrimPrefix(r.URL.Path, "/"+f.bucket)
	key := strings.TrimPrefix(path, "/")
	q := r.URL.Query()
	switch {
	case r.Method == "GET" && key == "":
		f.list(w, q)
	case r.Method == "PUT" && q.Get("partNumber") != "":
		n, _ := strconv.Atoi(q.Get("partNumber"))
		up := f.uploads[q.Get("uploadId")]
		if up == nil || n == f.failPart {
			w.WriteHeader(500)
			return
		}
		up[n] = body
		f.parts++
		w.Header().Set("ETag", fmt.Sprintf(`"etag-%d"`, n))
	case r.Method == "PUT":
		if key == f.failKey {
			w.WriteHeader(500)
			io.WriteString(w, `<Error><Code>InternalError</Code><Message>falhou</Message></Error>`)
			return
		}
		f.objs[key], f.mtimes[key] = body, time.Now()
		f.puts++
	case r.Method == "POST" && q.Has("uploads"):
		id := "up" + strconv.Itoa(len(f.uploads)+1)
		f.uploads[id] = map[int][]byte{}
		fmt.Fprintf(w, `<InitiateMultipartUploadResult><UploadId>%s</UploadId></InitiateMultipartUploadResult>`, id)
	case r.Method == "POST" && q.Get("uploadId") != "":
		var req struct {
			Parts []struct {
				N    int    `xml:"PartNumber"`
				ETag string `xml:"ETag"`
			} `xml:"Part"`
		}
		if err := xml.Unmarshal(body, &req); err != nil {
			w.WriteHeader(400)
			return
		}
		up := f.uploads[q.Get("uploadId")]
		var all []byte
		for i, p := range req.Parts {
			if p.N != i+1 || p.ETag != fmt.Sprintf(`"etag-%d"`, p.N) {
				w.WriteHeader(400)
				io.WriteString(w, `<Error><Code>InvalidPart</Code></Error>`)
				return
			}
			all = append(all, up[p.N]...)
		}
		f.objs[key], f.mtimes[key] = all, time.Now()
		delete(f.uploads, q.Get("uploadId"))
		io.WriteString(w, `<CompleteMultipartUploadResult><Key>x</Key></CompleteMultipartUploadResult>`)
	case r.Method == "DELETE" && q.Get("uploadId") != "":
		delete(f.uploads, q.Get("uploadId"))
		w.WriteHeader(204)
	case r.Method == "DELETE":
		delete(f.objs, key)
		w.WriteHeader(204)
	case r.Method == "GET":
		b, ok := f.objs[key]
		if !ok {
			w.WriteHeader(404)
			io.WriteString(w, `<Error><Code>NoSuchKey</Code><Message>x</Message></Error>`)
			return
		}
		w.Write(b)
	default:
		w.WriteHeader(405)
	}
}

func (f *fakeS3) list(w http.ResponseWriter, q url.Values) {
	var keys []string
	for k := range f.objs {
		if strings.HasPrefix(k, q.Get("prefix")) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	start := 0
	if tok := q.Get("continuation-token"); tok != "" {
		start, _ = strconv.Atoi(tok)
	}
	pageSize := 2
	end := min(start+pageSize, len(keys))
	var b strings.Builder
	b.WriteString(`<ListBucketResult>`)
	for _, k := range keys[start:end] {
		fmt.Fprintf(&b, `<Contents><Key>%s</Key><Size>%d</Size><LastModified>%s</LastModified></Contents>`, k, len(f.objs[k]), f.mtimes[k].UTC().Format(time.RFC3339))
	}
	if end < len(keys) {
		fmt.Fprintf(&b, `<IsTruncated>true</IsTruncated><NextContinuationToken>%d</NextContinuationToken>`, end)
	} else {
		b.WriteString(`<IsTruncated>false</IsTruncated>`)
	}
	b.WriteString(`</ListBucketResult>`)
	io.WriteString(w, b.String())
}

func clientFor(t *testing.T, f *fakeS3, tls bool) *Client {
	t.Helper()
	var srv *httptest.Server
	if tls {
		srv = httptest.NewTLSServer(f)
		f.secure = true
	} else {
		srv = httptest.NewServer(f)
	}
	t.Cleanup(srv.Close)
	c, err := New(Config{Endpoint: srv.URL, Region: "eu-test-1", Bucket: f.bucket, AccessKey: "AKTEST", SecretKey: "segredo/de+teste", PathStyle: true})
	if err != nil {
		t.Fatal(err)
	}
	if tls {
		c.hc = srv.Client()
		c.hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	return c
}

func TestPutGetListDeleteHTTP(t *testing.T) {
	f := newFake(t)
	c := clientFor(t, f, false)
	ctx := context.Background()
	data := []byte("conteúdo do backup")
	if err := c.Put(ctx, "apps/web/a b.tar.gz", data); err != nil {
		t.Fatal(err)
	}
	if f.badSig != 0 {
		t.Fatal("assinatura rejeitada")
	}
	if got := f.objs["apps/web/a b.tar.gz"]; !bytes.Equal(got, data) {
		t.Fatalf("armazenado: %q", got)
	}
	// Over plain http the body hash is real, never UNSIGNED-PAYLOAD.
	for _, h := range f.hashes {
		if h == UnsignedPayload {
			t.Error("payload sem assinatura sobre http")
		}
	}
	rc, err := c.Get(ctx, "apps/web/a b.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(rc)
	rc.Close()
	if !bytes.Equal(got, data) {
		t.Errorf("Get: %q", got)
	}
	dst := filepath.Join(t.TempDir(), "x.tar.gz")
	if err := c.GetFile(ctx, "apps/web/a b.tar.gz", dst); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dst); !bytes.Equal(b, data) {
		t.Errorf("GetFile: %q", b)
	}
	if _, err := os.Stat(dst + ".tmp"); err == nil {
		t.Error("sobrou o .tmp")
	}
	if err := c.Delete(ctx, "apps/web/a b.tar.gz"); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(ctx, "apps/web/nao-existe"); err != nil {
		t.Errorf("apagar objeto ausente: %v", err)
	}
	if _, err := c.Get(ctx, "apps/web/nao-existe"); err == nil || !strings.Contains(err.Error(), "NoSuchKey") {
		t.Errorf("Get ausente: %v", err)
	}
}

func TestUnsignedPayloadOverHTTPS(t *testing.T) {
	f := newFake(t)
	c := clientFor(t, f, true)
	if err := c.Put(context.Background(), "k", []byte("x")); err != nil {
		t.Fatal(err)
	}
	if len(f.hashes) != 1 || f.hashes[0] != UnsignedPayload {
		t.Errorf("hashes: %v", f.hashes)
	}
}

func TestListPaginatesAndSorts(t *testing.T) {
	f := newFake(t)
	c := clientFor(t, f, false)
	base := time.Now().Add(-time.Hour)
	for i, k := range []string{"p/e", "p/c", "p/a", "p/d", "p/b", "q/z"} {
		f.objs[k], f.mtimes[k] = []byte("x"), base.Add(time.Duration(i)*time.Minute)
	}
	objs, err := c.List(context.Background(), "p/")
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, o := range objs {
		keys = append(keys, o.Key)
	}
	// oldest first: e, c, a, d, b
	if strings.Join(keys, ",") != "p/e,p/c,p/a,p/d,p/b" {
		t.Errorf("lista: %v", keys)
	}
}

func TestMultipartAssembly(t *testing.T) {
	oldT, oldP := multipartThreshold, partSize
	multipartThreshold, partSize = 10, 4
	defer func() { multipartThreshold, partSize = oldT, oldP }()

	f := newFake(t)
	c := clientFor(t, f, false)
	data := []byte("0123456789abcdefghij!") // 21 bytes -> 6 parts of 4
	path := filepath.Join(t.TempDir(), "big.bin")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := c.PutFile(context.Background(), "big/obj", path); err != nil {
		t.Fatal(err)
	}
	if f.badSig != 0 {
		t.Fatal("assinatura rejeitada")
	}
	if f.parts != 6 || !bytes.Equal(f.objs["big/obj"], data) || len(f.uploads) != 0 {
		t.Fatalf("partes=%d obj=%q pendentes=%d", f.parts, f.objs["big/obj"], len(f.uploads))
	}
}

func TestMultipartAbortOnFailure(t *testing.T) {
	oldT, oldP := multipartThreshold, partSize
	multipartThreshold, partSize = 4, 4
	defer func() { multipartThreshold, partSize = oldT, oldP }()

	f := newFake(t)
	f.failPart = 2
	c := clientFor(t, f, false)
	path := filepath.Join(t.TempDir(), "big.bin")
	os.WriteFile(path, []byte("0123456789"), 0o600)
	if err := c.PutFile(context.Background(), "big/obj", path); err == nil {
		t.Fatal("esperava erro")
	}
	// The failed upload was aborted: nothing half-finished is left on the server.
	if len(f.uploads) != 0 || len(f.objs) != 0 {
		t.Errorf("envio pendente: %v %v", f.uploads, f.objs)
	}
}

func TestErrorHasNoCredentials(t *testing.T) {
	f := newFake(t)
	f.failKey = "boom"
	c := clientFor(t, f, false)
	err := c.Put(context.Background(), "boom", []byte("x"))
	if err == nil {
		t.Fatal("esperava erro")
	}
	if !strings.Contains(err.Error(), "InternalError") || !strings.Contains(err.Error(), "500") {
		t.Errorf("erro: %v", err)
	}
	for _, secret := range []string{"segredo/de+teste", "AKTEST"} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("erro vaza %q: %v", secret, err)
		}
	}
	// A wrong secret is rejected by the server and reported without echoing it.
	c.cfg.SecretKey = "errado"
	err = c.Put(context.Background(), "k", []byte("x"))
	if err == nil || !strings.Contains(err.Error(), "SignatureDoesNotMatch") || strings.Contains(err.Error(), "errado") {
		t.Errorf("segredo errado: %v", err)
	}
}

func TestCheck(t *testing.T) {
	f := newFake(t)
	c := clientFor(t, f, false)
	if err := c.Check(context.Background(), "brpanel/"); err != nil {
		t.Fatal(err)
	}
	if len(f.objs) != 0 {
		t.Errorf("sobrou o objeto de teste: %v", f.objs)
	}
}

func TestVirtualHostStyle(t *testing.T) {
	c, err := New(Config{Endpoint: "https://s3.example.com", Region: "us-east-1", Bucket: "meu-bucket", AccessKey: "a", SecretKey: "b"})
	if err != nil {
		t.Fatal(err)
	}
	if host, p := c.target("a b/c"); host != "meu-bucket.s3.example.com" || p != "/a%20b/c" {
		t.Errorf("virtual-host: %s %s", host, p)
	}
	c.cfg.PathStyle = true
	if host, p := c.target("a b/c"); host != "s3.example.com" || p != "/meu-bucket/a%20b/c" {
		t.Errorf("path-style: %s %s", host, p)
	}
	if _, p := c.target(""); p != "/meu-bucket/" {
		t.Errorf("bucket: %s", p)
	}
}

func TestConfigValidation(t *testing.T) {
	ok := Config{Endpoint: "https://s3.example.com", Region: "us-east-1", Bucket: "bucket-1", AccessKey: "AK", SecretKey: "SK"}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := map[string]func(*Config){
		"endpoint ftp":         func(c *Config) { c.Endpoint = "ftp://x" },
		"endpoint com caminho": func(c *Config) { c.Endpoint = "https://x.com/a" },
		"endpoint com usuário": func(c *Config) { c.Endpoint = "https://u:p@x.com" },
		"endpoint vazio":       func(c *Config) { c.Endpoint = "" },
		"região":               func(c *Config) { c.Region = "Us East" },
		"bucket":               func(c *Config) { c.Bucket = "../x" },
		"chave vazia":          func(c *Config) { c.AccessKey = "" },
		"segredo com espaço":   func(c *Config) { c.SecretKey = "a b" },
	}
	for name, mut := range bad {
		c := ok
		mut(&c)
		if c.Validate() == nil {
			t.Errorf("%s: deveria falhar", name)
		}
	}
}

func TestRedirectIsNotFollowed(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("o redirecionamento foi seguido")
	}))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	c, _ := New(Config{Endpoint: srv.URL, Region: "us-east-1", Bucket: "bkt", AccessKey: "a", SecretKey: "b", PathStyle: true})
	if err := c.Put(context.Background(), "k", []byte("x")); err == nil {
		t.Error("esperava erro no redirecionamento")
	}
}

func TestKeyValidation(t *testing.T) {
	c, _ := New(Config{Endpoint: "https://s3.example.com", Region: "us-east-1", Bucket: "bkt", AccessKey: "a", SecretKey: "b"})
	for _, k := range []string{"", "/abs", "a\nb"} {
		if err := c.Put(context.Background(), k, nil); err == nil {
			t.Errorf("chave %q aceita", k)
		}
	}
}
