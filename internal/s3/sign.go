package s3

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"sort"
	"strings"
	"time"
)

const (
	algorithm = "AWS4-HMAC-SHA256"
	// UnsignedPayload is the x-amz-content-sha256 value that tells S3 not to verify the body hash.
	// It is only used over https, where the transport already protects the body.
	UnsignedPayload = "UNSIGNED-PAYLOAD"
	// EmptySHA256 is the SHA-256 of an empty body.
	EmptySHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
)

// uriEncode percent-encodes s the way SigV4 asks: everything except A-Z a-z 0-9 - _ . ~ ; the
// slash is kept when keepSlash is set (paths) and encoded otherwise (query values).
func uriEncode(s string, keepSlash bool) string {
	const hexd = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_', c == '.', c == '~':
			b.WriteByte(c)
		case c == '/' && keepSlash:
			b.WriteByte(c)
		default:
			b.WriteByte('%')
			b.WriteByte(hexd[c>>4])
			b.WriteByte(hexd[c&15])
		}
	}
	return b.String()
}

// canonicalQuery sorts and encodes the query parameters.
func canonicalQuery(q url.Values) string {
	type kv struct{ k, v string }
	var all []kv
	for k, vs := range q {
		for _, v := range vs {
			all = append(all, kv{uriEncode(k, false), uriEncode(v, false)})
		}
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].k != all[j].k {
			return all[i].k < all[j].k
		}
		return all[i].v < all[j].v
	})
	parts := make([]string, len(all))
	for i, p := range all {
		parts[i] = p.k + "=" + p.v
	}
	return strings.Join(parts, "&")
}

// signInput is everything the signature depends on. Path is already URI-encoded (it is also what
// goes on the wire); Headers holds the values of the headers listed in Signed (lower-case names).
type signInput struct {
	Method      string
	Path        string
	Query       url.Values
	Headers     map[string]string
	Signed      []string // sorted, lower-case
	PayloadHash string
	Time        time.Time
	Region      string
	Service     string
	AccessKey   string
	SecretKey   string
}

func hmacSHA256(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}

// authorization computes the Authorization header value (AWS Signature Version 4, header form).
func authorization(in signInput) string {
	var canon strings.Builder
	for _, h := range in.Signed {
		canon.WriteString(h + ":" + strings.Join(strings.Fields(in.Headers[h]), " ") + "\n")
	}
	signed := strings.Join(in.Signed, ";")
	creq := strings.Join([]string{in.Method, in.Path, canonicalQuery(in.Query), canon.String(), signed, in.PayloadHash}, "\n")

	stamp := in.Time.UTC().Format("20060102T150405Z")
	day := stamp[:8]
	scope := day + "/" + in.Region + "/" + in.Service + "/aws4_request"
	hash := sha256.Sum256([]byte(creq))
	toSign := algorithm + "\n" + stamp + "\n" + scope + "\n" + hex.EncodeToString(hash[:])

	k := hmacSHA256([]byte("AWS4"+in.SecretKey), day)
	k = hmacSHA256(k, in.Region)
	k = hmacSHA256(k, in.Service)
	k = hmacSHA256(k, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(k, toSign))
	return algorithm + " Credential=" + in.AccessKey + "/" + scope + ", SignedHeaders=" + signed + ", Signature=" + sig
}
