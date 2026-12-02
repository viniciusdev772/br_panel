// Package s3 is a small client for S3-compatible object storage (AWS S3, MinIO, Backblaze B2,
// Cloudflare R2, Wasabi...): upload (single and multipart), list, download and delete, signed
// with AWS Signature Version 4 using only the standard library. It is a leaf package: nothing
// from the panel is imported, so deploy and dbengine receive it only as an injected function.
package s3

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Objects bigger than multipartThreshold go up in parts of partSize bytes. Variables so tests can
// shrink them; S3 allows at most 10000 parts, so partSize grows for huge files.
var (
	multipartThreshold int64 = 64 << 20
	partSize           int64 = 64 << 20
)

const (
	maxParts     = 10000
	maxListPages = 1000
	maxErrBody   = 8 << 10
)

// Config says where the bucket is and how to sign. PathStyle puts the bucket in the path
// (https://host/bucket/key, what MinIO and most self-hosted servers want); without it the bucket
// is a subdomain (https://bucket.host/key, what AWS S3 prefers).
type Config struct {
	Endpoint  string // https://s3.example.com or http://minio.internal:9000
	Region    string
	Bucket    string
	AccessKey string
	SecretKey string
	PathStyle bool
}

// Client talks to one bucket. It is safe for concurrent use.
type Client struct {
	cfg  Config
	base *url.URL
	hc   *http.Client
	now  func() time.Time
}

var (
	bucketRe = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	regionRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
)

// ValidateEndpoint checks an endpoint address: http or https, a host, nothing else.
func ValidateEndpoint(ep string) error {
	u, err := url.Parse(ep)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return errors.New("o endereço deve começar com https:// (ou http:// para um servidor na rede interna)")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return errors.New("o endereço deve ser só o servidor, sem usuário, caminho ou parâmetros")
	}
	return nil
}

// Validate checks the fields of a configuration without any network access.
func (c Config) Validate() error {
	if err := ValidateEndpoint(c.Endpoint); err != nil {
		return err
	}
	if !regionRe.MatchString(c.Region) {
		return errors.New("região inválida (ex.: us-east-1)")
	}
	if !bucketRe.MatchString(c.Bucket) {
		return errors.New("nome do bucket inválido")
	}
	if c.AccessKey == "" || c.SecretKey == "" || len(c.AccessKey) > 256 || len(c.SecretKey) > 256 ||
		strings.ContainsAny(c.AccessKey+c.SecretKey, "\r\n\t ") {
		return errors.New("chave de acesso ou segredo inválidos")
	}
	return nil
}

// New validates cfg and returns a client.
func New(cfg Config) (*Client, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	base, _ := url.Parse(cfg.Endpoint)
	hc := &http.Client{
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           (&net.Dialer{Timeout: 15 * time.Second}).DialContext,
			TLSHandshakeTimeout:   15 * time.Second,
			ResponseHeaderTimeout: 10 * time.Minute, // CompleteMultipartUpload of a big object is slow
			MaxIdleConnsPerHost:   2,
			IdleConnTimeout:       30 * time.Second,
		},
		// A redirect could carry the request (and the signature) to another host.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return &Client{cfg: cfg, base: base, hc: hc, now: time.Now}, nil
}

// Error is an answer of the server other than success. It never contains credentials.
type Error struct {
	Status  int
	Code    string
	Message string
}

func (e *Error) Error() string {
	s := "armazenamento S3: HTTP " + strconv.Itoa(e.Status)
	if e.Code != "" {
		s += " " + e.Code
	}
	if e.Message != "" {
		s += ": " + e.Message
	}
	return s
}

func asError(resp *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrBody))
	e := &Error{Status: resp.StatusCode}
	var x struct {
		Code    string `xml:"Code"`
		Message string `xml:"Message"`
	}
	if xml.Unmarshal(b, &x) == nil {
		e.Code, e.Message = x.Code, x.Message
	}
	if len(e.Message) > 200 {
		e.Message = e.Message[:200]
	}
	if e.Code == "" && e.Message == "" {
		e.Message = http.StatusText(resp.StatusCode)
	}
	return e
}

func (c *Client) secure() bool { return c.base.Scheme == "https" }

// target returns the host header and the encoded path for key ("" = the bucket itself).
func (c *Client) target(key string) (host, path string) {
	if c.cfg.PathStyle {
		p := "/" + c.cfg.Bucket + "/"
		if key != "" {
			p += uriEncode(key, true)
		}
		return c.base.Host, p
	}
	p := "/"
	if key != "" {
		p += uriEncode(key, true)
	}
	return c.cfg.Bucket + "." + c.base.Host, p
}

