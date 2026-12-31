package carry

import (
	"bytes"
	"context"
	"crypto/md5" //nolint:gosec // the protocol demands it
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/alr/sender"
	"github.com/nova-desktop/nova/internal/vault"
)

// bucket is a place in an object storage that speaks like S3.
type bucket struct {
	l       *line
	p       Place
	c       *http.Client
	first   string // host of the endpoint as it was given
	host    string
	base    string // path before the bucket
	region  string
	version string // of the object that was put last
}

var (
	bucketName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{1,62}$`)
	regionName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)
	regionLike = regexp.MustCompile(`^(?:s3-)?([a-z]{2}(?:-[a-z]+)+-[0-9]{1,3})$`)
	amazon     = regexp.MustCompile(`(^|\.)(amazonaws\.com(?:\.cn)?)$`)
	prefixForm = regexp.MustCompile(`^[A-Za-z0-9 ._@+=-]+(/[A-Za-z0-9 ._@+=-]+)*$`)
	printable  = regexp.MustCompile(`^[!-~]+$`)
	wordOnly   = regexp.MustCompile(`^[A-Za-z0-9.]{1,60}$`)
)

// folderOf checks the prefix of a place.
func folderOf(prefix string) (string, error) {
	p := strings.TrimSuffix(prefix, "/")
	if p == "" && prefix == "" {
		return "", nil
	}
	for part := range strings.SplitSeq(p, "/") {
		if part == "." || part == ".." {
			p = ""
		}
	}
	if len(p) > 400 || !prefixForm.MatchString(p) {
		return "", fault.Invalid("prefix", "Enter a folder such as copies/server1, without a slash at the beginning.")
	}
	return p, nil
}

func newS3(l *line, p Place) (*bucket, error) {
	u, err := sender.CheckURL(p.Endpoint)
	if err != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fault.Invalid("endpoint", "Enter the address of the storage, which begins with https://.")
	}
	if !bucketName.MatchString(p.Bucket) || strings.Contains(p.Bucket, "..") {
		return nil, fault.Invalid("bucket", "This is not a name of a bucket.")
	}
	if !printable.MatchString(p.AccessKey) || !printable.MatchString(p.SecretKey) {
		return nil, fault.Invalid("accessKey", "Enter the access key and the secret key without spaces.")
	}
	if p.Region != "" && !regionName.MatchString(p.Region) {
		return nil, fault.Invalid("region", "This is not a name of a region.")
	}
	if p.Prefix, err = folderOf(p.Prefix); err != nil {
		return nil, err
	}
	host := strings.TrimSuffix(strings.ToLower(u.Host), ":443")
	s := &bucket{l: l, p: p, c: l.client(p.OwnNetwork), first: host, host: host, base: strings.TrimSuffix(u.Path, "/"), region: p.Region}
	if s.region == "" {
		s.region = guess(host)
	}
	if r, ok := l.regions.Load(host + "|" + p.Bucket); ok {
		s.move(r.(string))
	}
	return s, nil
}

// guess finds the region in the name of the host. A wrong guess is corrected
// by the answer of the storage.
func guess(host string) string {
	parts := strings.Split(host, ".")
	for _, p := range parts {
		if m := regionLike.FindStringSubmatch(p); m != nil {
			return m[1]
		}
	}
	switch {
	case strings.HasSuffix(host, ".r2.cloudflarestorage.com"):
		return "auto"
	case strings.HasSuffix(host, ".your-objectstorage.com"):
		return parts[len(parts)-3]
	case parts[0] == "s3" && (strings.HasSuffix(host, ".scw.cloud") || strings.HasSuffix(host, ".cloud.ovh.net")):
		return parts[1]
	}
	return "us-east-1"
}

// move changes to the region that the storage has named. Only Amazon needs
// another host for it, which is built here and never taken from an answer.
func (s *bucket) move(region string) {
	s.region = region
	if m := amazon.FindStringSubmatch(s.first); m != nil {
		s.host = "s3." + region + "." + m[2]
		if s.own(s.first) {
			s.host = strings.ToLower(s.p.Bucket) + "." + s.host
		}
	}
}

func inHost(host string) bool {
	return amazon.MatchString(host) || strings.HasSuffix(host, ".aliyuncs.com") || strings.HasSuffix(host, ".myqcloud.com")
}

// own tells whether the bucket is already the first part of the host, as
// providers show it. Another host may only by chance begin with its name.
func (s *bucket) own(host string) bool {
	rest, ok := strings.CutPrefix(host, strings.ToLower(s.p.Bucket)+".")
	return ok && (inHost(rest) || strings.HasPrefix(rest, "s3.") || strings.HasPrefix(rest, "s3-") || strings.HasSuffix(rest, ".digitaloceanspaces.com"))
}

// address is the host and the path of an object. Most storages take the bucket
// in the path; a few large ones only as a part of the host. A bucket with a
// dot would not fit to their certificates there.
func (s *bucket) address(key string) (host, path string) {
	host, path = s.host, s.base+"/"
	switch {
	case s.own(host):
	case inHost(host) && !strings.ContainsAny(s.p.Bucket, "._") && s.p.Bucket == strings.ToLower(s.p.Bucket):
		host = s.p.Bucket + "." + host
	default:
		path += s.p.Bucket
		if key != "" {
			path += "/"
		}
	}
	return host, path + key
}

func (s *bucket) key(name string) string {
	if s.p.Prefix == "" {
		return name
	}
	return s.p.Prefix + "/" + name
}

// ask is one request with what belongs to it. header is called for every try.
type ask struct {
	method, key, query string
	header             func(http.Header)
	body               []byte
	take               func(*http.Response) error
}

// elsewhere: the bucket lies in another region.
type elsewhere struct{ region string }

func (e *elsewhere) Error() string { return "the bucket is in the region " + e.region }

func (s *bucket) do(ctx context.Context, a ask) error {
	moved := false
	return s.l.retry(ctx, func() error {
		for {
			err := s.once(ctx, a)
			var e *elsewhere
			if !errors.As(err, &e) {
				return explain(err)
			}
			if moved || e.region == s.region {
				return refused("WrongRegion", 400)
			}
			moved = true
			s.move(e.region)
			s.l.regions.Store(s.first+"|"+s.p.Bucket, e.region)
		}
	})
}

func (s *bucket) once(ctx context.Context, a ask) error {
	host, path := s.address(a.key)
	u := &url.URL{Scheme: "https", Host: host, Path: path, RawPath: escape(path, true), RawQuery: a.query}
	var body io.Reader
	if a.body != nil {
		body = bytes.NewReader(a.body)
	}
	r, err := http.NewRequestWithContext(ctx, a.method, u.String(), body)
	if err != nil {
		return refused("Request", 400)
	}
	r.URL = u // exactly this form is signed
	if a.header != nil {
		a.header(r.Header)
	}
	r.Header.Set("User-Agent", "NOVA")
	sign(r, hashOf(a.body), access{s.p.AccessKey, s.p.SecretKey, s.region}, time.Now())
	res, err := s.c.Do(r)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode < 300 {
		if a.take != nil {
			err = a.take(res)
		}
		// The connection is used again only if nothing is left in it.
		_, _ = io.CopyN(io.Discard, res.Body, 4<<10)
		return err
	}
	return s.refusal(a.method, res)
}

func refused(code string, status int) *fault.Fault {
	f := fault.New(502, "BKP-REFUSED", "The target refuses the request.", "Check the address, the bucket and the rights of the access.").With("status", status)
	if wordOnly.MatchString(code) {
		f = f.WithDetail(code) // the rest of the answer can repeat keys
	}
	return f
}

// asked is the time that a target asked to wait.
func asked(err error) time.Duration {
	var f *fault.Fault
	if errors.As(err, &f) {
		if ms, ok := f.Data["afterMs"].(int64); ok {
			return time.Duration(ms) * time.Millisecond
		}
	}
	return 0
}

func retryAfter(h string) time.Duration {
	if n, err := strconv.Atoi(h); err == nil && n > 0 && n < 1<<20 {
		return time.Duration(n) * time.Second
	}
	if t, err := http.ParseTime(h); err == nil {
		return max(0, time.Until(t))
	}
	return 0
}

// refusal explains an answer that is not a success.
func (s *bucket) refusal(method string, res *http.Response) error {
	var x struct{ Code, Region string }
	b, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	_ = xml.Unmarshal(b, &x)
	if res.StatusCode < 400 || x.Code == "AuthorizationHeaderMalformed" || x.Code == "PermanentRedirect" || x.Code == "InvalidRegion" {
		for _, r := range []string{x.Region, res.Header.Get("X-Amz-Bucket-Region")} {
			if regionName.MatchString(r) {
				return &elsewhere{r}
			}
		}
		if res.StatusCode < 400 {
			return fault.New(502, "BKP-REDIRECT", "The storage sends to another address.", "Enter the final address of the storage.").With("status", res.StatusCode)
		}
	}
	switch x.Code {
	case "InvalidAccessKeyId", "SignatureDoesNotMatch", "InvalidToken", "ExpiredToken", "AccountProblem", "InvalidSecurity":
		return login().WithDetail(x.Code)
	case "RequestTimeTooSkewed":
		return fault.New(502, "BKP-CLOCK", "The clocks of this server and of the storage differ too much.", "Set the clock of this server right.")
	case "NoSuchBucket":
		return fault.New(404, "BKP-BUCKET", "This bucket does not exist.", "Check its name, or create it at the provider.")
	case "QuotaExceeded", "QuotaExceededException", "StorageFull", "XMinioStorageFull", "XMinioAdminBucketQuotaExceeded", "InsufficientCapacity", "TotalStorageLimitExceeded":
		return full().WithDetail(x.Code)
	}
	switch c := res.StatusCode; {
	case c == http.StatusInsufficientStorage:
		return full()
	case c == 408, c == 429, c >= 500 && c != http.StatusNotImplemented, x.Code == "RequestTimeout", x.Code == "SlowDown":
		f := fault.New(502, "BKP-BUSY", "The storage is busy or has a fault right now.", "NOVA tries again by itself.").With("again", true).With("status", c)
		if d := retryAfter(res.Header.Get("Retry-After")); d > 0 {
			f = f.With("afterMs", d.Milliseconds())
		}
		return f
	case c == 401:
		return login()
	case c == 404 && method != http.MethodPut:
		return vault.ErrAbsent
	case method == http.MethodDelete && (c == 400 || c == 403 || c == 405 || c == 409):
		return vault.ErrKept
	case c == 403 && method == http.MethodPut:
		return noWrite()
	case c == 403:
		return noRead()
	}
	return refused(x.Code, res.StatusCode)
}

func (s *bucket) Put(ctx context.Context, name string, data []byte) error {
	if data == nil {
		data = []byte{}
	}
	sum := md5.Sum(data) //nolint:gosec // demanded by buckets with a lock
	return s.do(ctx, ask{method: http.MethodPut, key: s.key(name), body: data, header: func(h http.Header) {
		h.Set("Content-Md5", base64.StdEncoding.EncodeToString(sum[:]))
		h.Set("Content-Type", "application/octet-stream")
		if len(data) > 1<<20 { // a refusal comes before the content is sent
			h.Set("Expect", "100-continue")
		}
	}, take: func(r *http.Response) error {
		s.version = r.Header.Get("X-Amz-Version-Id")
		return nil
	}})
}

func (s *bucket) Get(ctx context.Context, name string, off, n int64) ([]byte, error) {
	if n == 0 {
		return nil, nil
	}
	var out bytes.Buffer
	err := s.do(ctx, ask{method: http.MethodGet, key: s.key(name), header: func(h http.Header) {
		// After a cut connection it goes on where it stopped.
		from := off + int64(out.Len())
		if n > 0 {
			h.Set("Range", fmt.Sprintf("bytes=%d-%d", from, off+n-1))
		} else if from > 0 {
			h.Set("Range", fmt.Sprintf("bytes=%d-", from))
		}
	}, take: func(r *http.Response) error {
		from := off + int64(out.Len())
		if r.StatusCode == http.StatusPartialContent {
			if !strings.HasPrefix(r.Header.Get("Content-Range"), fmt.Sprintf("bytes %d-", from)) {
				return damaged()
			}
		} else if _, err := io.CopyN(io.Discard, r.Body, from); errors.Is(err, io.EOF) {
			return nil // it knows no parts, and the object is shorter
		} else if err != nil {
			return err
		}
		left := int64(vault.ObjectMax) + 1
		if n > 0 {
			left = min(left, n)
		}
		if _, err := io.Copy(&out, io.LimitReader(r.Body, left-int64(out.Len()))); err != nil {
			return err
		}
		if out.Len() > vault.ObjectMax {
			return tooLarge()
		}
		return nil
	}})
	var f *fault.Fault
	if errors.As(err, &f) && f.Data["status"] == http.StatusRequestedRangeNotSatisfiable {
		err = nil // begins behind the end
	}
	if err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

type listing struct {
	XMLName  xml.Name `xml:"ListBucketResult"`
	Encoding string   `xml:"EncodingType"`
	More     bool     `xml:"IsTruncated"`
	Next     string   `xml:"NextContinuationToken"`
	Contents []struct {
		Key          string
		Size         int64
		LastModified time.Time
	}
}

func parseList(b []byte) (l listing, err error) {
	if err := xml.Unmarshal(b, &l); err != nil {
		return l, err
	}
	for i := range l.Contents {
		c := &l.Contents[i]
		if l.Encoding == "url" {
			if c.Key, err = url.QueryUnescape(c.Key); err != nil {
				return l, err
			}
		}
		if c.Size < 0 {
			return l, errors.New("negative size")
		}
	}
	if l.More && l.Next == "" {
		return l, errors.New("the list does not go on")
	}
	return l, nil
}

func (s *bucket) List(ctx context.Context, prefix string, each func(vault.Object) error) error {
	for token := ""; ; {
		q := []string{"encoding-type", "url", "list-type", "2", "prefix", s.key(prefix)}
		if token != "" {
			q = append([]string{"continuation-token", token}, q...)
		}
		var l listing
		err := s.do(ctx, ask{method: http.MethodGet, query: query(q...), take: func(r *http.Response) error {
			b, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
			if err != nil {
				return err
			}
			if l, err = parseList(b); err != nil {
				return fault.New(502, "BKP-LIST", "The storage gives no list that NOVA understands.", "Check the address. It must be the one for programs, not the page of the provider.")
			}
			return nil
		}})
		if errors.Is(err, vault.ErrAbsent) { // a list has no object that could be missing
			return refused("", 404)
		}
		if err != nil {
			return err
		}
		for _, c := range l.Contents {
			name, ok := strings.CutPrefix(c.Key, s.key(""))
			if !ok {
				continue
			}
			if err := each(vault.Object{Name: name, Size: c.Size, At: c.LastModified}); err != nil {
				return err
			}
		}
		if !l.More {
			return nil
		}
		if l.Next == token {
			return refused("SameToken", 200)
		}
		token = l.Next
	}
}

func (s *bucket) remove(ctx context.Context, name, version string) error {
	q := ""
	if version != "" {
		q = query("versionId", version)
	}
	err := s.do(ctx, ask{method: http.MethodDelete, key: s.key(name), query: q})
	if errors.Is(err, vault.ErrAbsent) {
		return nil
	}
	return err
}

func (s *bucket) Delete(ctx context.Context, name string) error { return s.remove(ctx, name, "") }

func (s *bucket) erase(ctx context.Context, name string) error {
	if err := s.remove(ctx, name, s.version); err != nil {
		return err
	}
	// Some storages agree and keep the object.
	_, err := s.Get(ctx, name, 0, 1)
	switch {
	case err == nil:
		return vault.ErrKept
	case errors.Is(err, vault.ErrAbsent):
		return nil
	}
	return err
}

func (s *bucket) about(ctx context.Context, l *Look) error {
	l.Address, _ = s.address("")
	l.Region = s.region
	var x struct {
		ObjectLockEnabled string
		Status            string
	}
	read := func(what string) error {
		return s.do(ctx, ask{method: http.MethodGet, query: query(what, ""), take: func(r *http.Response) error {
			return xml.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&x)
		}})
	}
	// Storages without locks, or an access without this right, answer with all
	// kinds of errors; then it stays open.
	switch err := read("object-lock"); {
	case err == nil && x.ObjectLockEnabled == "Enabled":
		l.Lock = "on"
	case err == nil, errors.Is(err, vault.ErrAbsent):
		l.Lock = "off"
	default: // a lock needs versions
		if s.version == "" && read("versioning") == nil && x.Status != "Enabled" {
			l.Lock = "off"
		}
	}
	return ctx.Err()
}

// The connections belong to the line and are used again.
func (s *bucket) close() {}
