package authorize

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/vislake/speed/pkg/authn"
	pkgclock "github.com/vislake/speed/pkg/clock"
)

const (
	clientDocumentTimeout       = 5 * time.Second
	clientDocumentMaxBytes      = 16 << 10
	clientDocumentCacheMin      = time.Minute
	clientDocumentCacheMax      = time.Hour
	clientDocumentCacheDefault  = 5 * time.Minute
	clientDocumentCacheMaxItems = 1024
	clientDocumentMaxConcurrent = 8
	clientNameMaxRunes          = 100
)

// chainedClients resolves a client from the registered list first and, when the
// registered list does not hold it, from a client metadata document.
type chainedClients struct {
	registered clientSource
	documents  *metadataDocuments
}

func (c chainedClients) lookup(ctx context.Context, id string) (client, error) {
	got, err := c.registered.lookup(ctx, id)
	if err == nil {
		return got, nil
	}
	if !errors.Is(err, authn.ErrClientUnknown) || c.documents == nil {
		return client{}, err
	}
	return c.documents.lookup(ctx, id)
}

// metadataDocuments fetches, validates and caches self-described clients.
type metadataDocuments struct {
	enabled  func() bool
	client   *http.Client
	logger   *slog.Logger
	timeout  time.Duration
	maxBytes int64
	now      func() time.Time

	mu        sync.Mutex
	entries   map[string]cachedDocument
	inflight  map[string]*documentFetch
	active    int
	maxActive int
}

type cachedDocument struct {
	client  client
	expires time.Time
}

// documentFetch is one fetch a caller may join. The fields are written before
// done is closed and read after it is received.
type documentFetch struct {
	done   chan struct{}
	client client
	err    error
}

func newMetadataDocuments(client *http.Client, enabled func() bool, logger *slog.Logger) *metadataDocuments {
	return &metadataDocuments{
		enabled:   enabled,
		client:    client,
		logger:    logger,
		timeout:   clientDocumentTimeout,
		maxBytes:  clientDocumentMaxBytes,
		entries:   make(map[string]cachedDocument),
		inflight:  make(map[string]*documentFetch),
		maxActive: clientDocumentMaxConcurrent,
	}
}

func (d *metadataDocuments) nowTime() time.Time {
	if d.now != nil {
		return d.now()
	}
	return pkgclock.Real().Now()
}

func eligibleMetadataClientID(raw string) bool {
	if !strings.HasPrefix(raw, "https://") || strings.ContainsRune(raw, '#') {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil &&
		u.Path != "" && u.Path != "/" && u.RawQuery == "" && !u.ForceQuery &&
		!hasDotSegment(u.Path)
}

func hasDotSegment(path string) bool {
	for segment := range strings.SplitSeq(path, "/") {
		if segment == "." || segment == ".." {
			return true
		}
	}
	return false
}

func (d *metadataDocuments) lookup(ctx context.Context, id string) (client, error) {
	if !eligibleMetadataClientID(id) || d.enabled == nil || !d.enabled() {
		return client{}, unknownClient(id)
	}
	if got, ok := d.cached(id); ok {
		return got, nil
	}
	return d.fetch(ctx, id)
}

func (d *metadataDocuments) cached(id string) (client, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	entry, ok := d.entries[id]
	if !ok {
		return client{}, false
	}
	if !d.nowTime().Before(entry.expires) {
		delete(d.entries, id)
		return client{}, false
	}
	return entry.client, true
}

func (d *metadataDocuments) fetch(ctx context.Context, id string) (client, error) {
	d.mu.Lock()
	if call, ok := d.inflight[id]; ok {
		d.mu.Unlock()
		select {
		case <-call.done:
			return call.client, call.err
		case <-ctx.Done():
			return client{}, unknownClient(id)
		}
	}
	if d.active >= d.maxActive {
		d.mu.Unlock()
		return client{}, unknownClient(id)
	}
	call := &documentFetch{done: make(chan struct{})}
	d.inflight[id] = call
	d.active++
	d.mu.Unlock()

	got, ttl, err := d.retrieve(ctx, id)

	d.mu.Lock()
	d.active--
	delete(d.inflight, id)
	if err == nil {
		d.rememberLocked(id, got, ttl)
	}
	call.client, call.err = got, err
	close(call.done)
	d.mu.Unlock()

	return got, err
}

// The caller holds d.mu.
func (d *metadataDocuments) rememberLocked(id string, got client, ttl time.Duration) {
	now := d.nowTime()
	for key, entry := range d.entries {
		if !now.Before(entry.expires) {
			delete(d.entries, key)
		}
	}
	if _, replacing := d.entries[id]; !replacing && len(d.entries) >= clientDocumentCacheMaxItems {
		return
	}
	d.entries[id] = cachedDocument{client: got, expires: now.Add(ttl)}
}

func (d *metadataDocuments) retrieve(ctx context.Context, id string) (client, time.Duration, error) {
	fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), d.timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, id, nil)
	if err != nil {
		return client{}, 0, unknownClient(id)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := d.client.Do(req)
	if err != nil {
		d.note(id, err)
		return client{}, 0, unknownClient(id)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		d.note(id, fmt.Errorf("the answer is %d, not 200", resp.StatusCode))
		return client{}, 0, unknownClient(id)
	}
	if !jsonMediaType(resp.Header.Get("Content-Type")) {
		d.note(id, errors.New("the answer is not JSON"))
		return client{}, 0, unknownClient(id)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, d.maxBytes+1))
	if err != nil {
		d.note(id, fmt.Errorf("reading the document: %w", err))
		return client{}, 0, unknownClient(id)
	}
	if int64(len(body)) > d.maxBytes {
		d.note(id, fmt.Errorf("the document is larger than %d bytes", d.maxBytes))
		return client{}, 0, unknownClient(id)
	}

	var doc clientMetadataDocument
	if decodeErr := json.Unmarshal(body, &doc); decodeErr != nil {
		d.note(id, fmt.Errorf("decoding the document: %w", decodeErr))
		return client{}, 0, unknownClient(id)
	}
	got, err := doc.client(id)
	if err != nil {
		d.note(id, err)
		return client{}, 0, unknownClient(id)
	}
	return got, cacheTTL(resp.Header.Get("Cache-Control")), nil
}