// do signs and sends one request. body may be nil. payloadHash is the x-amz-content-sha256 value
// (EmptySHA256 when there is no body). The response is returned open on success.
func (c *Client) do(ctx context.Context, method, key string, q url.Values, body io.Reader, size int64, payloadHash string) (*http.Response, error) {
	host, path := c.target(key)
	u := c.base.Scheme + "://" + host + path
	if len(q) > 0 {
		u += "?" + canonicalQuery(q)
	}
	var rb io.Reader = http.NoBody
	if body != nil && size > 0 {
		rb = io.NopCloser(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rb)
	if err != nil {
		return nil, err
	}
	req.ContentLength = size
	now := c.now().UTC()
	stamp := now.Format("20060102T150405Z")
	req.Header.Set("x-amz-date", stamp)
	req.Header.Set("x-amz-content-sha256", payloadHash)
	req.Header.Set("Authorization", authorization(signInput{
		Method: method, Path: path, Query: q,
		Headers: map[string]string{"host": host, "x-amz-content-sha256": payloadHash, "x-amz-date": stamp},
		Signed:  []string{"host", "x-amz-content-sha256", "x-amz-date"}, PayloadHash: payloadHash,
		Time: now, Region: c.cfg.Region, Service: "s3", AccessKey: c.cfg.AccessKey, SecretKey: c.cfg.SecretKey,
	}))
	resp, err := c.hc.Do(req)
	if err != nil {
		// url.Error repeats the URL, which is fine (no secret in it), but keep only the cause.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fmt.Errorf("armazenamento S3: %w", err)
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		return nil, asError(resp)
	}
	return resp, nil
}

func drain(resp *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
}

// payload returns the x-amz-content-sha256 for a body: unsigned over https, the real hash over
// http (the server then verifies the bytes, since nothing else protects them).
func (c *Client) payload(r io.Reader) (string, error) {
	if c.secure() {
		return UnsignedPayload, nil
	}
	h := sha256.New()
	if _, err := io.Copy(h, r); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Put uploads data under key.
func (c *Client) Put(ctx context.Context, key string, data []byte) error {
	return c.putAt(ctx, key, bytes.NewReader(data), int64(len(data)))
}

// PutFile uploads the file at path under key, in parts when it is big. The file is read twice over
// plain http (once to hash it), once over https.
func (c *Client) PutFile(ctx context.Context, key, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return errors.New("não é um arquivo comum: " + filepath.Base(path))
	}
	return c.putAt(ctx, key, f, fi.Size())
}

func (c *Client) putAt(ctx context.Context, key string, r io.ReaderAt, size int64) error {
	if err := checkKey(key); err != nil {
		return err
	}
	if size <= multipartThreshold {
		return c.putSingle(ctx, key, r, 0, size)
	}
	return c.putMultipart(ctx, key, r, size)
}

func checkKey(key string) error {
	if key == "" || len(key) > 1024 || strings.ContainsAny(key, "\x00\r\n") || strings.HasPrefix(key, "/") {
		return errors.New("nome de objeto inválido")
	}
	return nil
}

func (c *Client) putSingle(ctx context.Context, key string, r io.ReaderAt, off, size int64) error {
	hash, err := c.payload(io.NewSectionReader(r, off, size))
	if err != nil {
		return err
	}
	resp, err := c.do(ctx, http.MethodPut, key, nil, io.NewSectionReader(r, off, size), size, hash)
	if err != nil {
		return err
	}
	drain(resp)
	return nil
}

func (c *Client) putMultipart(ctx context.Context, key string, r io.ReaderAt, size int64) (err error) {
	ps := partSize
	for size/ps >= maxParts {
		ps *= 2
	}
	resp, err := c.do(ctx, http.MethodPost, key, url.Values{"uploads": {""}}, nil, 0, EmptySHA256)
	if err != nil {
		return err
	}
	var init struct {
		UploadID string `xml:"UploadId"`
	}
	err = xml.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&init)
	drain(resp)
	if err != nil || init.UploadID == "" {
		return errors.New("armazenamento S3: resposta inesperada ao iniciar o envio em partes")
	}
	defer func() {
		if err != nil { // do not leave half an upload that is billed forever
			actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			if resp, aerr := c.do(actx, http.MethodDelete, key, url.Values{"uploadId": {init.UploadID}}, nil, 0, EmptySHA256); aerr == nil {
				drain(resp)
			}
		}
	}()

	var done bytes.Buffer
	done.WriteString("<CompleteMultipartUpload>")
	for n, off := 1, int64(0); off < size; n, off = n+1, off+ps {
		length := min(ps, size-off)
		hash, herr := c.payload(io.NewSectionReader(r, off, length))
		if herr != nil {
			return herr
		}
		q := url.Values{"partNumber": {strconv.Itoa(n)}, "uploadId": {init.UploadID}}
		presp, perr := c.do(ctx, http.MethodPut, key, q, io.NewSectionReader(r, off, length), length, hash)
		if perr != nil {
			return perr
		}
		etag := presp.Header.Get("ETag")
		drain(presp)
		if etag == "" {
			return errors.New("armazenamento S3: o servidor não devolveu o ETag da parte " + strconv.Itoa(n))
		}
		var esc bytes.Buffer
		_ = xml.EscapeText(&esc, []byte(etag))
		fmt.Fprintf(&done, "<Part><PartNumber>%d</PartNumber><ETag>%s</ETag></Part>", n, esc.String())
	}
	done.WriteString("</CompleteMultipartUpload>")

	body := done.Bytes()
	sum := sha256.Sum256(body)
	cresp, err := c.do(ctx, http.MethodPost, key, url.Values{"uploadId": {init.UploadID}}, bytes.NewReader(body), int64(len(body)), hex.EncodeToString(sum[:]))
	if err != nil {
		return err
	}
	// S3 may answer 200 and still report a failure in the body.
	rb, _ := io.ReadAll(io.LimitReader(cresp.Body, 1<<20))
	_ = cresp.Body.Close()
	if bytes.Contains(rb, []byte("<Error>")) {
		var x struct {
			Code    string `xml:"Code"`
			Message string `xml:"Message"`
		}
		_ = xml.Unmarshal(rb, &x)
		return &Error{Status: 200, Code: x.Code, Message: x.Message}
	}
	return nil
}

// Object is one entry of a listing.
type Object struct {
	Key      string
	Size     int64
	Modified time.Time
}

// List returns every object whose key starts with prefix, oldest first.
func (c *Client) List(ctx context.Context, prefix string) ([]Object, error) {
	var out []Object
	token := ""
	for range maxListPages {
		q := url.Values{"list-type": {"2"}, "prefix": {prefix}}
		if token != "" {
			q.Set("continuation-token", token)
		}
		resp, err := c.do(ctx, http.MethodGet, "", q, nil, 0, EmptySHA256)
		if err != nil {
			return nil, err
		}
		var res struct {
			Truncated bool   `xml:"IsTruncated"`
			Next      string `xml:"NextContinuationToken"`
			Contents  []struct {
				Key          string `xml:"Key"`
				Size         int64  `xml:"Size"`
				LastModified string `xml:"LastModified"`
			} `xml:"Contents"`
		}
		err = xml.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&res)
		drain(resp)
		if err != nil {
			return nil, errors.New("armazenamento S3: lista ilegível")
		}
		for _, o := range res.Contents {
			t, _ := time.Parse(time.RFC3339, o.LastModified)
			out = append(out, Object{Key: o.Key, Size: o.Size, Modified: t})
		}
		if !res.Truncated || res.Next == "" {
			break
		}
		token = res.Next
	}
	sortObjects(out)
	return out, nil
}

func sortObjects(o []Object) {
	sort.Slice(o, func(i, j int) bool {
		if !o[i].Modified.Equal(o[j].Modified) {
			return o[i].Modified.Before(o[j].Modified)
		}
		return o[i].Key < o[j].Key
	})
}

// Get opens the object for reading; the caller closes it.
func (c *Client) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	if err := checkKey(key); err != nil {
		return nil, err
	}
	resp, err := c.do(ctx, http.MethodGet, key, nil, nil, 0, EmptySHA256)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// GetFile downloads key to dst through a temporary name, so a broken download never leaves a
// file that looks complete.
func (c *Client) GetFile(ctx context.Context, key, dst string) error {
	body, err := c.Get(ctx, key)
	if err != nil {
		return err
	}
	defer body.Close()
	tmp := dst + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, body)
	if err = errors.Join(err, f.Close()); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

// Delete removes an object. A missing object is not an error.
func (c *Client) Delete(ctx context.Context, key string) error {
	if err := checkKey(key); err != nil {
		return err
	}
	resp, err := c.do(ctx, http.MethodDelete, key, nil, nil, 0, EmptySHA256)
	var se *Error
	if errors.As(err, &se) && se.Status == http.StatusNotFound {
		return nil
	}
	if err != nil {
		return err
	}
	drain(resp)
	return nil
}

// Check proves the credentials, the bucket and the write permission: it lists one page, writes a
// tiny object under prefix and deletes it.
func (c *Client) Check(ctx context.Context, prefix string) error {
	if _, err := c.do2(ctx, url.Values{"list-type": {"2"}, "prefix": {prefix}, "max-keys": {"1"}}); err != nil {
		return err
	}
	key := prefix + ".brpanel-teste"
	if err := c.Put(ctx, key, []byte("brpanel")); err != nil {
		return err
	}
	return c.Delete(ctx, key)
}

func (c *Client) do2(ctx context.Context, q url.Values) (*http.Response, error) {
	resp, err := c.do(ctx, http.MethodGet, "", q, nil, 0, EmptySHA256)
	if err == nil {
		drain(resp)
	}
	return resp, err
}