func unknownClient(id string) error {
	return fmt.Errorf("%w: %s", authn.ErrClientUnknown, id)
}

func (d *metadataDocuments) note(id string, cause error) {
	if d.logger == nil {
		return
	}
	d.logger.Debug(diagnosticPrefix+ModuleName+": a client metadata document was not usable",
		slog.String("client_id", id), slog.String("cause", cause.Error()))
}

// clientMetadataDocument is the part of a document this module reads. Every
// other field is ignored.
type clientMetadataDocument struct {
	ClientID                string   `json:"client_id"`
	ClientName              string   `json:"client_name"`
	RedirectURIs            []string `json:"redirect_uris"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
}

// client holds the document to the rules a self-described client must meet.
func (doc clientMetadataDocument) client(id string) (client, error) {
	switch {
	case doc.ClientID != id:
		return client{}, errors.New("the document's client_id differs from the URL")
	case doc.ClientName == "":
		return client{}, errors.New("the document names no client_name")
	case len(doc.RedirectURIs) == 0:
		return client{}, errors.New("the document names no redirect_uris")
	case doc.TokenEndpointAuthMethod != "" && doc.TokenEndpointAuthMethod != "none":
		return client{}, errors.New("the document declares a token_endpoint_auth_method other than none")
	}
	for _, uri := range doc.RedirectURIs {
		if !validRedirectURI(uri) {
			return client{}, errors.New("a redirect_uri is neither a loopback URI nor an absolute https URL without a fragment")
		}
	}
	return client{
		ID:            id,
		Name:          truncateRunes(doc.ClientName, clientNameMaxRunes),
		SelfDescribed: true,
		RedirectURIs:  slices.Clone(doc.RedirectURIs),
	}, nil
}

func cacheTTL(cacheControl string) time.Duration {
	for directive := range strings.SplitSeq(cacheControl, ",") {
		name, value, found := strings.Cut(strings.TrimSpace(directive), "=")
		if !found || !strings.EqualFold(name, "max-age") {
			continue
		}
		seconds, err := strconv.Atoi(strings.Trim(strings.TrimSpace(value), `"`))
		if err != nil {
			return clientDocumentCacheDefault
		}
		return clampDuration(time.Duration(seconds)*time.Second, clientDocumentCacheMin, clientDocumentCacheMax)
	}
	return clientDocumentCacheDefault
}

func clampDuration(d, lo, hi time.Duration) time.Duration {
	switch {
	case d < lo:
		return lo
	case d > hi:
		return hi
	}
	return d
}

func jsonMediaType(raw string) bool {
	mediaType, _, err := mime.ParseMediaType(raw)
	return err == nil && mediaType == "application/json"
}

func truncateRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max])
}
